package runner

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// Holding tasks across a DELIBERATE server restart — the runner's half.
// docs/superpowers/specs/2026-09-10-task-hold-across-server-restart-design.md

// TaskRegistry holds this runner PROCESS's live tasks.
//
// It exists ABOVE the connection, and that is the whole reason it exists.
// Session is created once per connection, so a task map living in it takes
// every task's cancel func, wake writer and relay with it when the link drops
// — which is fine when a disconnect kills the children and fatal when the
// point is to keep them. Same move the identity change made for RunnerID:
// minted once by the process, handed to each Session.
//
// Mint it with NewTaskRegistry and put it on Config before PersistLoop starts.
// A nil one is tolerated by Session (it makes its own, per connection) so that
// tests and the single-shot Run path keep working unchanged; only a runner that
// wants holds needs to supply one.
type TaskRegistry struct {
	mu    sync.Mutex
	tasks map[string]*taskEntry

	// launched is the profile each task's last run in this process started
	// under, resolved, by task id hex. Kept after the run ends: an ended task's
	// transcripts are still read, from this profile's store too (agents-reload
	// spec A10, A12). Never pruned: a few hundred bytes per task, for the life
	// of the process.
	launched map[string]AgentProfile

	// runs is each task's last run here that has not finished cleaning up, by
	// task id hex: its entry's over channel (awaitPreviousRun). Apart from
	// tasks, because a disconnect drops the entry there while the run is still
	// on its way out.
	runs map[string]chan struct{}

	// sender is the CURRENT connection's sender, installed by each Session as
	// it is built. A held task's messages have to reach whatever connection
	// exists when they are sent, not the one that existed when the task
	// started: before this, a re-adopted task wrote into a dead connection
	// forever (first seen as a oneshot's task log that stopped at the restart
	// while the child ran on).
	//
	// nil means one of two DIFFERENT things, which senderGone separates.
	sender TaskSender

	// senderGone says a sender was installed and has since been retired at a
	// disconnect, as opposed to never having been installed at all (a
	// single-shot Run, or a test driving a bare Session, both of which still
	// have to fall back to the caller's own sender).
	//
	// It exists because the SEND cannot tell us. peerSender.Send is
	// objproto SendMessage, and over UDP a datagram to a peer whose death has
	// not been noticed yet returns no error — measured at ~68s to notice, so
	// for a whole minute "no error" and "arrived" are unrelated. Retiring the
	// sender at the disconnect is the only signal available that does not
	// depend on the transport agreeing that the peer is gone.
	senderGone bool

	// answered is the sender whose connection's hello the server answered
	// (RunnerHelloResponse): the server closes a connection whose first
	// message is not its authentication, so a message the runner volunteers
	// (runner_config) waits for this (roots-reload review C1).
	answered TaskSender

	// sink is the current sender's controlSink, set beside it by the
	// connection that installed it; zero when none was (a bare Session in a
	// test). readsStreamed: the current connection's server answered with
	// reads_streamed_bodies (bodies-streamed spec B6). setSender clears both:
	// a new connection starts unknown.
	sink          controlSink
	readsStreamed bool
	// readsUpdateTargets: the current connection's server answered with
	// reads_update_targets (runner update); cleared by setSender as above.
	readsUpdateTargets bool
	// readsMaintenanceTargets: the current connection's server answered with
	// reads_maintenance_targets (maintenance operations); cleared likewise.
	readsMaintenanceTargets bool
	// readsHostTmp: the current connection's server answered with
	// reads_host_tmp, so its HostStats may carry the temp dir; cleared likewise.
	readsHostTmp bool
	// readsTaskExecPlace: the current connection's server answered with
	// reads_task_exec_place, so a task's start is followed by a
	// TaskExecPlace; cleared likewise.
	readsTaskExecPlace bool
	// readsTaskUsage: the current connection's server answered with
	// reads_task_usage (issue 4da8d0ab); cleared likewise.
	readsTaskUsage bool

	// usage is what the tasks here used, as last read (usage_report.go).
	usage usageReports

	// hold is the hold currently armed, if any. Set by a HoldTasksRequest and
	// cleared when it expires, when the children are killed, or when the
	// server accepts or refuses each task after the reconnect.
	hold *armedHold

	// pending holds the ids, by task id hex, of tasks whose OpenExec has
	// arrived but which are not registered yet: the OpenExec stream is fetched
	// on a goroutine of its own, so a CancelTask can overtake it. true means one did. The task is then
	// refused at registration rather than started, because handleCancelTask has
	// already told the server it is over.
	//
	// Scoped to that window on purpose. A record keyed by task id alone and
	// kept for a while also refused the NEXT run of the same id: a resume
	// reuses the id, and an interactive session whose mux stops is cancelled
	// by the server just as the runner forgets it, so `session new --resume`
	// straight after would have been refused.
	pending map[string]bool

	// running counts the task goroutines (startTask); idle, when set, is
	// closed as it reaches zero. ending refuses new ones: see EndTasks.
	running int
	idle    chan struct{}
	ending  bool
}

