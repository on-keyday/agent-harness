package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// RootsWatchInterval is how often the roots file is looked at (roots-reload
// spec R2).
const RootsWatchInterval = 2 * time.Second

// RootsWatcher rereads a roots file while the runner runs (roots-reload spec
// §5.2): a changed file is read once its stamp held still for two polls; a
// good one replaces State and is reported, a bad one changes nothing and its
// reason is reported once.
type RootsWatcher struct {
	watchedFile
	State *RootsState
	// Send reports a configuration to the server on the current connection.
	Send func(protocol.RunnerConfig) error
	// SendTargets, when set, reports the roots file's update targets beside
	// every configuration (runner update); nil sends none.
	SendTargets func([]UpdateEntry) error
	// ObserverChanged, when set, is told that a reread changed the observer.
	ObserverChanged func()
	Logger          *slog.Logger
}

// NewRootsWatcher watches path for state; send reports to the server.
func NewRootsWatcher(path string, state *RootsState, send func(protocol.RunnerConfig) error, logger *slog.Logger) *RootsWatcher {
	if logger == nil {
		logger = slog.Default()
	}
	return &RootsWatcher{watchedFile: watchedFile{Path: path, Stat: os.Stat, Read: os.ReadFile}, State: state, Send: send, Logger: logger}
}

// Prime takes the file as it is now as already read: the state was built
// from it at startup.
func (w *RootsWatcher) Prime() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prime()
}

// Run polls until ctx ends.
func (w *RootsWatcher) Run(ctx context.Context, interval time.Duration) {
	pollUntil(ctx, interval, w.Poll)
}

// Poll is one look at the file.
func (w *RootsWatcher) Poll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	data, due, err := w.next("roots file")
	if !due {
		return
	}
	if err != nil {
		w.fail(err.Error())
		return
	}
	c, err := ParseRootsConfig(data)
	if err != nil {
		w.fail(fmt.Sprintf("%s: %v", w.Path, err))
		return
	}
	w.apply(c)
}

func (w *RootsWatcher) apply(c RootsConfig) {
	before := w.State.Load()
	w.State.Store(c)
	after := w.State.Load()
	old := map[string]bool{}
	for _, r := range before.Roots {
		old[r.Path] = true
	}
	var added []Root
	for _, r := range after.Roots {
		if !old[r.Path] {
			added = append(added, r)
		}
		delete(old, r.Path)
	}
	var removed []string
	for p := range old {
		removed = append(removed, p)
	}
	w.Logger.Info("roots file read", "path", w.Path, "roots", len(after.Roots),
		"added", len(added), "removed", removed, "max_tasks", after.MaxTasks, "max_tasks_before", before.MaxTasks,
		"file_and_forward_routes", after.DataRoutes.String(), "file_and_forward_routes_before", before.DataRoutes.String())
	for _, problem := range WorktreeRootProblems(added) {
		w.Logger.Warn("worktree root unusable until fixed", "problem", problem)
	}
	w.lastErr = ""
	w.report()
	if w.ObserverChanged != nil && before.Observer != after.Observer {
		w.ObserverChanged()
	}
}

func (w *RootsWatcher) fail(reason string) {
	reason, told := w.failed(reason)
	w.Logger.Warn("roots file not reread; keeping the roots in use", "reason", reason)
	if told {
		return
	}
	w.report()
}

// report sends the state and the reason in force; a send that fails (no
// connection) is left for OnConnected.
func (w *RootsWatcher) report() {
	if err := w.Send(RunnerConfigOf(w.State.Load(), w.lastErr)); err != nil {
		w.Logger.Info("roots file: configuration not sent", "err", err)
		w.sentErr = unsentReason
		return
	}
	w.sentErr = w.lastErr
	if w.SendTargets != nil {
		if err := w.SendTargets(w.State.Load().MaintenanceEntries()); err != nil {
			w.Logger.Info("roots file: maintenance entries not sent", "err", err)
		}
	}
}

