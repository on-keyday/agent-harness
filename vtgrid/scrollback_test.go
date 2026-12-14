package vtgrid

import (
	"reflect"
	"strings"
	"testing"
)

func trimmed(ls []string) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = strings.TrimRight(l, " ")
	}
	return out
}

func TestScrollbackOffByDefault(t *testing.T) {
	term := New(10, 2)
	_, _ = term.Write([]byte("a\r\nb\r\nc\r\n"))
	if sb := term.Scrollback(); sb != nil {
		t.Fatalf("scrollback kept without KeepScrollback: %q", sb)
	}
}

// Rows a line feed pushes off the top are kept, oldest first; the screen
// keeps the rest.
func TestScrollbackKeepsRowsScrolledOffTheTop(t *testing.T) {
	term := New(10, 2)
	term.KeepScrollback()
	_, _ = term.Write([]byte("one\r\ntwo\r\nthree\r\nfour"))
	if got, want := trimmed(term.Scrollback()), []string{"one", "two"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("scrollback %q, want %q", got, want)
	}
	if got, want := trimmed(term.Lines()), []string{"three", "four"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("screen %q, want %q", got, want)
	}
}

// A scroll inside a region that does not start at the top, a scroll on the
// alternate screen, and a delete-line are not history.
func TestScrollbackSkipsRegionAltAndDeleteLine(t *testing.T) {
	term := New(10, 4)
	term.KeepScrollback()
	_, _ = term.Write([]byte("head\x1b[2;4r\x1b[4;1Hx\r\ny\r\nz"))               // region rows 2..4
	_, _ = term.Write([]byte("\x1b[r\x1b[?1049h\x1b[4;1Ha\r\nb\r\n\x1b[?1049l")) // alt screen
	_, _ = term.Write([]byte("\x1b[1;1H\x1b[M"))                                 // delete line at the top
	if sb := term.Scrollback(); len(sb) != 0 {
		t.Fatalf("scrollback %q, want none", trimmed(sb))
	}
}

// CSI 3 J empties the scrollback, as it does a terminal's.
func TestScrollbackClearedByED3(t *testing.T) {
	term := New(10, 2)
	term.KeepScrollback()
	_, _ = term.Write([]byte("one\r\ntwo\r\nthree\x1b[2J\x1b[3J\x1b[Hfour"))
	if sb := term.Scrollback(); len(sb) != 0 {
		t.Fatalf("scrollback %q after ED 3, want none", trimmed(sb))
	}
	if got := strings.TrimRight(term.Lines()[0], " "); got != "four" {
		t.Fatalf("row 0 %q", got)
	}
}

// A wide glyph's continuation cell does not double it in a kept row.
func TestScrollbackRendersWideGlyphsOnce(t *testing.T) {
	term := New(10, 1)
	term.KeepScrollback()
	_, _ = term.Write([]byte("日本\r\n"))
	if got := trimmed(term.Scrollback()); !reflect.DeepEqual(got, []string{"日本"}) {
		t.Fatalf("scrollback %q", got)
	}
}
