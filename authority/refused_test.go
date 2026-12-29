package authority

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestRefusedNamesWhatIsMissing(t *testing.T) {
	r := Refused(protocol.Capability_FileRead | protocol.Capability_IssueDecide)
	for act, want := range map[string]Refusal{
		"operator":      {Operator: true},
		"OidcSet":       {Operator: true},
		"RunnerServes":  {Operator: true}, // though runner_enroll is its central bit
		"RunnerEnroll":  {Needs: protocol.Capability_RunnerEnroll},
		"Cancel":        {Needs: protocol.Capability_Cancel},
		"file push":     {Needs: protocol.Capability_FileWrite},
		"decide start":  {Needs: protocol.Capability_Spawn},
		"decide resume": {Needs: protocol.Capability_Resume},
		"spawn":         {Needs: protocol.Capability_Spawn},
	} {
		if got, ok := r[act]; !ok || got != want {
			t.Errorf("%s: %+v (refused %v), want %+v", act, got, ok, want)
		}
	}
	// Held, needing no bit, decided by identity, or open to one branch.
	for _, act := range []string{"file pull", "OpenFileTransfer", "ListFiles", "IssueDecide", "IssueList", "List", "SetCaps", "TaskRename", "UserLogins"} {
		if got, ok := r[act]; ok {
			t.Errorf("%s: refused %+v, but some request of it passes", act, got)
		}
	}
}

// Everything a request needs, held: only what no bit opens is left.
func TestRefusedWithEveryBitIsTheOperatorsOwn(t *testing.T) {
	for act, r := range Refused(protocol.Capability_All) {
		if !r.Operator {
			t.Errorf("%s refused for %v with every bit held", act, r.Needs)
		}
	}
	for k := range operatorOnly {
		if !IsAct(k.String()) {
			t.Errorf("%v is operator only but not an act", k)
		}
	}
	for name, r := range acts {
		if n := RequestNeed(r); n.Class != NeedBits || len(n.Clauses) == 0 {
			t.Errorf("act %q needs nothing: name it by its kind", name)
		}
	}
	if IsAct("no such act") || IsAct("RetiredSubmit") {
		t.Error("IsAct accepts what Refused never answers")
	}
}
