package gate

import (
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// Record is what a task holds and who created it.
type Record struct {
	Grant   authority.Grant
	Creator protocol.TaskID
	// Owner is the user the task belongs to, zero for the operator. It bounds
	// which runners the caller may be told about; it grants nothing.
	Owner protocol.TaskID
}

// Facts is the server state the gate reads. The server has exactly one
// implementation; every method is a read.
type Facts interface {
	// LiveRecord is the record of a task a connection acts as, when the task
	// holds anything now: false when the record is gone (pruned while a
	// connection stayed open), or the task is a credential that is not live,
	// or whose stored key is not credKey.
	LiveRecord(task protocol.TaskID, credKey [32]byte) (Record, bool)
	// Children is the creator index: creator hex → its children's hexes.
	Children() map[string][]string
	TaskExists(taskHex string) bool

	// The registered forward / exec with this id, as its registry holds it.
	ForwardOf(id uint64) (ForwardFacts, bool)
	ExecOf(id uint64) (ExecFacts, bool)
	// The retention of a task's recorded run (run 0: the latest) and the run
	// that resolved to; false when there is none (or no record store).
	RecordRetention(taskHex string, run uint32) (forever bool, ttl time.Duration, resolved uint32, ok bool)
	// RunEnded: run of the task is over -- the task is gone, is on another
	// run, or is no longer Running or Detached. Run 0 is a forward with no
	// run recorded, which only a test builds; it ends with the task.
	RunEnded(taskHex string, run uint32) bool
	// ConnGeneration: the generation of the connection whose identity is
	// recorded for cid; false when none is (its teardown forgot it, or it
	// never identified).
	ConnGeneration(cid objproto.ConnectionID) (uint64, bool)
	// RunnerConnCurrent: a runner is registered on cid and no newer
	// connection of the same runner has displaced it.
	RunnerConnCurrent(cid objproto.ConnectionID) bool
	// RunnerCurrentFor: cid is runner r's current connection.
	RunnerCurrentFor(cid objproto.ConnectionID, r protocol.RunnerID) bool
	// RecordDefault: the server records a session that says nothing (--record).
	RecordDefault() bool
	// Schedule: a stored schedule's grant, record flag and bound task ("" when
	// it is not bound).
	Schedule(id string) (StoredSchedule, bool)
	// IssueOfTask: the issue whose decision started or resumed the task, as
	// the task row's issue_id names it; false for none (or no issue store).
	IssueOfTask(taskHex string) (issueHex string, ok bool)

	// The board's reach decisions, agentboard's own: for the board state the
	// agent connection cid holds (false when it holds none), or for a task
	// named by id. The gate only asks; it keeps no copy of the rules.
	// The cid forms answer for task only: a board state that belongs to
	// another task answers no.
	BoardPublishable(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool
	BoardReadable(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool
	BoardSubscribes(cid objproto.ConnectionID, task protocol.TaskID, topic string) bool
	BoardPublishableBy(task protocol.TaskID, topic string) bool
	BoardGrantableBy(task protocol.TaskID, topic string) bool
	// The topic a retained message / an archive is on, for a read that names
	// the message or the archive rather than the topic.
	BoardSeqTopic(seq uint64) (string, bool)
	BoardArchiveTopic(id string) (string, bool)

	// Runner messages (RunnerRouter): cid is the connection of the runner the
	// task is assigned to (today's Registry ownsTask: a displaced connection
	// of the same runner owns nothing); the connection a data-plane grant was
	// issued on; whether an answer of kind to requestID is awaited from cid.
	RunnerOwnsTask(cid objproto.ConnectionID, taskHex string) bool
	// RunnerServes: the runner on key takes owner's tasks.
	RunnerServes(key []byte, owner protocol.TaskID) bool
	// LastRunner is the runner the task runs on, or ran on last; false for a
	// task the store does not hold or one no runner was given since its last
	// resume.
	LastRunner(taskHex string) (protocol.RunnerID, bool)
	DataPlaneGrantRunner(grant [16]byte) (objproto.ConnectionID, bool)
	AwaitsAnswer(cid objproto.ConnectionID, kind AnswerKind, requestID uint32) bool
}

// StoredSchedule is what a firing acts with: the schedule as the store holds it.
type StoredSchedule struct {
	Grant     authority.Grant
	Record    bool
	BoundTask string
	// Creator is the task that created the schedule ("" = the operator):
	// the schedule's target while it has no bound task.
	Creator string
}

// ForwardFacts is one registered port forward: what a forward permit is
// checked against and what a ForwardEnd covers.
type ForwardFacts struct {
	ID         uint64
	TaskHex    string
	Direction  protocol.PortForwardDirection
	Host       bool   // the runner's end is on its host (RegisterPortForwardRequest.host)
	TargetHost string // -L: the host the runner dials, as the registration wrote it
	TargetPort uint16
	BindAddr   string // -R: the address the runner binds; "" = the runner's default, 127.0.0.1
	BindPort   uint16
	ClientCID  objproto.ConnectionID // the client connection that registered it
	ClientGen  uint64                // that connection's generation
	Run        uint32                // the task's run it was registered on
	RunnerCID  string                // the runner connection holding its runner-side state; "" for none
}

// ExecFacts is one registered exec.
type ExecFacts struct {
	ID        uint64
	TaskHex   string
	RunnerID  protocol.RunnerID
	ClientCID objproto.ConnectionID
	ClientGen uint64
	RunnerCID string // the runner connection it was opened on
	HasAction bool
	Action    [16]byte
	// Host: opened on the runner's host through exec_host (ExecRunRequest.host),
	// not where the task's agent runs through exec_run.
	Host bool
}