// armedHold is a promise this runner made to a server that was going down: keep
// these children alive with no server until the deadline.
type armedHold struct {
	id       protocol.HoldID
	deadline time.Time
	// tasks is what was acked, by task id hex. The report on reconnect is
	// built from this, and anything the server does not accept is killed.
	tasks map[string]bool
	timer *time.Timer
}

// TaskSender is the part of a Session's sender a held task needs: its
// lifecycle messages. Declared here rather than reusing the Session field's
// type so the registry does not depend on the connection plumbing.
type TaskSender interface {
	Send(data []byte) error
}

// ErrNoConnection says a task message could not leave this runner: the
// connection it would have used has been retired and no hold is armed, so
// there is nothing left to wait for.
//
// Returned rather than swallowed. The alternative — writing into the dead
// sender and returning whatever the transport felt like returning — is
// indistinguishable from success over UDP, which is how a finished task's own
// TaskFinished went missing with nothing in any log to say so.
var ErrNoConnection = errors.New("runner: no live connection for a task message")

// sendWhenConnected sends a task's message on whatever connection is current.
// It exists because a re-adopted oneshot's TaskFinished went to the connection
// the task STARTED on, so the server never learned the task had ended and the
// row stayed Running forever.
//
// A hold is waited out. A RETIRED connection is not: waiting would be waiting
// for a delivery that cannot land anyway, because the disconnect that retired
// it also made the server fail the task, and TaskStore.Finish will not
// overwrite a row that is already Failed. So the message is reported lost
// instead — which is the part that was missing, not the delivery.
func (r *TaskRegistry) sendWhenConnected(data []byte, fallback TaskSender) error {
	if r == nil {
		if fallback != nil {
			return fallback.Send(data)
		}
		return nil
	}
	for {
		r.mu.Lock()
		sender, gone, held := r.sender, r.senderGone, r.hold != nil
		r.mu.Unlock()
		if held {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if sender != nil {
			return sender.Send(data)
		}
		if gone {
			return ErrNoConnection
		}
		// Nobody ever installed one: a single-shot Run, or a test driving a
		// bare Session. Use what the caller has and behave as before.
		if fallback == nil {
			return nil
		}
		return fallback.Send(data)
	}
}

// setSender installs the current connection's sender. Called by each Session.
func (r *TaskRegistry) setSender(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.sender, r.senderGone = s, false
	r.sink, r.readsStreamed, r.readsUpdateTargets, r.readsMaintenanceTargets, r.readsHostTmp, r.readsTaskExecPlace, r.readsTaskUsage = controlSink{}, false, false, false, false, false, false
	r.mu.Unlock()
}

// setControlSink records sink as s's connection's, while s is current.
func (r *TaskRegistry) setControlSink(s TaskSender, sink controlSink) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.sink = sink
	}
	r.mu.Unlock()
}

