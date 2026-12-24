package runner

import (
	"context"
	"log/slog"
	"os"
	"reflect"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// AgentsWatchInterval is how often the agents file is looked at.
const AgentsWatchInterval = RootsWatchInterval

// AgentsState is the runner's current agent profiles, one for the process, as
// RootsState is for its roots: every connection's Session and hello read it,
// and a reread of the agents file swaps it whole.
type AgentsState struct{ cur atomic.Pointer[ProfileSet] }

// NewAgentsState holds ps.
func NewAgentsState(ps ProfileSet) *AgentsState {
	s := &AgentsState{}
	s.Store(ps)
	return s
}

// Load is the current set.
func (s *AgentsState) Load() ProfileSet { return *s.cur.Load() }

// Store replaces the set.
func (s *AgentsState) Store(ps ProfileSet) { s.cur.Store(&ps) }

// AgentsWatcher rereads an agents file while the runner runs (agents-reload
// spec §5.2), as RootsWatcher does a roots file: all or nothing, a failure's
// reason reported once. Tasks already running keep the profile they started
// under (Session.profilesFor).
type AgentsWatcher struct {
	watchedFile
	State *AgentsState
	// Send reports the agents to the server on the current connection.
	Send func(protocol.RunnerAgents) error
	// Check, when set, is given each set taken into use, for warnings about
	// what a task would find missing. Not waited for: it may run a program.
	Check  func(ProfileSet)
	Logger *slog.Logger
}

// NewAgentsWatcher watches path; Load is its first read.
func NewAgentsWatcher(path string, send func(protocol.RunnerAgents) error, logger *slog.Logger) *AgentsWatcher {
	if logger == nil {
		logger = slog.Default()
	}
	return &AgentsWatcher{watchedFile: watchedFile{Path: path, Stat: os.Stat, Read: os.ReadFile}, Send: send, Logger: logger}
}

// Load reads the file for a runner that is starting and makes State from it.
// There is no earlier set to fall back on, so an error is the caller's to stop
// on.
func (w *AgentsWatcher) Load() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prime() // before the read: a change after it is the first poll's
	data, err := w.Read(w.Path)
	if err != nil {
		return err
	}
	ps, err := w.parse(data)
	if err != nil {
		return err
	}
	w.State = NewAgentsState(ps)
	return nil
}

func (w *AgentsWatcher) parse(data []byte) (ProfileSet, error) {
	ps, err := ParseAgentsFile(data)
	if err != nil {
		return ProfileSet{}, err
	}
	if bad := ps.ResolveBinPaths(); len(bad) > 0 {
		w.Logger.Warn("agent bin not resolvable now (kept verbatim; spawn will fail unless it appears on PATH)", "agents", bad)
	}
	return ps, nil
}

// Run polls until ctx ends.
func (w *AgentsWatcher) Run(ctx context.Context, interval time.Duration) {
	pollUntil(ctx, interval, w.Poll)
}

// Poll is one look at the file.
func (w *AgentsWatcher) Poll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	data, due, err := w.next("agents file")
	if !due {
		return
	}
	var ps ProfileSet
	if err == nil {
		ps, err = w.parse(data)
	}
	if err != nil {
		reason, told := w.failed(err.Error())
		w.Logger.Warn("agents file not reread; keeping the agents in use", "path", w.Path, "reason", reason)
		if !told {
			w.report()
		}
		return
	}
	added, removed, changed := diffProfiles(w.State.Load(), ps)
	w.State.Store(ps)
	w.Logger.Info("agents file read", "path", w.Path, "agents", ps.Names(),
		"added", added, "removed", removed, "changed", changed)
	w.lastErr = ""
	if w.Check != nil {
		go w.Check(ps)
	}
	w.report()
}

// diffProfiles names what after adds to, drops from and redefines of before.
func diffProfiles(before, after ProfileSet) (added, removed, changed []string) {
	for _, p := range after.profiles {
		old, err := before.Resolve(p.Name)
		switch {
		case err != nil:
			added = append(added, p.Name)
		case !reflect.DeepEqual(old, p):
			changed = append(changed, p.Name)
		}
	}
	for _, p := range before.profiles {
		if _, err := after.Resolve(p.Name); err != nil {
			removed = append(removed, p.Name)
		}
	}
	return added, removed, changed
}

// report sends the agents and the reason in force; a send that fails (no
// connection) is left for OnConnected.
func (w *AgentsWatcher) report() {
	if err := w.Send(RunnerAgentsOf(w.State.Load(), w.lastErr)); err != nil {
		w.Logger.Info("agents file: agents not sent", "err", err)
		w.sentErr = unsentReason
		return
	}
	w.sentErr = w.lastErr
}

// OnConnected runs once the server answered a connection's hello, which
// carries no failure reason and may hold the set from before a reread
// (RootsWatcher.OnConnected).
func (w *AgentsWatcher) OnConnected() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.report()
}

// RunnerAgentsOf is ps as the server receives it, with errText ("" = none).
func RunnerAgentsOf(ps ProfileSet, errText string) protocol.RunnerAgents {
	var ra protocol.RunnerAgents
	// The default profile's; "" for a set with none (tests).
	def, _ := ps.Resolve("")
	ra.SetAgentBin([]byte(agentBinBase(def.Bin)))
	ra.SetIsolatedState(ps.IsolatedState())
	names := make([]protocol.AgentProfileName, 0, len(ps.profiles))
	for _, n := range ps.Names() {
		var pn protocol.AgentProfileName
		pn.SetName([]byte(n))
		names = append(names, pn)
	}
	ra.SetAgentProfiles(names)
	if errText != "" {
		ra.SetErrorPresent(true)
		ra.SetError([]byte(errText))
	}
	return ra
}

// SendRunnerAgents is the watcher's Send over the registry's current
// connection. Not asked first whether the server reads it: one from before it
// drops the message and keeps the connection, and hears the agents in the next
// hello.
func (r *TaskRegistry) SendRunnerAgents(a protocol.RunnerAgents) error {
	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_RunnerAgents
	m.SetRunnerAgents(a)
	data, err := m.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	if err != nil {
		return err
	}
	sender, ready := r.answeredSender()
	if !ready {
		return ErrNoConnection // OnConnected sends it once the hello is answered
	}
	return sendControlOn(sender, data)
}
