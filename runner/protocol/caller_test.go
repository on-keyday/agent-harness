package protocol

import "testing"

func TestCallerLabel(t *testing.T) {
	for _, c := range []struct {
		in   Caller
		want string
	}{
		{Caller{}, "-"},
		{OperatorOn(ClientSurface_Webui), "webui"},
		{OperatorOn(ClientSurface_Unspecified), "operator"},
		{Caller{Kind: CallerKind_Agent, Surface: ClientSurface_Tui}, "agent/tui"},
		{Caller{Kind: CallerKind_Credential, Surface: ClientSurface_Webui}, "credential/webui"},
		{CallerOf(CallerKind_Credential), "credential"},
		{CallerOf(CallerKind_Schedule), "schedule"},
	} {
		if got := c.in.Label(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.in, got, c.want)
		}
	}
}