// setServerReadsStreamed records that s's server reads streamed bodies, while
// s is current.
func (r *TaskRegistry) setServerReadsStreamed(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.readsStreamed = true
	}
	r.mu.Unlock()
}

func (r *TaskRegistry) serverReadsStreamed() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.readsStreamed
}

// controlSinkOf is s's connection's sink and whether its server reads
// streamed bodies; ok is false unless s is current and has a sink.
func (r *TaskRegistry) controlSinkOf(s TaskSender) (sink controlSink, reads, ok bool) {
	if r == nil || s == nil {
		return controlSink{}, false, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sender != s || r.sink.Send == nil {
		return controlSink{}, false, false
	}
	return r.sink, r.readsStreamed, true
}

// clearSender retires a connection's sender when that connection ends.
//
// Compare-and-clear on purpose: a reconnect installs its sender from a new
// Session while the previous one is still unwinding, and an unconditional
// clear there would retire the LIVE connection because the dead one's
// teardown ran second.
func (r *TaskRegistry) clearSender(s TaskSender) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.sender == s {
		r.sender, r.senderGone = nil, true
	}
	r.mu.Unlock()
}

func NewTaskRegistry() *TaskRegistry {
	return &TaskRegistry{tasks: make(map[string]*taskEntry)}
}

// Every method tolerates a nil receiver. Reading a nil MAP is legal in Go and
// several call sites relied on that before the map became this type, so a nil
// registry has to keep meaning "no tasks" rather than panicking — which is
// what it did the moment the map moved behind a mutex.
func (r *TaskRegistry) get(taskIDHex string) (*taskEntry, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.tasks[taskIDHex]
	return e, ok
}

func (r *TaskRegistry) setLaunched(taskIDHex string, p AgentProfile) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.launched == nil {
		r.launched = make(map[string]AgentProfile)
	}
	r.launched[taskIDHex] = p
}

// launchedAs is the profile this process last started the task under.
func (r *TaskRegistry) launchedAs(taskIDHex string) (AgentProfile, bool) {
	if r == nil {
		return AgentProfile{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.launched[taskIDHex]
	return p, ok
}

func (r *TaskRegistry) put(taskIDHex string, e *taskEntry) {
	if r == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tasks == nil {
		r.tasks = make(map[string]*taskEntry)
	}
	r.tasks[taskIDHex] = e
}

// beginPending marks a task as on its way in (see pending). Called from the
// receive loop, synchronously, before the goroutine that will register it, so
// a CancelTask delivered after the OpenExec always finds the mark.
func (r *TaskRegistry) beginPending(taskIDHex string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = make(map[string]bool)
	}
	r.pending[taskIDHex] = false
}

// endPending drops the mark. Deferred by the goroutine beginPending precedes,
// so a spawn path that gives up before registering does not leave one behind.
func (r *TaskRegistry) endPending(taskIDHex string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, taskIDHex)
}

// putUnlessCancelled is put for the two spawn paths: it refuses a task whose
// CancelTask arrived while it was pending. false means the caller must not
// start it.
func (r *TaskRegistry) putUnlessCancelled(taskIDHex string, e *taskEntry) bool {
	if r == nil {
		return true
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	cancelled := r.pending[taskIDHex] || r.ending
	delete(r.pending, taskIDHex)
	if cancelled {
		return false
	}
	if r.tasks == nil {
		r.tasks = make(map[string]*taskEntry)
	}
	r.tasks[taskIDHex] = e
	if e.over != nil {
		if r.runs == nil {
			r.runs = make(map[string]chan struct{})
		}
		r.runs[taskIDHex] = e.over
	}
	return true
}

// previousRunWait bounds awaitPreviousRun. What it waits for is a git status
// and a worktree removal; an agent the server gave up on and this runner still
// has would hold it for ever.
const previousRunWait = 15 * time.Second

// awaitPreviousRun waits until the task's last run on this runner has cleaned
// up after itself. The runner reports a run's end first and then removes its
// worktree if clean, so a task resumed on that report would otherwise start in
// a directory about to be deleted. false means the wait ran out.
func (r *TaskRegistry) awaitPreviousRun(ctx context.Context, taskIDHex string, limit time.Duration) bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	over := r.runs[taskIDHex]
	r.mu.Unlock()
	if over == nil {
		return true
	}
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-over:
		return true
	case <-ctx.Done():
	case <-t.C:
	}
	return false
}

