package vtgrid

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixedSize(cols, rows int) func() (int, int, bool) {
	return func() (int, int, bool) { return cols, rows, true }
}

// mirrorVisual is what a terminal shows of t: an orphaned right half of a wide
// glyph (its left half overwritten) as a blank, as a real terminal draws it.
func mirrorVisual(t *Terminal) []string {
	cols, rows := t.Size()
	out := make([]string, rows)
	for y := 0; y < rows; y++ {
		var b []rune
		covered := 0
		for x := 0; x < cols; x++ {
			c := t.CellAt(x, y)
			if c.Width == 0 {
				if x < covered {
					continue
				}
				b = append(b, ' ')
				covered = x + 1
				continue
			}
			b = append(b, []rune(t.Text(c))...)
			covered = x + int(c.Width)
		}
		out[y] = string(b)
	}
	return out
}

// mirrorCheck feeds data to a Mirror in chunks, paints after each, and
// requires that the Mirror's output, fed to a second terminal, shows what the
// Mirror's own grid holds — at every frame.
func mirrorCheck(t *testing.T, name string, data []byte, cols, rows, chunk int) {
	t.Helper()
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(cols, rows), Frame: time.Hour})
	ref := New(cols, rows)
	for i, frame := 0, 1; i < len(data); i, frame = i+chunk, frame+1 {
		m.Write(data[i:min(i+chunk, len(data))])
		m.paint()
		ref.Write(out.Bytes())
		out.Reset()
		want, got := mirrorVisual(m.t), mirrorVisual(ref)
		for y := range want {
			if want[y] != got[y] {
				t.Fatalf("%s frame %d row %d:\n want %q\n got  %q", name, frame, y, want[y], got[y])
			}
		}
	}
}

func TestMirrorReconstructsTheCorpus(t *testing.T) {
	for _, name := range []string{"agy-start", "agy-tui", "claude-tui", "codex-tui", "opencode-tui", "htop", "altscreen", "torture", "pwsh"} {
		t.Run(name, func(t *testing.T) { mirrorCheck(t, name, loadVTCorpus(t, name), 150, 40, 997) })
	}
}

func TestMirrorFullWidthOverwrite(t *testing.T) {
	var in bytes.Buffer
	in.WriteString("\x1b[?1049h\x1b[2J\x1b[H")
	for i := 0; i < 30; i++ {
		in.WriteString("SSH越しのTUIは本当につらい ❤️ 全角と半角が混ざる\r\n")
		in.WriteString("\x1b[3D\x1b[1A残像\x1b[1B\r")
	}
	mirrorCheck(t, "fullwidth", in.Bytes(), 60, 20, 37)
}

// rowPaint matches the start of a painted row: CUP to its first column, SGR
// reset, erase the line.
var rowPaint = regexp.MustCompile(`\x1b\[(\d+);1H\x1b\[0m\x1b\[2K`)

func TestMirrorPaintsOnlyChangedRows(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(20, 10), Frame: time.Hour})
	m.Write([]byte("\x1b[2J\x1b[Hline1\r\nline2"))
	m.paint()
	out.Reset()
	m.Write([]byte("\x1b[6;1HZ"))
	m.paint()
	rows := rowPaint.FindAllStringSubmatch(out.String(), -1)
	if len(rows) != 1 || rows[0][1] != "6" {
		t.Fatalf("painted rows %v, want only row 6: %q", rows, out.String())
	}
}

func TestMirrorReaddressesAfterNonASCII(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(20, 4), Frame: time.Hour})
	m.Write([]byte("\x1b[Haあb❤️c"))
	m.paint()
	s := out.String()
	if !strings.Contains(s, "あ\x1b[1;4H") {
		t.Errorf("no CUP right after あ (cols 2-3, next at 4): %q", s)
	}
	if !strings.Contains(s, "❤️\x1b[1;6H") {
		t.Errorf("no CUP right after ❤️ (col 5, next at 6): %q", s)
	}
	if strings.Contains(s, "a\x1b[1;") {
		t.Errorf("a CUP after the ASCII a: %q", s)
	}
}

