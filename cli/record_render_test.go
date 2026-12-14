package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/exec/frame"
)

func rEntry(ts int64, typ frame.FrameType, payload string) protocol.RecordEntry {
	e := protocol.RecordEntry{TsNs: uint64(ts), FrameType: uint8(typ)}
	e.SetPayload([]byte(payload))
	return e
}

func sizeEntry(ts int64, cols, rows uint16) protocol.RecordEntry {
	ctrl := frame.Control{Type: frame.ControlType_TerminalWindowSize}
	ctrl.SetTerminalWindowSize(frame.TerminalWindowSize{Rows: rows, Columns: cols})
	e := protocol.RecordEntry{TsNs: uint64(ts), FrameType: uint8(frame.FrameType_Control)}
	e.SetPayload(ctrl.MustAppend(nil))
	return e
}

func TestRenderRawConcatenatesPayloads(t *testing.T) {
	es := []protocol.RecordEntry{
		sizeEntry(1, 80, 24),
		rEntry(2, frame.FrameType_Synth, "[head]"),
		rEntry(3, frame.FrameType_Stdout, "out"),
		rEntry(4, frame.FrameType_Stderr, "err"),
	}
	if got := string(RenderRaw(es, true)); got != "[head]outerr" {
		t.Fatalf("with synth: %q", got)
	}
	if got := string(RenderRaw(es, false)); got != "outerr" {
		t.Fatalf("without synth: %q", got)
	}
}

func castLines(t *testing.T, b []byte) []string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	for i, l := range lines {
		var v any
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("line %d is not JSON: %q: %v", i, l, err)
		}
	}
	return lines
}

func TestAsciicastHeaderAndEvents(t *testing.T) {
	es := []protocol.RecordEntry{
		rEntry(1_000_000_000, frame.FrameType_Stdout, "a"),
		sizeEntry(1_500_000_000, 120, 40),
		rEntry(3_000_000_000, frame.FrameType_Stdout, "b"),
	}
	b, err := RenderAsciicast(es)
	if err != nil {
		t.Fatal(err)
	}
	lines := castLines(t, b)
	var hdr map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &hdr)
	if hdr["version"] != float64(2) || hdr["width"] != float64(120) || hdr["height"] != float64(40) || hdr["timestamp"] != float64(1) {
		t.Fatalf("header %v, want version 2, the first size 120x40, start 1", hdr)
	}
	want := []string{`[0,"o","a"]`, `[0.5,"r","120x40"]`, `[2,"o","b"]`}
	if strings.Join(lines[1:], "|") != strings.Join(want, "|") {
		t.Fatalf("events %v, want %v", lines[1:], want)
	}
}

func TestAsciicastDefaultsTo80x24WithNoSize(t *testing.T) {
	b, _ := RenderAsciicast([]protocol.RecordEntry{rEntry(1, frame.FrameType_Stdout, "x")})
	var hdr map[string]any
	_ = json.Unmarshal([]byte(castLines(t, b)[0]), &hdr)
	if hdr["width"] != float64(80) || hdr["height"] != float64(24) {
		t.Fatalf("header %v, want 80x24", hdr)
	}
}

// Review Focus 4: a character split across two frames stays one character.
func TestAsciicastCarriesSplitUTF8(t *testing.T) {
	a := "あ" // e3 81 82
	b, _ := RenderAsciicast([]protocol.RecordEntry{
		rEntry(1, frame.FrameType_Stdout, a[:1]),
		rEntry(2, frame.FrameType_Stdout, a[1:]),
	})
	lines := castLines(t, b)
	if strings.Contains(string(b), `�`) || strings.Contains(string(b), "�") {
		t.Fatalf("a split character became U+FFFD: %s", b)
	}
	var ev []any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &ev)
	if ev[2] != "あ" {
		t.Fatalf("last event %v, want the whole character", ev)
	}
}

func TestAsciicastReplacesInvalidByte(t *testing.T) {
	b, _ := RenderAsciicast([]protocol.RecordEntry{rEntry(1, frame.FrameType_Stdout, "a\xffb")})
	lines := castLines(t, b)
	var ev []any
	_ = json.Unmarshal([]byte(lines[1]), &ev)
	if ev[2] != "a�b" {
		t.Fatalf("event %v, want the invalid byte replaced", ev)
	}
}

