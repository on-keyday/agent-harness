package authority

import "github.com/on-keyday/agent-harness/runner/protocol"

// Refusal is why a caller cannot make a request, whatever it names: the page
// draws the button that sends it as unavailable, with this as the reason.
type Refusal struct {
	// Operator: only the operator may, and no capability changes that.
	Operator bool
	// Needs are the bits one of which would open it. Zero when Operator is set.
	Needs protocol.Capability
}

// operatorOnly are the requests the server answers to nobody but the operator,
// whatever the caller holds. server's TestAUserIsRefusedWhatIsTheOperators
// checks each against the server.
var operatorOnly = map[protocol.TaskControlKind]bool{
	protocol.TaskControlKind_RunnerServes:    true,
	protocol.TaskControlKind_OidcShow:        true,
	protocol.TaskControlKind_OidcSet:         true,
	protocol.TaskControlKind_OidcProviderSet: true,
	protocol.TaskControlKind_OidcProviderRm:  true,
	protocol.TaskControlKind_UserInvite:      true,
	protocol.TaskControlKind_UserUnlink:      true,
	protocol.TaskControlKind_UserEnable:      true,
	protocol.TaskControlKind_UserExpiry:      true,
}

// OperatorOnly reports whether kind is one of those.
func OperatorOnly(kind protocol.TaskControlKind) bool { return operatorOnly[kind] }

// OperatorAct is the act key of what only the operator may do through a request
// others may send too, such as re-keying a user.
const OperatorAct = "operator"

// acts are the requests whose kind alone does not say what they need, by the
// name the page's buttons use. Every other act is named by its kind.
var acts = map[string]*protocol.TaskControlRequest{
	"file push": act(protocol.TaskControlKind_OpenFileTransfer, func(r *protocol.TaskControlRequest) {
		r.SetOpenFileTransfer(protocol.OpenFileTransferRequest{Direction: protocol.FileTransferDirection_Push})
	}),
	"file pull": act(protocol.TaskControlKind_OpenFileTransfer, func(r *protocol.TaskControlRequest) {
		r.SetOpenFileTransfer(protocol.OpenFileTransferRequest{Direction: protocol.FileTransferDirection_Pull})
	}),
	"file delete": act(protocol.TaskControlKind_OpenFileTransfer, func(r *protocol.TaskControlRequest) {
		r.SetOpenFileTransfer(protocol.OpenFileTransferRequest{Direction: protocol.FileTransferDirection_Delete})
	}),
	"file mkdir": act(protocol.TaskControlKind_OpenFileTransfer, func(r *protocol.TaskControlRequest) {
		r.SetOpenFileTransfer(protocol.OpenFileTransferRequest{Direction: protocol.FileTransferDirection_Mkdir})
	}),
	"spawn":  act(protocol.TaskControlKind_OpenInteractive, openAct(protocol.TaskID{})),
	"resume": act(protocol.TaskControlKind_OpenInteractive, openAct(someTask)),
	"decide start": act(protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) {
		r.SetIssueDecide(protocol.IssueDecideRequest{})
	}),
	"decide resume": act(protocol.TaskControlKind_IssueDecide, func(r *protocol.TaskControlRequest) {
		var d protocol.IssueDecideRequest
		d.SetTaskPresent(true)
		d.SetTaskId(someTask)
		r.SetIssueDecide(d)
	}),
	"record on":  act(protocol.TaskControlKind_RecordSwitch, recordAct(true)),
	"record off": act(protocol.TaskControlKind_RecordSwitch, recordAct(false)),
}

var someTask = protocol.TaskID{Id: [16]byte{1}}

func act(k protocol.TaskControlKind, set func(*protocol.TaskControlRequest)) *protocol.TaskControlRequest {
	r := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k}}
	set(r)
	return r
}

// openAct is a detached open, which needs the least: a page that also takes the
// control seat is refused that part by the server.
func openAct(resume protocol.TaskID) func(*protocol.TaskControlRequest) {
	return func(r *protocol.TaskControlRequest) {
		var oi protocol.OpenInteractiveRequest
		oi.ResumeTaskId = resume
		oi.SetDetached(true)
		r.SetOpenInteractive(oi)
	}
}

func recordAct(on bool) func(*protocol.TaskControlRequest) {
	return func(r *protocol.TaskControlRequest) {
		var rs protocol.RecordSwitchRequest
		rs.SetOn(on)
		r.SetRecordSwitch(rs)
	}
}

// Refused is every act a caller that is not the operator is sure to be refused
// with the bits in held, by act name: a request kind's name, or one of acts.
// It errs toward leaving an act out, as MaySatisfy does: scope, conditions and
// what a lookup decides are not in it, so an act that is absent may still be
// refused, and one that is present never succeeds.
func Refused(held protocol.Capability) map[string]Refusal {
	out := map[string]Refusal{OperatorAct: {Operator: true}}
	for _, k := range requestKinds() {
		switch {
		case operatorOnly[k]:
			out[k.String()] = Refusal{Operator: true}
		case !MaySatisfy(k, held):
			out[k.String()] = refusalOf(Variants(k), held)
		}
	}
	for name, r := range acts {
		if !satisfies(RequestNeed(r), held) {
			out[name] = refusalOf([]*protocol.TaskControlRequest{r}, held)
		}
	}
	return out
}

// IsAct reports whether name is one Refused can answer.
func IsAct(name string) bool {
	if name == OperatorAct || acts[name] != nil {
		return true
	}
	for _, k := range requestKinds() {
		if k.String() == name {
			return true
		}
	}
	return false
}

// requestKinds are the kinds a client sends.
func requestKinds() []protocol.TaskControlKind {
	var out []protocol.TaskControlKind
	for v := 0; v < 256; v++ {
		k := protocol.TaskControlKind(v)
		switch RequestNeed(&protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: k}}).Class {
		case NeedBits, NeedNone, NeedIdentity:
			out = append(out, k)
		}
	}
	return out
}

func satisfies(n Need, held protocol.Capability) bool {
	if n.Class != NeedBits {
		return true
	}
	for _, c := range n.Clauses {
		if c.AnyOf&held == 0 {
			return false
		}
	}
	return true
}

// refusalOf names the bits held lacks. A request that needs several names the
// first missing clause, as the server's own refusal does.
func refusalOf(reqs []*protocol.TaskControlRequest, held protocol.Capability) Refusal {
	var missing protocol.Capability
	for _, r := range reqs {
		for _, c := range RequestNeed(r).Clauses {
			if c.AnyOf&held == 0 {
				missing |= c.AnyOf
				break
			}
		}
	}
	return Refusal{Needs: missing}
}