func TestMirrorPassesInputModesNotScreenModes(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(20, 4), Frame: time.Hour})
	out.Reset() // the Mirror's own entry into the alternate screen
	m.Write([]byte("\x1b[?1;1049;2004h"))
	if s := out.String(); s != "\x1b[?1;2004h" {
		t.Fatalf("passed %q, want the input modes alone", s)
	}
	out.Reset()
	m.Write([]byte("\x1b[?25l"))
	if out.Len() != 0 {
		t.Fatalf("cursor visibility passed through raw: %q", out.String())
	}
	m.paint()
	if strings.Contains(out.String(), "\x1b[?25h") {
		t.Fatalf("the frame shows a cursor the app hid: %q", out.String())
	}
}

func TestMirrorPassesQueriesAndPaintsBeforeDSR6(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(20, 4), Frame: time.Hour})
	m.Write([]byte("hello\x1b[6n"))
	s := out.String()
	h, q := strings.Index(s, "hello"), strings.Index(s, "\x1b[6n")
	if h < 0 || q < 0 || h > q {
		t.Fatalf("hello at %d, the query at %d: the frame must precede the query: %q", h, q, s)
	}
	out.Reset()
	m.Write([]byte("\x1b[c\x1b[>q\x1b]11;?\x07"))
	for _, want := range []string{"\x1b[c", "\x1b[>q", "\x1b]11;?\x07"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("query %q not passed: %q", want, out.String())
		}
	}
}

func TestMirrorSequenceSplitAcrossWrites(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(20, 4), Frame: time.Hour})
	out.Reset()
	m.Write([]byte("\x1b[?20"))
	m.Write([]byte("04h"))
	if out.String() != "\x1b[?2004h" {
		t.Fatalf("passed %q", out.String())
	}
}

func TestMirrorCoalescesABurst(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(80, 24), Frame: time.Hour})
	burst := bytes.Repeat([]byte("0123456789 the quick brown fox\r\n"), 1<<20/32)
	m.Write(burst)
	if strings.Contains(out.String(), "\x1b[?2026h") {
		t.Fatal("a frame painted before its interval")
	}
	m.paint()
	if n := strings.Count(out.String(), "\x1b[?2026h"); n != 1 {
		t.Fatalf("%d frames, want 1", n)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestMirrorNothingAfterClose(t *testing.T) {
	var out lockedBuffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(20, 4), Frame: 10 * time.Millisecond})
	m.Write([]byte("x"))
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	s := out.String()
	if !strings.HasSuffix(s, "\x1b[?1049l") {
		t.Fatalf("output does not end with leaving the alternate screen: %q", s)
	}
	m.Write([]byte("y\x1b[6n"))
	time.Sleep(30 * time.Millisecond)
	if out.String() != s {
		t.Fatalf("written after Close: %q", strings.TrimPrefix(out.String(), s))
	}
}

var anyCUP = regexp.MustCompile(`\x1b\[(\d+);(\d+)H`)

func TestMirrorResizeRepaintsAll(t *testing.T) {
	var out bytes.Buffer
	cols, rows := 80, 24
	m := NewMirror(&out, MirrorOptions{TermSize: func() (int, int, bool) { return cols, rows, true }, Frame: time.Hour})
	m.Write([]byte("\x1b[24;70Hcorner"))
	m.paint()
	out.Reset()
	cols, rows = 60, 20
	m.paint()
	s := out.String()
	if n := len(rowPaint.FindAllString(s, -1)); n != 20 {
		t.Fatalf("%d rows repainted after the resize, want 20", n)
	}
	for _, c := range anyCUP.FindAllStringSubmatch(s, -1) {
		r, x := atoi(c[1]), atoi(c[2])
		if r > 20 || x > 61 {
			t.Fatalf("CUP %d;%d outside the 60x20 terminal: %q", r, x, s)
		}
	}
}

