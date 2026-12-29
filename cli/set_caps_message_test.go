package cli

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A caps set result line names the target and each half written
// (surface-parity item 29), the bound included: a bound-only re-grant used to
// print an empty summary. The count and the closed connections join only when
// they are not the trivial answer.
func TestSetCapsMessageNamesTheChange(t *testing.T) {
	id := "abcdef0123456789abcdef0123456789"
	caps := protocol.Capability_Spawn | protocol.Capability_FileRead
	dc := protocol.Capability_FileRead
	ds := protocol.TaskScope{Base: protocol.ScopeBase_None}
	cases := []struct {
		name string
		opts SetCapsOpts
		res  SetCapsResult
		want string
	}{
		{"caps only", SetCapsOpts{TaskID: id, GrantOpts: GrantOpts{Caps: &caps}}, SetCapsResult{Affected: []string{id}},
			"caps set abcdef01: caps=spawn,file_read"},
		{"bound only", SetCapsOpts{TaskID: id, GrantOpts: GrantOpts{DelegateCaps: &dc, DelegateScope: &ds}}, SetCapsResult{},
			"caps set abcdef01: delegate=file_read  delegate-scope=none"},
		{"cascade and closed conns", SetCapsOpts{TaskID: id, GrantOpts: GrantOpts{Caps: &dc}, Cascade: true},
			SetCapsResult{Affected: []string{id, "x", "y"}, ConnsClosed: 2},
			"caps set abcdef01: caps=file_read  (+2 descendant(s) clamped), 2 connection(s) closed"},
	}
	for _, c := range cases {
		if got := SetCapsMessage(c.opts, c.res); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
