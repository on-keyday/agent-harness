package verb

import "testing"

const lowbwTask = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// --no-scrollback asks an attach for the screen without the ring's history;
// the flag reaches the action on every surface the verb is typed on.
func TestNoScrollbackParses(t *testing.T) {
	for _, sf := range []Surface{CLI, TUI} {
		a, err := ParseCmdSessionAttach(sf, []string{"--no-scrollback", lowbwTask}, nil)
		if err != nil || !a.NoScrollback {
			t.Fatalf("session attach on %v: NoScrollback=%v err=%v", sf, a.NoScrollback, err)
		}
	}
	for _, sf := range []Surface{CLI, TUI, WebUI} {
		a, err := ParseCmdSessionStreamAttach(sf, []string{"--no-scrollback", lowbwTask}, nil)
		if err != nil || !a.NoScrollback {
			t.Fatalf("session stream attach on %v: NoScrollback=%v err=%v", sf, a.NoScrollback, err)
		}
	}
	if a, err := ParseCmdSessionAttach(CLI, []string{lowbwTask}, nil); err != nil || a.NoScrollback {
		t.Fatalf("default: NoScrollback=%v err=%v", a.NoScrollback, err)
	}
}

func TestSSHGatewayLowBandwidthParses(t *testing.T) {
	a, err := ParseCmdSshGateway(CLI, []string{"--low-bandwidth"}, nil)
	if err != nil || !a.LowBandwidth {
		t.Fatalf("LowBandwidth=%v err=%v", a.LowBandwidth, err)
	}
}