// runOver marks e's run as cleaned up, for awaitPreviousRun.
func (r *TaskRegistry) runOver(taskIDHex string, e *taskEntry) {
	close(e.over)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs[taskIDHex] == e.over {
		delete(r.runs, taskIDHex)
	}
}

// startTask counts one task goroutine until done is called. ok is false once
// EndTasks has begun: the task must not start.
func (r *TaskRegistry) startTask() (done func(), ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ending {
		return nil, false
	}
	r.running++
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.running--; r.running == 0 && r.idle != nil {
			close(r.idle)
			r.idle = nil
		}
	}, true
}

// TaskEndTimeout is how long an exiting runner waits in EndTasks. Longer than
// the 2 s after which objtrsf SIGKILLs a process group that ignored SIGTERM,
// shorter than the 5 s after which scripts/daemon.py kills the runner.
const TaskEndTimeout = 4 * time.Second

// EndTasks ends every task and waits, at most d, until their goroutines have
// returned: the child reaped, the worktree removed or kept. It returns how many
// had not. Children of exec_run are not counted. For a runner that is going
// away, after its last connection: no task starts afterwards, and an armed hold
// is dropped, there being no reconnect to keep it for.
//
// On Windows a cancel ends only the agent's own process. A child it leaves
// behind that has the output pipes open keeps the task past the wait.
//
// OnConnect only cancels. A process that exits on that takes the tasks'
// goroutines with it, and with them the timer that SIGKILLs an agent which
// ignores SIGTERM, so that agent outlived its runner.
func (r *TaskRegistry) EndTasks(d time.Duration) (left int) {
	if r == nil {
		return 0
	}
	r.disarm()
	r.mu.Lock()
	r.ending = true // so nothing is registered after the snapshot below
	r.mu.Unlock()
	for _, e := range r.snapshot() {
		if e != nil {
			r.endNow(e)
		}
	}
	r.mu.Lock()
	if r.running == 0 {
		r.mu.Unlock()
		return 0
	}
	if r.idle == nil {
		r.idle = make(chan struct{})
	}
	idle := r.idle
	r.mu.Unlock()
	select {
	case <-idle:
		return 0
	case <-time.After(d):
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// ptyCancelGrace is how long a cancelled PTY session gets to end through its
// hangup ladder (objtrsf: SIGHUP, SIGTERM after 1 s, SIGKILL after 2 s) before
// its context is cancelled as a backstop. A var so a test can shorten it.
var ptyCancelGrace = 5 * time.Second

// setRelay publishes a registered task's relay to cancelTask and EndTasks.
func (r *TaskRegistry) setRelay(e *taskEntry, rl *sessionRelay) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.relay = rl
}

// endNow cancels a task's context and wakes its relay. One that a hold detached
// is parked until a rebind or endInput; neither disarming the hold nor the
// cancel wakes it, and the task's goroutine then never returned.
//
// Not under r.mu: the relay asks holdArmed while holding its own lock.
func (r *TaskRegistry) endNow(e *taskEntry) {
	r.mu.Lock()
	rl := e.relay
	r.mu.Unlock()
	if rl != nil {
		rl.endInput()
	}
	e.cancel()
}

// cancelTask cancels a registered task and reports true. Otherwise it reports
// false, and if the task is pending it marks it so putUnlessCancelled refuses
// it. One critical section, so a registration cannot land between the lookup
// and the mark.
func (r *TaskRegistry) cancelTask(taskIDHex string) bool {
	if r == nil {
		return false
	}

	r.mu.Lock()
	// Pending beside an entry is a resume waiting for the run before it to
	// end (awaitPreviousRun): the cancel is for the resume.
	if _, ok := r.pending[taskIDHex]; ok {
		r.pending[taskIDHex] = true
	}
	if e, ok := r.tasks[taskIDHex]; ok && e != nil {
		rl := e.relay
		r.mu.Unlock()
		// An interactive session is ended through its input, so the child is
		// hung up rather than SIGKILLed (relay.endInput); the context cancel
		// follows as a backstop. A session without a PTY has nothing to hang
		// up: its input ends too, and its context is cancelled at once, which
		// TERMs its process group and KILLs it after a grace, as the stream
		// kind's (A-D33, A-D16). Everything else is cancelled at once.
		if rl != nil {
			rl.endInput()
			if e.noPTY {
				e.cancel()
				return true
			}
			time.AfterFunc(ptyCancelGrace, e.cancel)
			return true
		}
		e.cancel()
		return true
	}
	r.mu.Unlock()
	return false
}

// remove drops a task, unless a hold is armed and covers it: a held task
// outlives the goroutine that ran it, because that goroutine's deferred
// cleanup fires on the disconnect this hold exists to survive.
//
// e is the run being dropped. Another entry under the id is a later run's, and
// stays: losing it leaves a live child that no cancel reaches.
func (r *TaskRegistry) remove(taskIDHex string, e *taskEntry) {
	if r == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hold != nil && r.hold.tasks[taskIDHex] {
		return
	}
	if r.tasks[taskIDHex] == e {
		delete(r.tasks, taskIDHex)
	}
}

func (r *TaskRegistry) snapshot() map[string]*taskEntry {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]*taskEntry, len(r.tasks))
	for k, v := range r.tasks {
		out[k] = v
	}
	return out
}

