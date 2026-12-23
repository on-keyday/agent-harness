package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// RootsWatchInterval is how often the roots file is looked at (roots-reload
// spec R2).
const RootsWatchInterval = 2 * time.Second

// maxRootsErrorLen bounds the reason of a failed reread on the wire.
const maxRootsErrorLen = 256

// fileStamp is what a poll compares: a change is the stamp moving.
type fileStamp struct {
	ok   bool
	mod  time.Time
	size int64
	err  string
}

// RootsWatcher rereads a roots file while the runner runs (roots-reload spec
// §5.2): a changed file is read once its stamp held still for two polls; a
// good one replaces State and is reported, a bad one changes nothing and its
// reason is reported once.
type RootsWatcher struct {
	Path  string
	State *RootsState
	Stat  func(string) (os.FileInfo, error)
	Read  func(string) ([]byte, error)
	// Send reports a configuration to the server on the current connection.
	Send func(protocol.RunnerConfig) error
	// SendTargets, when set, reports the roots file's update targets beside
	// every configuration (runner update); nil sends none.
	SendTargets func([]UpdateEntry) error
	Logger      *slog.Logger

	mu      sync.Mutex
	applied fileStamp // the stamp the state was last read at (or failed at)
	last    fileStamp // the stamp the previous poll saw
	lastErr string    // the reason in force; "" when the file read well
	sentErr string    // the reason the server was last told
}

// NewRootsWatcher watches path for state; send reports to the server.
func NewRootsWatcher(path string, state *RootsState, send func(protocol.RunnerConfig) error, logger *slog.Logger) *RootsWatcher {
	if logger == nil {
		logger = slog.Default()
	}
	return &RootsWatcher{Path: path, State: state, Stat: os.Stat, Read: os.ReadFile, Send: send, Logger: logger}
}

// Prime takes the file as it is now as already read: the state was built
// from it at startup.
func (w *RootsWatcher) Prime() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.applied = w.stamp()
	w.last = w.applied
}

func (w *RootsWatcher) stamp() fileStamp {
	fi, err := w.Stat(w.Path)
	if err != nil {
		return fileStamp{err: err.Error()}
	}
	return fileStamp{ok: true, mod: fi.ModTime(), size: fi.Size()}
}

// Run polls until ctx ends.
func (w *RootsWatcher) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Poll()
		}
	}
}

// Poll is one look at the file.
func (w *RootsWatcher) Poll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.stamp()
	if s == w.applied {
		w.last = s
		return
	}
	if s != w.last {
		w.last = s // moving: wait for it to hold still
		return
	}
	w.applied = s
	if !s.ok {
		w.fail(fmt.Sprintf("roots file %s: %s", w.Path, s.err))
		return
	}
	data, err := w.Read(w.Path)
	if err != nil {
		w.fail(fmt.Sprintf("roots file %s: %v", w.Path, err))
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
		"added", len(added), "removed", removed, "max_tasks", after.MaxTasks, "max_tasks_before", before.MaxTasks)
	for _, problem := range WorktreeRootProblems(added) {
		w.Logger.Warn("worktree root unusable until fixed", "problem", problem)
	}
	w.lastErr = ""
	w.report()
}

func (w *RootsWatcher) fail(reason string) {
	if len(reason) > maxRootsErrorLen {
		reason = reason[:maxRootsErrorLen]
	}
	w.Logger.Warn("roots file not reread; keeping the roots in use", "reason", reason)
	w.lastErr = reason
	if reason == w.sentErr {
		return
	}
	w.report()
}

// report sends the state and the reason in force; a send that fails (no
// connection) is left for OnConnected.
func (w *RootsWatcher) report() {
	if err := w.Send(RunnerConfigOf(w.State.Load(), w.lastErr)); err != nil {
		w.Logger.Info("roots file: configuration not sent", "err", err)
		w.sentErr = "\x00unsent" // differs from every reason, so the next one goes out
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
	r.mu.Lock()
	sender := r.sender
	ready := sender != nil && sender == r.answered
	r.mu.Unlock()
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
