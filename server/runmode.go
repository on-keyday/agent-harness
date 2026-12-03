package server

import (
	"errors"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// RunConditions are the conditions of a background run (pillar A spec A-D7),
// as the task stores them. Rows/Cols are the PTY size the run is opened at
// (0x0 = no size, as the opener sent it).
type RunConditions struct {
	Deadline, Quiet, Blocked, QueueTimeout time.Duration
	TurnEnd                                protocol.TurnEndSignal
	Rows, Cols                             uint16
}

// RunSpec is what a create or a resume says about the run it starts: its run
// mode and, for background, its conditions. The zero value is a foreground
// run, today's behaviour.
type RunSpec struct {
	Mode protocol.RunMode
	Cond RunConditions
	// Record: this run's PTY output is recorded (pillar A spec, A-D22), as
	// the open resolved it: its own on/off, else the server default.
	Record bool
	// NoPTY: the run's child has no PTY, only pipes (A-D33), as the open
	// resolved it: --pty/--no-pty, else the mode's default (a PTY for an
	// interactive open, none for a oneshot one).
	NoPTY bool
	// Layout: the opener's choice of the task's worktree mode and skill
	// injection (roots-file spec D10), either half possibly unset; nil leaves
	// the task's recorded mode, or for a task that has none, its root's.
	// Applied at the run's assignment, over the recorded mode or the root's.
	Layout *LayoutChoice
}

// LayoutChoice is an opener's OpenLayout: each half nil when not named.
type LayoutChoice struct {
	Worktree *bool `json:"worktree,omitempty"`
	Inject   *bool `json:"inject,omitempty"`
}

// apply is base with the named halves replaced; a nil choice is base.
func (c *LayoutChoice) apply(base WorkMode) WorkMode {
	if c == nil {
		return base
	}
	if c.Worktree != nil {
		base.NoWorktree = !*c.Worktree
	}
	if c.Inject != nil {
		base.Inject = *c.Inject
	}
	return base
}

// changesWorktree reports whether c moves the working directory off base:
// what a resume cannot do while continuing the agent's conversation (D10).
func (c *LayoutChoice) changesWorktree(base WorkMode) bool {
	return c != nil && c.Worktree != nil && *c.Worktree == base.NoWorktree
}

// layoutChoiceOf is the open's or the schedule's OpenLayout as a choice, nil
// when it names neither half.
func layoutChoiceOf(l *protocol.OpenLayout) *LayoutChoice {
	if l == nil || (!l.WorktreeSet() && !l.InjectSet()) {
		return nil
	}
	c := &LayoutChoice{}
	if l.WorktreeSet() {
		v := l.Worktree()
		c.Worktree = &v
	}
	if l.InjectSet() {
		v := l.Inject()
		c.Inject = &v
	}
	return c
}

// over is c with the halves it leaves unset taken from prev.
func (c *LayoutChoice) over(prev *LayoutChoice) *LayoutChoice {
	if prev == nil {
		return c
	}
	out := *c
	if out.Worktree == nil {
		out.Worktree = prev.Worktree
	}
	if out.Inject == nil {
		out.Inject = prev.Inject
	}
	return &out
}

// wire is the inverse of layoutChoiceOf, nil for a nil choice.
func (c *LayoutChoice) wire() *protocol.OpenLayout {
	if c == nil {
		return nil
	}
	var l protocol.OpenLayout
	if c.Worktree != nil {
		l.SetWorktreeSet(true)
		l.SetWorktree(*c.Worktree)
	}
	if c.Inject != nil {
		l.SetInjectSet(true)
		l.SetInject(*c.Inject)
	}
	return &l
}

// WorkMode is how a task's directory is made: its own git worktree or the
// repo itself (NoWorktree), and whether the harness settings and skills are
// written into it (Inject). Recorded on the task (TaskEntry.Mode) and sent
// with the runner requests that need it (roots-file spec D8).
type WorkMode struct {
	NoWorktree bool `json:"no_worktree"`
	Inject     bool `json:"inject"`
}

// modeBits is a recorded mode as a request's presence bit and values.
func modeBits(m *WorkMode) (present, noWorktree, inject bool) {
	if m == nil {
		return false, false, false
	}
	return true, m.NoWorktree, m.Inject
}

// workModeOf is the mode of the root repo is on runner r, nil for a runner
// that declared none (an old runner) or a repo that is none of its roots.
func workModeOf(r RunnerEntry, repo string) *WorkMode {
	m, ok := r.rootMode(repo)
	if !ok {
		return nil
	}
	return &WorkMode{NoWorktree: m.NoWorktree(), Inject: m.Inject()}
}

const (
	defaultQuiet   = 5 * time.Minute
	defaultBlocked = 5 * time.Minute
)

// WithDefaults fills what the opener left at zero. The deadline has no
// default (G41) and the queue timeout's zero means "none" (G29). The stream
// kind has only the lifecycle leg (F19), so its "any" is lifecycle.
func (c RunConditions) WithDefaults(kind protocol.TaskKind) RunConditions {
	if c.Quiet == 0 {
		c.Quiet = defaultQuiet
	}
	if c.Blocked == 0 {
		c.Blocked = defaultBlocked
	}
	if c.TurnEnd == protocol.TurnEndSignal_Unset {
		c.TurnEnd = protocol.TurnEndSignal_Any
	}
	if kind == protocol.TaskKind_Stream && c.TurnEnd == protocol.TurnEndSignal_Any {
		c.TurnEnd = protocol.TurnEndSignal_Lifecycle
	}
	return c
}

// ConditionsFromWire converts the request block; nil is the zero value.
// Rows/Cols are not on the block: the opener's initial size is.
func ConditionsFromWire(b *protocol.BackgroundConditions) RunConditions {
	if b == nil {
		return RunConditions{}
	}
	return RunConditions{
		Deadline:     time.Duration(b.DeadlineMs) * time.Millisecond,
		Quiet:        time.Duration(b.QuietMs) * time.Millisecond,
		Blocked:      time.Duration(b.BlockedMs) * time.Millisecond,
		QueueTimeout: time.Duration(b.QueueTimeoutMs) * time.Millisecond,
		TurnEnd:      b.TurnEnd,
	}
}

// Wire is the inverse of ConditionsFromWire, for listings.
func (c RunConditions) Wire() protocol.BackgroundConditions {
	return protocol.BackgroundConditions{
		DeadlineMs:     uint64(c.Deadline / time.Millisecond),
		QuietMs:        uint64(c.Quiet / time.Millisecond),
		BlockedMs:      uint64(c.Blocked / time.Millisecond),
		QueueTimeoutMs: uint64(c.QueueTimeout / time.Millisecond),
		TurnEnd:        c.TurnEnd,
	}
}

func (c RunConditions) toWAL(ev *WALEvent) {
	ev.TurnEnd = uint8(c.TurnEnd)
	ev.DeadlineMs = c.Deadline.Milliseconds()
	ev.QuietMs = c.Quiet.Milliseconds()
	ev.BlockedMs = c.Blocked.Milliseconds()
	ev.QueueTimeoutMs = c.QueueTimeout.Milliseconds()
	ev.Rows, ev.Cols = c.Rows, c.Cols
}

func conditionsFromWAL(ev WALEvent) RunConditions {
	return RunConditions{
		TurnEnd:      protocol.TurnEndSignal(ev.TurnEnd),
		Deadline:     time.Duration(ev.DeadlineMs) * time.Millisecond,
		Quiet:        time.Duration(ev.QuietMs) * time.Millisecond,
		Blocked:      time.Duration(ev.BlockedMs) * time.Millisecond,
		QueueTimeout: time.Duration(ev.QueueTimeoutMs) * time.Millisecond,
		Rows:         ev.Rows,
		Cols:         ev.Cols,
	}
}

// Errors SwitchRunMode answers (A-D19).
var (
	ErrSwitchQueued     = errors.New("run mode switch: task is queued")
	ErrSwitchNotActive  = errors.New("run mode switch: task is not running")
	ErrSwitchNotSession = errors.New("run mode switch: not a session task")
	ErrSwitchNotFound   = errors.New("run mode switch: no such task")
)

// DeadlineHit is one background deadline that has passed (A-D13).
type DeadlineHit struct {
	ID         string
	Reason     protocol.EndReason
	SwitchedAt int64 // the run's ModeSwitchedAt when the deadline was read
}

// remainingMs is the time left to an absolute deadline, on the server clock,
// for listings and events (0 when there is none or it has passed).
func remainingMs(at int64) uint64 {
	if at == 0 {
		return 0
	}
	if d := time.Until(time.Unix(0, at)); d > 0 {
		return uint64(d / time.Millisecond)
	}
	return 0
}