// holdArmed reports whether a hold is currently in force. The disconnect path
// reads it to decide whether to cancel every task context or leave the
// children running — which is the difference between today's behaviour and a
// hold, made into one visible decision.
func (r *TaskRegistry) holdArmed() bool {
	if r == nil {
		return false
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hold != nil
}

// liveHeldTasks is the set a hold may cover: tasks whose child is actually
// RUNNING. An entry exists from registration, which is before the worktree is
// created and before anything is spawned, so acking every entry would promise
// children that do not exist and the server would write task_held for them.
func (r *TaskRegistry) liveHeldTasks() []string {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.tasks))
	for id, e := range r.tasks {
		if e != nil && e.childLive() {
			out = append(out, id)
		}
	}
	return out
}

// arm records a hold and starts its timer. Returns the task ids it covers.
func (r *TaskRegistry) arm(id protocol.HoldID, window time.Duration, ids []string, onExpire func()) {
	if r == nil {
		return
	}

	r.mu.Lock()
	if r.hold != nil && r.hold.timer != nil {
		r.hold.timer.Stop()
	}
	covered := make(map[string]bool, len(ids))
	for _, t := range ids {
		covered[t] = true
	}
	h := &armedHold{id: id, deadline: time.Now().Add(window), tasks: covered}
	r.hold = h
	r.mu.Unlock()
	// The timer runs on the runner's own monotonic clock from the moment the
	// request ARRIVED, not from the server's stamp: the two are never
	// compared, and this one is the promise actually being kept.
	h.timer = time.AfterFunc(window, onExpire)
}

// disarm forgets the hold and returns it, stopping its timer.
func (r *TaskRegistry) disarm() *armedHold {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.hold
	r.hold = nil
	if h != nil && h.timer != nil {
		h.timer.Stop()
	}
	return h
}

