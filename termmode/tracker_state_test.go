package termmode

import (
	"bytes"
	"strings"
	"testing"
)

// The state below is not a DEC private mode, so a replay without the sequence
// that set it — a ring that evicted it, or an attach that sends no history at
// all — used to hand the client its defaults. Each test feeds the set
// sequence, checks Modes() carries it, then resets it and checks it is gone.

func modesOf(feeds ...string) string {
	tr := New()
	for _, f := range feeds {
		tr.Feed([]byte(f))
	}
	return string(tr.Modes())
}

func TestTracksApplicationKeypad(t *testing.T) {
	if got := modesOf("\x1b="); !strings.Contains(got, "\x1b=") {
		t.Fatalf("Modes() = %q, want it to carry ESC =", got)
	}
	if got := modesOf("\x1b=", "\x1b>"); strings.Contains(got, "\x1b=") {
		t.Fatalf("after ESC > Modes() = %q, want no ESC =", got)
	}
}

func TestTracksModifyOtherKeys(t *testing.T) {
	got := modesOf("\x1b[>1u", "\x1b[>4;2m")
	if !strings.Contains(got, "\x1b[>4;2m") {
		t.Fatalf("Modes() = %q, want ESC[>4;2m", got)
	}
	if !strings.Contains(got, "\x1b[>1u") {
		t.Fatalf("Modes() = %q, the kitty push must still be carried", got)
	}
	if got := modesOf("\x1b[>4;2m", "\x1b[>4m"); strings.Contains(got, "\x1b[>4") {
		t.Fatalf("after ESC[>4m Modes() = %q, want no modifyOtherKeys", got)
	}
	if got := modesOf("\x1b[>4;2m", "\x1b[>4;0m"); strings.Contains(got, "\x1b[>4") {
		t.Fatalf("after ESC[>4;0m Modes() = %q, want no modifyOtherKeys", got)
	}
}

func TestTracksCursorStyle(t *testing.T) {
	if got := modesOf("\x1b[5 q"); !strings.Contains(got, "\x1b[5 q") {
		t.Fatalf("Modes() = %q, want ESC[5 SP q", got)
	}
	if got := modesOf("\x1b[5 q", "\x1b[0 q"); strings.Contains(got, " q") {
		t.Fatalf("after ESC[0 SP q Modes() = %q, want no cursor style", got)
	}
}

func TestTracksCharsets(t *testing.T) {
	if got := modesOf("\x1b(0"); !strings.Contains(got, "\x1b(0") {
		t.Fatalf("Modes() = %q, want ESC ( 0", got)
	}
	if got := modesOf("\x1b(0", "\x1b(B"); strings.Contains(got, "\x1b(") {
		t.Fatalf("after ESC ( B Modes() = %q, want no G0 designation", got)
	}
	got := modesOf("\x1b)0\x0e")
	if !strings.Contains(got, "\x1b)0") || !strings.HasSuffix(got, "\x0e") {
		t.Fatalf("Modes() = %q, want ESC ) 0 and a trailing SO", got)
	}
	if got := modesOf("\x1b)0\x0e", "\x0f"); strings.Contains(got, "\x0e") {
		t.Fatalf("after SI Modes() = %q, want no SO", got)
	}
}

func TestTracksPalette(t *testing.T) {
	if got := modesOf("\x1b]4;1;rgb:ff/00/00\x07"); !strings.Contains(got, "\x1b]4;1;rgb:ff/00/00\x07") {
		t.Fatalf("Modes() = %q, want the OSC 4 entry", got)
	}
	if got := modesOf("\x1b]4;2;#00ff00\x1b\\"); !strings.Contains(got, "\x1b]4;2;#00ff00\x07") {
		t.Fatalf("ST-terminated OSC 4: Modes() = %q", got)
	}
	got := modesOf("\x1b]4;1;red;3;blue\x07")
	if !strings.Contains(got, "\x1b]4;1;red\x07") || !strings.Contains(got, "\x1b]4;3;blue\x07") {
		t.Fatalf("multi-entry OSC 4: Modes() = %q", got)
	}
	if got := modesOf("\x1b]4;1;red;3;blue\x07", "\x1b]104;1\x07"); strings.Contains(got, "4;1;") || !strings.Contains(got, "4;3;blue") {
		t.Fatalf("after OSC 104;1 Modes() = %q, want only index 3 left", got)
	}
	if got := modesOf("\x1b]4;1;red\x07", "\x1b]104\x07"); strings.Contains(got, "\x1b]4") {
		t.Fatalf("after OSC 104 Modes() = %q, want no palette", got)
	}
	if got := modesOf("\x1b]11;#000000\x07"); !strings.Contains(got, "\x1b]11;#000000\x07") {
		t.Fatalf("Modes() = %q, want OSC 11", got)
	}
	if got := modesOf("\x1b]11;#000000\x07", "\x1b]111\x07"); strings.Contains(got, "\x1b]11") {
		t.Fatalf("after OSC 111 Modes() = %q, want no background", got)
	}
	// A query is not state.
	if got := modesOf("\x1b]11;?\x07"); strings.Contains(got, "\x1b]11") {
		t.Fatalf("a query became state: %q", got)
	}
	// Other OSCs, and one too long to keep, change nothing and leave the parser
	// in step with what follows.
	long := "\x1b]4;1;" + strings.Repeat("x", 300) + "\x07"
	got = modesOf("\x1b]0;a title\x07", long, "\x1b[?25l")
	if strings.Contains(got, "\x1b]") {
		t.Fatalf("Modes() = %q, want no OSC from a title or an oversized entry", got)
	}
	tr := New()
	tr.Feed([]byte("\x1b]0;a title\x07" + long + "\x1b[?25l"))
	if set, seen := tr.Mode(25); !seen || set {
		t.Fatalf("the parser lost step after the OSCs: mode 25 = %v seen=%v", set, seen)
	}
}

var allState = []string{
	"\x1b[?2004h", "\x1b[>1u", "\x1b=", "\x1b[>4;2m", "\x1b[3 q",
	"\x1b(0", "\x1b)0", "\x0e", "\x1b]4;1;rgb:ff/00/00\x07", "\x1b]4;7;#ffffff\x1b\\",
	"\x1b]10;#cccccc\x07", "\x1b]11;#000000\x07", "\x1b]12;#ff0000\x07",
}

func TestSequencesSplitAcrossFeedsStillParse(t *testing.T) {
	whole := modesOf(allState...)
	tr := New()
	for _, s := range allState {
		for i := 0; i < len(s); i++ {
			tr.Feed([]byte{s[i]})
		}
	}
	if got := string(tr.Modes()); got != whole {
		t.Fatalf("byte-at-a-time Modes() = %q, want %q", got, whole)
	}
}

// What Modes() emits is what a held restart's capture hands the next server's
// tracker, so the tracker has to read its own output back to the same state.
func TestModesRoundTripThroughAFreshTracker(t *testing.T) {
	a := New()
	for _, s := range allState {
		a.Feed([]byte(s))
	}
	b := New()
	b.Feed(a.Modes())
	if !bytes.Equal(b.Modes(), a.Modes()) {
		t.Fatalf("round trip:\n a = %q\n b = %q", a.Modes(), b.Modes())
	}
}