func TestAsciicastTimeNeverGoesBack(t *testing.T) {
	b, _ := RenderAsciicast([]protocol.RecordEntry{
		rEntry(5_000_000_000, frame.FrameType_Stdout, "a"),
		rEntry(4_000_000_000, frame.FrameType_Stdout, "b"), // a server clock step back
	})
	lines := castLines(t, b)
	var e1, e2 []any
	_ = json.Unmarshal([]byte(lines[1]), &e1)
	_ = json.Unmarshal([]byte(lines[2]), &e2)
	if e2[0].(float64) < e1[0].(float64) {
		t.Fatalf("time went back: %v then %v", e1, e2)
	}
}

func TestParseRecordRef(t *testing.T) {
	id := strings.Repeat("ab", 16)
	if task, run, err := ParseRecordRef(id + "#3"); err != nil || task != id || run != 3 {
		t.Fatalf("#3: %q %d %v", task, run, err)
	}
	if task, run, err := ParseRecordRef(id); err != nil || task != id || run != 0 {
		t.Fatalf("bare: %q %d %v", task, run, err)
	}
	for _, bad := range []string{id + "#0", id + "#x", "zz#1", ""} {
		if _, _, err := ParseRecordRef(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestSessionNewRecordFlagsSetExt(t *testing.T) {
	on := buildOpenInteractiveRequest("/r", SessionOpts{RecordSet: true, Record: true})
	if ext := on.Ext(); !on.ExtPresent() || ext == nil || !ext.RecordSet() || !ext.Record() {
		t.Fatalf("--record: ext %+v present %v", ext, on.ExtPresent())
	}
	off := buildOpenInteractiveRequest("/r", SessionOpts{RecordSet: true, Record: false})
	if ext := off.Ext(); ext == nil || !ext.RecordSet() || ext.Record() {
		t.Fatalf("--no-record: ext %+v", ext)
	}
	if none := buildOpenInteractiveRequest("/r", SessionOpts{}); none.ExtPresent() {
		t.Fatal("an open that says nothing put the ext byte on the wire")
	}
}

// The retention a form or a prompt types (TUI d popup, WebUI task sheet):
// "forever" or a positive duration, as `record keep --forever` / `--for D`.
func TestParseRecordRetention(t *testing.T) {
	for _, s := range []string{"forever", " Forever "} {
		if forever, ttl, err := ParseRecordRetention(s); err != nil || !forever || ttl != 0 {
			t.Fatalf("%q: forever=%v ttl=%v err=%v", s, forever, ttl, err)
		}
	}
	if forever, ttl, err := ParseRecordRetention("168h"); err != nil || forever || ttl != 168*time.Hour {
		t.Fatalf("168h: forever=%v ttl=%v err=%v", forever, ttl, err)
	}
	for _, bad := range []string{"", "0s", "-1h", "7d", "never"} {
		if _, _, err := ParseRecordRetention(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// A record whose run has not ended yet has no expiry to print, but its period
// is known: the row says how long, not just that one exists.
func TestRecordRunRowNamesThePendingPeriod(t *testing.T) {
	var r protocol.RecordInfo
	r.Run = 2
	r.TtlMs = uint64((168 * time.Hour).Milliseconds())
	if row := RecordRunRow(r); !strings.Contains(row, "expires=at run end + 168h0m0s") {
		t.Fatalf("row %q does not name the period", row)
	}
	r.ExpiresNs = uint64(time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local).UnixNano())
	if row := RecordRunRow(r); !strings.Contains(row, "expires=2026-12-01 00:00:00") {
		t.Fatalf("row %q, want the resolved expiry once the run ended", row)
	}
}

// --oneshot sets Kind=TaskKind_Oneshot on the open request, independent of
// the ext byte.
func TestOneshotRidesTheOpenRequest(t *testing.T) {
	only := buildOpenInteractiveRequest("/r", SessionOpts{Oneshot: true})
	if only.Kind != protocol.TaskKind_Oneshot || only.ExtPresent() {
		t.Fatalf("--oneshot: kind=%v extPresent=%v", only.Kind, only.ExtPresent())
	}
	both := buildOpenInteractiveRequest("/r", SessionOpts{Oneshot: true, RecordSet: true, Record: true})
	if ext := both.Ext(); both.Kind != protocol.TaskKind_Oneshot || ext == nil || !ext.RecordSet() || !ext.Record() {
		t.Fatalf("--oneshot --record: kind=%v ext %+v", both.Kind, ext)
	}
	var o SessionOpts
	RunModeFlags{Oneshot: true, Prompt: "p"}.Apply(&o)
	if !o.Oneshot {
		t.Fatal("RunModeFlags.Apply dropped Oneshot")
	}
}

// A-D33: --pty / --no-pty share the ext byte; neither leaves it to the server,
// which resolves the mode's default. The run-mode flags carry the choice to
// every surface.
func TestPtyChoiceRidesTheOpenRequest(t *testing.T) {
	none := buildOpenInteractiveRequest("/r", SessionOpts{})
	if none.ExtPresent() {
		t.Fatal("an open that says nothing put the ext byte on the wire")
	}
	noPTY := buildOpenInteractiveRequest("/r", SessionOpts{PtySet: true})
	if ext := noPTY.Ext(); !noPTY.ExtPresent() || ext == nil || !ext.PtySet() || ext.Pty() || noPTY.Kind != protocol.TaskKind_Interactive {
		t.Fatalf("--no-pty: kind=%v ext %+v present %v", noPTY.Kind, ext, noPTY.ExtPresent())
	}
	pty := buildOpenInteractiveRequest("/r", SessionOpts{PtySet: true, Pty: true, Oneshot: true})
	if ext := pty.Ext(); ext == nil || !ext.PtySet() || !ext.Pty() || pty.Kind != protocol.TaskKind_Oneshot {
		t.Fatalf("--oneshot --pty: kind=%v ext %+v", pty.Kind, ext)
	}
	var o SessionOpts
	RunModeFlags{PtySet: true, Pty: true}.Apply(&o)
	if !o.PtySet || !o.Pty {
		t.Fatal("RunModeFlags.Apply dropped the PTY choice")
	}
}

// --format text plays the record through a screen: escapes are spent, a
// carriage-return redraw leaves only its last state, rows that scrolled away
// come before the screen, and the blank rows under the last line are dropped.
func TestRenderTextIsWhatTheTerminalHeld(t *testing.T) {
	es := []protocol.RecordEntry{
		sizeEntry(1, 20, 3),
		rEntry(2, frame.FrameType_Synth, "\x1b[?25l"),
		rEntry(3, frame.FrameType_Stdout, "$ make\r\n\x1b[31mFAIL\x1b[0m pkg\r\n"),
		rEntry(4, frame.FrameType_Stderr, "50%\r100%\r\nexit 1\r\n$ "),
	}
	got := string(RenderText(es, true, 0))
	want := "$ make\nFAIL pkg\n100%\nexit 1\n$\n"
	if got != want {
		t.Fatalf("text:\n%q\nwant\n%q", got, want)
	}
	if strings.Contains(got, "\x1b") {
		t.Fatal("an escape sequence survived")
	}
	if got := string(RenderText(es, true, 2)); got != "exit 1\n$\n" {
		t.Fatalf("--tail 2: %q", got)
	}
	if got := string(RenderText(es, true, 50)); got != want {
		t.Fatalf("--tail past the start: %q", got)
	}
	if got := RenderText(nil, true, 0); len(got) != 0 {
		t.Fatalf("an empty record renders %q", got)
	}
}

// Synth bytes are drawn unless withSynth is false, as on the raw form.
func TestRenderTextWithoutSynth(t *testing.T) {
	es := []protocol.RecordEntry{
		rEntry(1, frame.FrameType_Synth, "seed\r\n"),
		rEntry(2, frame.FrameType_Stdout, "out"),
	}
	if got := string(RenderText(es, true, 0)); got != "seed\nout\n" {
		t.Fatalf("with synth: %q", got)
	}
	if got := string(RenderText(es, false, 0)); got != "out\n" {
		t.Fatalf("without synth: %q", got)
	}
}

func TestCheckRecordGetTail(t *testing.T) {
	for _, c := range []struct {
		format string
		tail   int
		ok     bool
	}{
		{"text", 0, true}, {"text", 40, true}, {"raw", 0, true}, {"asciicast", 0, true},
		{"raw", 5, false}, {"asciicast", 5, false}, {"", 5, false}, {"text", -1, false},
	} {
		if err := CheckRecordGetTail(c.format, c.tail); (err == nil) != c.ok {
			t.Errorf("%s --tail %d: err %v, want ok=%v", c.format, c.tail, err, c.ok)
		}
	}
}