// heldReport is what rides in RunnerHello: everything this process is still
// holding, each entry carrying the ticket its agent is still presenting.
func (r *TaskRegistry) heldReport() protocol.HeldTasksReport {
	if r == nil {
		return protocol.HeldTasksReport{}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	var rep protocol.HeldTasksReport
	if r.hold == nil {
		return rep
	}
	rep.HoldId = r.hold.id
	tasks := make([]protocol.HeldTask, 0, len(r.hold.tasks))
	for id := range r.hold.tasks {
		e := r.tasks[id]
		if e == nil || !e.childLive() {
			continue // died during the gap; do not promise it
		}
		var tid protocol.TaskID
		raw, err := hex.DecodeString(id)
		if err != nil || len(raw) != len(tid.Id) {
			continue
		}
		copy(tid.Id[:], raw)
		tasks = append(tasks, protocol.HeldTask{TaskId: tid, Ticket: e.ticket})
	}
	rep.SetTasks(tasks)
	return rep
}

// killHeldExcept ends every held child the server did not accept, and clears
// the hold. Called with the accepted list from RunnerHelloResponse.
//
// Absence is the signal, not presence: an accepted-list the server forgot to
// fill kills children, which is loud and recoverable, where a refused-list it
// forgot to fill would strand them silently. It is also the only path that
// reaches a task cancelled while it was held — CancelTask can never be
// delivered to one.
func (r *TaskRegistry) killHeldExcept(accepted map[string]bool, log *slog.Logger) {
	h := r.disarm()
	if h == nil {
		return
	}
	for id := range h.tasks {
		if accepted[id] {
			continue
		}
		e, ok := r.get(id)
		if !ok || e == nil {
			continue
		}
		log.Info("hold: killing a child the server did not re-adopt", "task", id)
		r.endNow(e)
		r.remove(id, e)
	}
}

// killHeldTask ends ONE held child and stops the hold promising it, leaving
// every other held task alone.
//
// The rebind path needs a per-task form: the server rebinds them one at a
// time, so a failure on one says nothing about the others — which is why this
// does not disarm the way killHeldExcept and killAllHeld do.
//
// It drops the id from the covered set BEFORE removing the entry, because
// remove() deliberately refuses to drop a task the hold still names.
func (r *TaskRegistry) killHeldTask(taskIDHex, why string, log *slog.Logger) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.hold != nil {
		delete(r.hold.tasks, taskIDHex)
	}
	e := r.tasks[taskIDHex]
	r.mu.Unlock()
	if e == nil {
		return
	}
	log.Warn("hold: killing the child of a rebind that failed", "task", taskIDHex, "reason", why)
	r.endNow(e)
	r.remove(taskIDHex, e)
}

// killAllHeld ends every held child. The expiry path: the window passed with
// no server coming back.
func (r *TaskRegistry) killAllHeld(log *slog.Logger) {
	h := r.disarm()
	if h == nil {
		return
	}
	for id := range h.tasks {
		e, ok := r.get(id)
		if !ok || e == nil {
			continue
		}
		log.Warn("hold: window expired, killing the child", "task", id)
		r.endNow(e)
		r.remove(id, e)
	}
}

// holdCtxRoot is the context every task is rooted at when a TaskRegistry is
// supplied: the PROCESS's context, not the connection's.
//
// Without this, taskCtx descends from the per-connection runCtx and every
// child dies the moment the link drops — which is correct today and is exactly
// what a hold has to prevent. With it, the disconnect path makes an explicit
// choice instead (see Session.cancelTasksUnlessHeld).
func (r *TaskRegistry) rootCtx(processCtx context.Context) context.Context {
	if processCtx == nil {
		return context.Background()
	}
	return processCtx
}

// --- Session side of the hold ------------------------------------------------