// OnConnected runs once the server answered a connection's hello. It sends
// the configuration in use, and a failure reason in force, which the hello
// does not carry; and a reread that landed between the hello's build and its
// answer could not be sent then, so the hello's roots may be the older ones.
func (w *RootsWatcher) OnConnected() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.report()
}

// RunnerConfigOf is c as the server receives it, with errText ("" = none).
func RunnerConfigOf(c RootsConfig, errText string) protocol.RunnerConfig {
	var rc protocol.RunnerConfig
	rc.MaxTasks = uint16(c.MaxTasks)
	roots := make([]protocol.AllowedRoot, 0, len(c.Roots))
	modes := make([]protocol.TaskWorkMode, 0, len(c.Roots))
	for _, r := range c.Roots {
		var ar protocol.AllowedRoot
		ar.SetPath([]byte(r.Path))
		roots = append(roots, ar)
		var m protocol.TaskWorkMode
		m.SetNoWorktree(!r.Worktree)
		m.SetInject(r.Inject)
		modes = append(modes, m)
	}
	rc.SetAllowedRoots(roots)
	rc.SetRootModes(modes)
	rc.SetSkillsInjected(skillsInjected(c.Roots))
	rc.SetRemoteEdit(c.RemoteEdit)
	rc.SetDataRoutes(c.DataRoutes)
	if errText != "" {
		rc.SetErrorPresent(true)
		rc.SetError([]byte(errText))
	}
	return rc
}

// SendRunnerConfig is the watcher's Send over the registry's current
// connection.
func (r *TaskRegistry) SendRunnerConfig(c protocol.RunnerConfig) error {
	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_RunnerConfig
	m.SetRunnerConfig(c)
	// Framed as every runner message: the AppKind byte, then the message.
	data, err := m.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	if err != nil {
		return err
	}
	sender, ready := r.answeredSender()
	if !ready {
		return ErrNoConnection // OnConnected sends it once the hello is answered
	}
	sink, reads, ok := r.controlSinkOf(sender)
	if !ok {
		return r.sendControl(data)
	}
	// Roots that do not fit one datagram go on a stream (bodies-streamed B4).
	var b protocol.RootsBody
	b.SetAllowedRoots(c.AllowedRoots)
	b.SetRootModes(c.RootModes)
	body, err := b.Append(nil)
	if err != nil {
		return err
	}
	return sendControlStreamable(sink, reads, data, body, func(streamID uint64) ([]byte, error) {
		s := c
		s.SetAllowedRoots(nil)
		s.SetRootModes(nil)
		s.SetRootsStreamed(true)
		s.SetRootsStreamId(streamID)
		var sm protocol.RunnerMessage
		sm.Kind = protocol.RunnerMessageType_RunnerConfig
		sm.SetRunnerConfig(s)
		return sm.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	})
}

// answeredSender is the current connection's sender, and whether the server
// answered its hello: before that the runner may volunteer nothing on it.
func (r *TaskRegistry) answeredSender() (TaskSender, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sender, r.sender != nil && r.sender == r.answered
}

// markHelloSeen records that s's connection had its hello answered. An answer
// for a connection that is no longer current changes nothing.
func (r *TaskRegistry) markHelloSeen(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.answered = s
	}
	r.mu.Unlock()
}

// sendControl sends one control message on the current connection, checked
// as one datagram where the connection says what fits; no connection is
// ErrNoConnection.
func (r *TaskRegistry) sendControl(data []byte) error {
	if r == nil {
		return ErrNoConnection
	}
	r.mu.Lock()
	sender := r.sender
	r.mu.Unlock()
	if sender == nil {
		return ErrNoConnection
	}
	return sendControlOn(sender, data)
}

// sendControlOn sends one control message on sender, checked as one datagram
// where the connection says what fits.
func sendControlOn(sender TaskSender, data []byte) error {
	if sz, ok := sender.(interface {
		ID() objproto.ConnectionID
		MaxDatagramSize() int
	}); ok {
		if err := protocol.CheckControlMessage(sz.ID().Transport, sz.MaxDatagramSize(), len(data)); err != nil {
			return err
		}
	}
	return sender.Send(data)
}
