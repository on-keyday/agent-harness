package protocol

import "testing"

// Each caller a connection can be gets its own role, and they must stay
// distinct: the mapping exists so the two ends of one connection agree about
// it, and two callers sharing a role would make a surface unable to say which
// peer it is looking at.
func TestConnectedCallersMapToDistinctRoles(t *testing.T) {
	seen := map[ConnRole]Caller{}
	for _, c := range []Caller{OperatorOn(ClientSurface_Cli), OperatorOn(ClientSurface_Tui), OperatorOn(ClientSurface_Webui),
		CallerOf(CallerKind_Agent), CallerOf(CallerKind_Credential)} {
		r := ConnRoleForCaller(c)
		if r == ConnRole_Unspecified {
			t.Errorf("%v maps to Unspecified: a connected, identified peer would read as unidentified", c)
			continue
		}
		if prev, dup := seen[r]; dup {
			t.Errorf("%v and %v both map to %v; a surface cannot tell them apart", prev, c, r)
		}
		seen[r] = c
	}
}

// The program does not change who a task's connection is.
func TestSurfaceDoesNotChangeATaskCallersRole(t *testing.T) {
	for _, s := range []ClientSurface{ClientSurface_Unspecified, ClientSurface_Cli, ClientSurface_Tui, ClientSurface_Webui} {
		if got := ConnRoleForCaller(Caller{Kind: CallerKind_Agent, Surface: s}); got != ConnRole_Agent {
			t.Errorf("agent on %v: role %v", s, got)
		}
		if got := ConnRoleForCaller(Caller{Kind: CallerKind_Credential, Surface: s}); got != ConnRole_Credential {
			t.Errorf("credential on %v: role %v", s, got)
		}
	}
}

func TestCallersThatAreNotConnectionsHaveNoRole(t *testing.T) {
	for _, k := range []CallerKind{CallerKind_Unspecified, CallerKind_Schedule, CallerKind_Issue} {
		if got := ConnRoleForCaller(CallerOf(k)); got != ConnRole_Unspecified {
			t.Errorf("%v: role %v", k, got)
		}
	}
}

func TestConnInfoRoleLabel(t *testing.T) {
	for _, c := range []struct {
		in   ConnInfo
		want string
	}{
		{ConnInfo{Role: ConnRole_Webui, Surface: ClientSurface_Webui}, "webui"},
		{ConnInfo{Role: ConnRole_Credential, Surface: ClientSurface_Webui}, "credential/webui"},
		{ConnInfo{Role: ConnRole_Agent, Surface: ClientSurface_Cli}, "agent/cli"},
		{ConnInfo{Role: ConnRole_Runner}, "runner"},
		{ConnInfo{}, "unspecified"},
	} {
		if got := c.in.RoleLabel(); got != c.want {
			t.Errorf("%v/%v: %q, want %q", c.in.Role, c.in.Surface, got, c.want)
		}
	}
}