// handleHoldTasks answers a shutting-down server's request to keep this
// runner's children alive.
//
// Order matters: stop draining FIRST, then ack. The ack means "I have stopped
// reading these tasks' output", which is what lets the server treat the drain
// boundary as a statement instead of a guess — after it, no new frame can
// follow for a held session, so whatever is still in flight is bounded and the
// server can capture a screen that is actually current.
func (s *Session) handleHoldTasks(req *protocol.HoldTasksRequest) {
	log := s.logger()
	if s.reg == nil {
		// No process-level registry: this runner cannot hold anything, and
		// acking would promise what it will not keep.
		log.Info("hold: requested but this runner has no task registry")
		return
	}
	window := time.Duration(req.HoldMs) * time.Millisecond
	if window <= 0 {
		return
	}

	// Only tasks with a LIVE child. An entry exists from registration, which
	// precedes the worktree and the spawn, so acking every entry would have
	// the server writing task_held for children that do not exist.
	ids := s.reg.liveHeldTasks()

	// ARM FIRST, THEN DETACH. This order is not cosmetic and the other one is
	// not merely racy — it fails every time.
	//
	// detach() wakes whatever is parked in the relay, and the relay decides
	// between "gap" and "end" by asking whether a hold is armed. Detaching
	// before arming therefore wakes the frame reader into a window where
	// far == nil and holdArmed() is still false, so it takes the END branch
	// and returns io.EOF. That return closes agentexec's stdin pipe, which
	// ends io.Copy(pty, pipeOut), which fires its SIGHUP -> SIGTERM -> SIGKILL
	// ladder at the child. Measured on a dummy instance: the server armed, the
	// runner logged "leaving children alive", and the child was dead before
	// the next sample.
	s.reg.arm(req.HoldId, window, ids, func() {
		// The window passed with no server coming back.
		s.reg.killAllHeld(s.logger())
	})

	// Now stop draining. Each relay parks its reads and retains what it cannot
	// forward, so the PTY buffer fills behind it and nothing is dropped; the
	// kernel is the gap buffer.
	for _, id := range ids {
		if e, ok := s.reg.get(id); ok && e != nil && e.relay != nil {
			e.relay.detach()
		}
	}

	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_HoldTasksAck
	ack := protocol.HoldTasksAck{HoldId: req.HoldId}
	frame := []byte{byte(appwire.AppKind_RunnerControl)}
	tasks := make([]protocol.TaskID, 0, len(ids))
	for _, id := range ids {
		var tid protocol.TaskID
		raw, err := hex.DecodeString(id)
		if err != nil || len(raw) != len(tid.Id) {
			continue
		}
		copy(tid.Id[:], raw)
		tasks = append(tasks, tid)
	}
	if !ack.SetTasks(tasks) {
		log.Error("hold: too many tasks for one ack", "count", len(tasks))
		return
	}
	m.SetHoldTasksAck(ack)
	inline := m.MustAppend(frame)
	var err error
	if sink, reads, ok := s.reg.controlSinkOf(s.Sender); ok {
		// An ack of more ids than one datagram holds goes as
		// hold_tasks_ack_streamed, its ids on a stream (bodies-streamed B9).
		var l protocol.TaskIDList
		l.SetTasks(tasks)
		body := l.MustAppend(nil)
		err = sendControlStreamable(sink, reads, inline, body, func(streamID uint64) ([]byte, error) {
			var sm protocol.RunnerMessage
			sm.Kind = protocol.RunnerMessageType_HoldTasksAckStreamed
			sm.SetHoldTasksAckStreamed(protocol.HoldTasksAckStreamed{HoldId: req.HoldId, TasksStreamId: streamID})
			return sm.Append(frame)
		})
	} else {
		err = s.Sender.Send(inline)
	}
	if err != nil {
		log.Warn("hold: ack send failed", "err", err)
		return
	}
	log.Info("hold: armed", "tasks", len(tasks), "window", window)
}

