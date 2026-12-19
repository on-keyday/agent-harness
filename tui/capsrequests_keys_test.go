package tui

import (
	"encoding/hex"
	"testing"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Each decide / forget key of the caps-request modal: a lower-case key acts on
// the selected bit, its upper-case form on the whole task, as the verbs do
// without --caps / --need.
func TestCapsRequestKeyAction(t *testing.T) {
	var r protocol.CapsRequestRow
	r.TaskId.Id[0] = 0xab
	r.Bit = protocol.Capability_Notify
	task := hex.EncodeToString(r.TaskId.Id[:])

	cases := []struct {
		key    string
		sub    string // "" = forget
		oneBit bool
	}{
		{"a", verb.SubApprove, true},
		{"A", verb.SubApprove, false},
		{"x", verb.SubReject, true},
		{"X", verb.SubReject, false},
		{"f", "", true},
		{"F", "", false},
	}
	for _, tc := range cases {
		decide, forget := capsRequestKeyAction(tc.key, r)
		if (decide == nil) == (forget == nil) {
			t.Fatalf("%s: want exactly one action, got decide=%v forget=%v", tc.key, decide, forget)
		}
		if tc.sub == "" {
			if forget == nil || forget.Forget != task {
				t.Fatalf("%s: want a forget of %s, got %+v", tc.key, task, forget)
			}
			if got := forget.Need != nil; got != tc.oneBit {
				t.Errorf("%s: --need set = %v, want %v", tc.key, got, tc.oneBit)
			} else if tc.oneBit && *forget.Need != r.Bit {
				t.Errorf("%s: --need %v, want %v", tc.key, *forget.Need, r.Bit)
			}
			continue
		}
		if decide == nil || decide.Sub != tc.sub || decide.TaskID != task {
			t.Fatalf("%s: want %s of %s, got %+v", tc.key, tc.sub, task, decide)
		}
		if got := decide.Caps != nil; got != tc.oneBit {
			t.Errorf("%s: --caps set = %v, want %v", tc.key, got, tc.oneBit)
		} else if tc.oneBit && *decide.Caps != r.Bit {
			t.Errorf("%s: --caps %v, want %v", tc.key, *decide.Caps, r.Bit)
		}
	}
}