func TestMirrorWritesTitleAndProgramStatusOnChange(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(20, 4), Frame: time.Hour})
	m.Write([]byte("\x1b]2;one\x07"))
	m.paint()
	if !strings.Contains(out.String(), titleOSC("one")) {
		t.Fatalf("no title one: %q", out.String())
	}
	out.Reset()
	m.paint()
	if strings.Contains(out.String(), "\x1b]0;") {
		t.Fatalf("an unchanged title written again: %q", out.String())
	}
	m.Write([]byte("\x1b]2;two\x07"))
	m.paint()
	if !strings.Contains(out.String(), titleOSC("two")) {
		t.Fatalf("no title two: %q", out.String())
	}
	out.Reset()
	m.Write([]byte("\x1b]7501;state=working\x07"))
	if out.Len() != 0 {
		t.Fatalf("a status set passed through raw: %q", out.String())
	}
	m.paint()
	if !strings.Contains(out.String(), programStatusOSC(ProgramStatus{State: "working"})) {
		t.Fatalf("no program status: %q", out.String())
	}
	out.Reset()
	m.paint()
	if strings.Contains(out.String(), "\x1b]7501;") {
		t.Fatalf("an unchanged status written again: %q", out.String())
	}
}

func TestMirrorFollowsSessionSize(t *testing.T) {
	var out bytes.Buffer
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(80, 24), SessionSize: fixedSize(100, 30), Frame: time.Hour})
	m.Write([]byte("\x1b[30;95Hfar\x1b[1;1Hnear"))
	m.paint()
	if c, r := m.t.Size(); c != 100 || r != 30 {
		t.Fatalf("grid %dx%d, want the session's 100x30", c, r)
	}
	s := out.String()
	if !strings.Contains(s, "near") || strings.Contains(s, "far") {
		t.Fatalf("want the top-left drawn and the off-terminal corner not: %q", s)
	}
	for _, c := range anyCUP.FindAllStringSubmatch(s, -1) {
		if r, x := atoi(c[1]), atoi(c[2]); r > 24 || x > 81 {
			t.Fatalf("CUP %d;%d outside the 80x24 terminal", r, x)
		}
	}
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// The app's redraw for a new size arrives right after the resize, in the same
// Write as often as not: the grid takes the new size BEFORE that output is fed,
// or the redraw is drawn into the old size and stays wrong until the app next
// repaints those rows (review finding, 2026-12-19).
func TestMirrorResizesBeforeFeedingTheRedraw(t *testing.T) {
	var out bytes.Buffer
	cols, rows := 80, 24
	m := NewMirror(&out, MirrorOptions{TermSize: func() (int, int, bool) { return cols, rows, true }, Frame: time.Hour})
	m.Write([]byte("hello"))
	m.paint()
	cols, rows = 100, 30
	m.Write([]byte("\x1b[30;1Hstatus\x1b[1;90Hright"))
	m.paint()
	ref := New(100, 30)
	ref.Write(out.Bytes())
	v := mirrorVisual(ref)
	if !strings.HasPrefix(v[29], "status") {
		t.Fatalf("row 30 = %q, want the redraw's status line", v[29])
	}
	if !strings.HasSuffix(strings.TrimRight(v[0], " "), "right") || len([]rune(strings.TrimRight(v[0], " "))) != 94 {
		t.Fatalf("row 1 = %q, want right at column 90", strings.TrimRight(v[0], " "))
	}
}

// A view attach whose session shrinks under a terminal that does not: the rows
// below the session's screen are blanked, not left holding the old screen.
func TestMirrorSessionShrinkClearsBelow(t *testing.T) {
	var out bytes.Buffer
	srows := 24
	m := NewMirror(&out, MirrorOptions{TermSize: fixedSize(80, 24),
		SessionSize: func() (int, int, bool) { return 80, srows, true }, Frame: time.Hour})
	m.Write([]byte("\x1b[24;1Hbottom-old"))
	m.paint()
	srows = 20
	m.Write([]byte("\x1b[20;1Hbottom-new"))
	m.paint()
	ref := New(80, 24)
	ref.Write(out.Bytes())
	v := mirrorVisual(ref)
	if strings.TrimSpace(v[23]) != "" {
		t.Fatalf("row 24 = %q after the session shrank to 20 rows, want blank", v[23])
	}
	if !strings.HasPrefix(v[19], "bottom-new") {
		t.Fatalf("row 20 = %q, want bottom-new", v[19])
	}
}