// handleRebindSession points a held task's relay at a fresh server stream.
//
// The PTY, the child and everything spliced to it are untouched: only the far
// end of the relay changes, which is why agentexec — holding the relay as its
// stream for the whole session — never learns that anything happened.
func (s *Session) handleRebindSession(req *protocol.RebindSessionRequest) {
	log := s.logger()
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	e, ok := s.reg.get(taskIDHex)
	if !ok || e == nil || e.relay == nil {
		s.reportRebindFailed(req.TaskId, "no held session for this task")
		return
	}
	if !e.childLive() {
		// The child died between the report and this request. Answered with
		// the existing lifecycle vocabulary rather than a new message: the
		// server already handles TaskFinished as Finish + UnbindTask + Revoke.
		s.reportRebindFailed(req.TaskId, "child exited during the gap")
		return
	}
	// The same wait handleOpenExec uses: the server creates the stream and we
	// look it up by id, which can take a moment to arrive.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId))
	if stream == nil {
		s.reportRebindFailed(req.TaskId, "stream lookup failed")
		return
	}
	e.relay.rebind(stream)
	log.Info("hold: session rebound", "task", taskIDHex, "stream", req.StreamId)
}

// reportRebindFailed tells the server a rebind cannot be honoured, using
// TaskFinished so no new message type is needed for a case the existing
// lifecycle already describes: the task is over — AND ends the child, because
// saying the task is over while it runs on is what left one behind.
//
// A held child survives the gap on purpose, and three things could end that:
// a rebind, the server refusing it (killHeldExcept), or the window passing
// (killAllHeld). This was the fourth outcome and it had no branch — the server
// came back, asked for a rebind, the rebind failed, and the child stayed alive
// with nothing able to reach it while handleOpenExec spawned a fresh one in
// its place. Measured on the live fleet: one failure in 24 rebinds left a
// claude holding ~440MB plus an MCP child of its own, in no task row, with the
// runner still holding its PTY.
//
// Every reason reaches this one funnel and all three are safe here: "no held
// session" has no entry to kill, "child exited during the gap" is already
// dead and only its registry entry goes, and "stream lookup failed" is the
// one that was leaking. The child's own exit will report a second
// TaskFinished; the store's Finish is a no-op on an already-terminal task, so
// the first — this one, with the reason — is what the operator sees.
func (s *Session) reportRebindFailed(tid protocol.TaskID, why string) {
	taskIDHex := hex.EncodeToString(tid.Id[:])
	s.logger().Warn("hold: rebind failed", "task", taskIDHex, "reason", why)
	s.reg.killHeldTask(taskIDHex, why, s.logger())
	var m protocol.RunnerMessage
	m.Kind = protocol.RunnerMessageType_TaskFinished
	m.SetTaskFinished(protocol.TaskFinished{
		TaskId:       tid,
		ExitCode:     -1,
		ErrorMessage: []byte("rebind_failed: " + why),
	})
	_ = s.Sender.Send(m.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)}))
}

// retireSender withdraws this connection's sender from the registry that
// outlives it, so a task finishing after the link is gone is told the message
// cannot leave rather than writing it into a dead socket.
//
// Paired with cancelTasksUnlessHeld at the one disconnect point, and separate
// from it because it applies whether or not a hold is armed: a held task waits
// for the next connection, and it is the NEXT Session's setSender that ends
// that wait.
func (s *Session) retireSender() {
	if s.reg == nil || s.Sender == nil {
		return
	}
	s.reg.clearSender(s.Sender)
}

// cancelTasksUnlessHeld is the disconnect decision, and it is the whole reason
// task contexts were moved off the connection.
//
// With a hold armed the children stay and their relays park. Without one every
// task is cancelled, which is what used to happen implicitly through context
// parentage — the same outcome, now written down where it can be read.
func (s *Session) cancelTasksUnlessHeld() {
	if s.reg == nil {
		return
	}
	if s.reg.holdArmed() {
		s.logger().Info("disconnect: a hold is armed, leaving children alive")
		return
	}
	for id, e := range s.reg.snapshot() {
		if e == nil {
			continue
		}
		e.cancel()
		s.reg.remove(id, e)
	}
}
