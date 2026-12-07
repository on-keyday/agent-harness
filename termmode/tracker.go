// Package termmode follows the terminal state a program sets in its output and
// a terminal would otherwise forget on a replay that lacks the setting
// sequence: the DEC private modes, the kitty keyboard flag stack, the keypad
// mode, modifyOtherKeys, the cursor style, charset designations and the
// palette. It is shared by the two places that have to know them without being a
// terminal: the server, which replays a session to a client that starts from
// defaults, and the runner, which types into an agent and has to know how the
// agent wants input delivered.
package termmode

import (
	"sort"
	"strconv"
	"strings"
	"sync"
)

// BracketedPaste is DECSET 2004. While it is set the program has asked for
// pasted input to arrive wrapped in ESC[200~ … ESC[201~.
const BracketedPaste = 2004

// Tracker watches a terminal output byte stream for DEC private mode
// set/reset sequences (CSI ? Pm [;Pm...] h|l) and remembers the last value of
// each mode. On reattach the server replays a byte-ring snapshot to a new
// client whose emulator starts in its default state; any mode whose
// controlling sequence has already scrolled out of the ring window would
// otherwise be lost. The classic case: an app hides the cursor once at startup
// with ESC[?25l, that frame is later evicted, the reattaching emulator defaults
// to cursor-visible, and the app never re-emits the hide — leaving a stray
// blinking cursor over a UI that assumes none. Preamble() reconstructs the
// missing modes so the replay starts from the right terminal state.
//
// Only content-independent 1-bit modes are reconstructable this way. Modes that
// imply screen *content* (alternate screen 47/1047/1048/1049) or are transient
// framing (synchronized output 2026) are tracked-but-never-replayed: emitting
// them without the content they wrap would make the display worse, not better.
// Reconstructing alt-screen content needs a full terminal-state model, which
// this is deliberately not.
type Tracker struct {
	mu    sync.Mutex
	modes map[int]bool // private mode number -> last seen value (true = set/h)

	// kitty is the kitty keyboard protocol's flag stack (ESC[>f u pushes,
	// ESC[<n u pops, ESC[=f;m u changes the top), and kittyBase the flags an
	// ESC[=…u set while the stack was empty. Unlike the DEC modes this is not
	// a set of bits a reset can express: a detaching client empties the stack
	// on its own terminal (objtrsf InputModeReset), and the app pushed once at
	// startup, so a reattach that did not push again would leave the app
	// without the key reporting it asked for. One stack for both screens: the
	// protocol keeps one per screen, and an app that pushes on the alternate
	// screen pops there before leaving it.
	kitty     []int
	kittyBase int

	// The rest of the state a replay has to restore, none of it a DEC private
	// mode (see Modes for how each is re-emitted). Zero values are the
	// terminal's defaults and are never emitted.
	keypadApp   bool           // ESC = (DECKPAM) / ESC > (DECKPNM)
	otherKeys   int            // modifyOtherKeys level, CSI > 4 ; n m
	cursorStyle int            // DECSCUSR, CSI n SP q
	g0, g1      string         // charset designations after ESC ( / ESC ); "" = B (ASCII)
	shiftOut    bool           // SO (G1 invoked) / SI
	palette     map[int]string // OSC 4 entries by index
	dynColor    [3]string      // OSC 10 / 11 / 12: foreground, background, cursor

	// Incremental parser state. It persists across Feed calls so a sequence
	// split across two frames is still recognised at the boundary.
	st     parseState
	params []byte
	intro  byte   // '>', '<' or '=' for a kitty keyboard sequence in stCSIKitty
	inter  []byte // intermediate bytes of a plain CSI, or of a charset designation
	slot   byte   // '(' or ')' in stEscCharset
	osc    []byte // an OSC's payload while it is collected
	oscBig bool   // the OSC outgrew maxOSC and is being skipped
}

type parseState int

const (
	stNormal parseState = iota
	stEsc
	stCSI
	stCSIIgnore
	stCSIPrivate
	stCSIKitty // after ESC [ > / < / =: collecting params for a possible kitty 'u'
	stCSIPlain // a non-private CSI with parameters or intermediates (DECSCUSR is one)
	stEscCharset
	stOSC
	stOSCEsc // ESC inside an OSC: ST if '\' follows
)

// maxOSC caps a recorded OSC. A palette entry is a few dozen bytes; anything
// longer is skipped to its terminator rather than kept.
const maxOSC = 256

// maxModeParams caps the accumulated parameter bytes; malformed/oversized input
// resyncs to NORMAL rather than growing without bound.
const maxModeParams = 64

// New returns a Tracker that has seen nothing.
func New() *Tracker {
	return &Tracker{modes: make(map[int]bool)}
}

// decCursorVisible is DECTCEM. It is replayed like any other tracked mode, but
// its POSITION in the preamble is load-bearing on Windows, so it is emitted by
// hand ahead of the alternate-screen entry rather than in the sorted loop.
const decCursorVisible = 25

// excludedFromPreamble reports modes we track but never replay (see type doc).
func excludedFromPreamble(mode int) bool {
	switch mode {
	case 47, 1047, 1048, 1049, // alternate screen / cursor save+restore: imply content
		2026: // synchronized output: transient begin/end framing
		return true
	}
	return false
}

// Feed advances the parser over one chunk of terminal output (the payload of a
// Stdout/Stderr frame, headers already stripped).
func (t *Tracker) Feed(payload []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range payload {
		t.feedByte(b)
	}
}

// feedByte advances the parser by one byte. Caller holds t.mu.
func (t *Tracker) feedByte(b byte) {
	switch t.st {
	case stNormal:
		switch b {
		case 0x1b:
			t.st = stEsc
		case 0x0e: // SO
			t.shiftOut = true
		case 0x0f: // SI
			t.shiftOut = false
		}
	case stEsc:
		switch b {
		case '[':
			t.st = stCSI
		case ']':
			t.st = stOSC
			t.osc = t.osc[:0]
			t.oscBig = false
		case '(', ')', '-', '*', '+', '.', '/':
			// ( designates G0, ) and - (a 96-character set) G1. G2/G3
			// (* + . /) are parsed only to stay in step: nothing here
			// invokes them.
			t.st = stEscCharset
			t.slot = b
			t.inter = t.inter[:0]
		case 'c':
			// RIS, which `reset` sends: the terminal is back to defaults.
			t.resetAll()
			t.st = stNormal
		case '=':
			t.keypadApp = true
			t.st = stNormal
		case '>':
			t.keypadApp = false
			t.st = stNormal
		case 0x1b:
			// ESC ESC: keep waiting for the intro byte.
		default:
			t.st = stNormal
		}
	case stEscCharset:
		switch {
		case b == 0x1b:
			t.st = stEsc
		case b >= 0x20 && b <= 0x2f && len(t.inter) < 2:
			t.inter = append(t.inter, b)
		case b >= 0x30 && b <= 0x7e:
			d := string(t.inter) + string(b)
			if d == "B" {
				d = ""
			}
			switch t.slot {
			case '(':
				t.g0 = d
			case ')', '-':
				t.g1 = d
			}
			t.st = stNormal
		default:
			t.st = stNormal
		}
	case stOSC:
		switch b {
		case 0x07:
			t.applyOSC()
			t.st = stNormal
		case 0x18, 0x1a: // CAN / SUB abort the OSC, as in a VT parser
			t.st = stNormal
		case 0x1b:
			t.st = stOSCEsc
		default:
			if len(t.osc) >= maxOSC {
				t.oscBig = true
			} else if !t.oscBig {
				t.osc = append(t.osc, b)
			}
		}
	case stOSCEsc:
		if b == '\\' {
			t.applyOSC()
			t.st = stNormal
			return
		}
		// An ESC that does not start ST aborts the OSC and begins a new
		// sequence of its own.
		t.st = stEsc
		t.feedByte(b)
	case stCSI:
		switch {
		case b == '?':
			t.st = stCSIPrivate
			t.params = t.params[:0]
		case b == '>' || b == '<' || b == '=':
			t.st = stCSIKitty
			t.intro = b
			t.params = t.params[:0]
		case (b >= '0' && b <= '9') || b == ';':
			t.st = stCSIPlain
			t.params = append(t.params[:0], b)
			t.inter = t.inter[:0]
		case b >= 0x20 && b <= 0x2f:
			t.st = stCSIPlain
			t.params = t.params[:0]
			t.inter = append(t.inter[:0], b)
		case b >= 0x40 && b <= 0x7e:
			t.st = stNormal // a parameterless non-private CSI ended
		default:
			t.st = stCSIIgnore // non-private CSI: skip to its final byte
		}
	case stCSIPlain:
		switch {
		case ((b >= '0' && b <= '9') || b == ';') && len(t.inter) == 0:
			if len(t.params) >= maxModeParams {
				t.st = stCSIIgnore
			} else {
				t.params = append(t.params, b)
			}
		case b >= 0x20 && b <= 0x2f && len(t.inter) < 2:
			t.inter = append(t.inter, b)
		case b >= 0x40 && b <= 0x7e:
			switch {
			case b == 'q' && string(t.inter) == " ":
				t.cursorStyle = firstParam(t.params, 0)
			case b == 'p' && string(t.inter) == "!":
				t.softReset()
			}
			t.st = stNormal
			t.params = t.params[:0]
		default:
			t.st = stCSIIgnore
		}
	case stCSIIgnore:
		if b >= 0x40 && b <= 0x7e {
			t.st = stNormal
		}
	case stCSIKitty:
		switch {
		case (b >= '0' && b <= '9') || b == ';':
			if len(t.params) >= maxModeParams {
				t.st = stNormal
				t.params = t.params[:0]
			} else {
				t.params = append(t.params, b)
			}
		case b == 'u':
			t.applyKitty()
			t.st = stNormal
			t.params = t.params[:0]
		case b == 'm' && t.intro == '>' && len(t.params) == 0:
			// CSI > m: every XTMODKEYS resource back to its default.
			t.otherKeys = 0
			t.st = stNormal
		case b == 'n' && t.intro == '>':
			// CSI > Pp n disables resource Pp.
			if firstParam(t.params, -1) == 4 {
				t.otherKeys = 0
			}
			t.st = stNormal
			t.params = t.params[:0]
		case b == 'm' && t.intro == '>':
			// XTMODKEYS: CSI > Pp ; Pv m. Resource 4 is modifyOtherKeys;
			// an absent value resets it.
			if nums := paramList(t.params); len(nums) > 0 && nums[0] == 4 {
				v := 0
				if len(nums) > 1 && nums[1] > 0 {
					v = nums[1]
				}
				t.otherKeys = v
			}
			t.st = stNormal
			t.params = t.params[:0]
		case b >= 0x40 && b <= 0x7e: // another final (ESC[>c …)
			t.st = stNormal
			t.params = t.params[:0]
		default:
			t.st = stCSIIgnore
			t.params = t.params[:0]
		}
	case stCSIPrivate:
		switch {
		case (b >= '0' && b <= '9') || b == ';':
			if len(t.params) >= maxModeParams {
				t.st = stNormal
				t.params = t.params[:0]
			} else {
				t.params = append(t.params, b)
			}
		case b == 'h' || b == 'l':
			t.applyParams(b == 'h')
			t.st = stNormal
			t.params = t.params[:0]
		default: // any other final byte (e.g. ESC[?...$p query): ignore
			t.st = stNormal
			t.params = t.params[:0]
		}
	}
}

// paramList splits ';'-separated decimal parameters; an empty one is -1.
func paramList(p []byte) []int {
	var nums []int
	start := 0
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == ';' {
			n := -1
			if i > start {
				if v, err := strconv.Atoi(string(p[start:i])); err == nil {
					n = v
				}
			}
			nums = append(nums, n)
			start = i + 1
		}
	}
	return nums
}

// firstParam is the first parameter, or def when absent.
func firstParam(p []byte, def int) int {
	if nums := paramList(p); len(nums) > 0 && nums[0] >= 0 {
		return nums[0]
	}
	return def
}

// applyOSC records the palette state an OSC sets or resets; every other OSC,
// and one too long to keep, is ignored. Caller holds t.mu.
func (t *Tracker) applyOSC() {
	if t.oscBig {
		return
	}
	parts := strings.Split(string(t.osc), ";")
	ps, err := strconv.Atoi(parts[0])
	if err != nil {
		return
	}
	args := parts[1:]
	switch {
	case ps == 4:
		for i := 0; i+1 < len(args); i += 2 {
			idx, err := strconv.Atoi(args[i])
			if err != nil || idx < 0 || idx > maxPaletteIndex || !plainColorSpec(args[i+1]) {
				continue
			}
			if t.palette == nil {
				t.palette = make(map[int]string)
			}
			t.palette[idx] = args[i+1]
		}
	case ps == 104:
		if len(args) == 0 || (len(args) == 1 && args[0] == "") {
			t.palette = nil
			return
		}
		for _, a := range args {
			if idx, err := strconv.Atoi(a); err == nil {
				delete(t.palette, idx)
			}
		}
	case ps >= 10 && ps <= 12:
		// Each further parameter sets the next dynamic colour (xterm).
		for i, a := range args {
			if ps+i > 12 {
				break
			}
			if plainColorSpec(a) {
				t.dynColor[ps+i-10] = a
			}
		}
	case ps >= 110 && ps <= 112:
		t.dynColor[ps-110] = ""
	}
}

// maxPaletteIndex is the highest OSC 4 index kept: xterm's 256 colours plus
// its special colours (256–259). Anything higher is no colour a terminal has,
// and keeping it would let an app grow every attach without bound.
const maxPaletteIndex = 259

// plainColorSpec reports whether s is something to re-emit as a colour: a
// non-empty run of printable ASCII, short. A spec is replayed on every attach,
// so it must carry nothing a terminal acts on — CAN/SUB abort the OSC in a VT
// parser and C1 bytes (as UTF-8) end it or start a new sequence, which would
// let an app smuggle a live sequence into every later attach. "?" is a query,
// not a colour. The same reasoning as vtgrid's title sanitising.
func plainColorSpec(s string) bool {
	if s == "" || s == "?" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// resetAll is RIS: everything back to the terminal's defaults. Caller holds
// t.mu.
func (t *Tracker) resetAll() {
	t.modes = make(map[int]bool)
	t.kitty = nil
	t.kittyBase = 0
	t.keypadApp = false
	t.otherKeys = 0
	t.cursorStyle = 0
	t.g0, t.g1, t.shiftOut = "", "", false
	t.palette = nil
	t.dynColor = [3]string{}
}

// softReset is DECSTR: of what this tracks, the keypad mode and the character
// sets return to defaults (DEC STD 070); DEC private modes, the cursor style
// and colours are left alone. Caller holds t.mu.
func (t *Tracker) softReset() {
	t.keypadApp = false
	t.g0, t.g1, t.shiftOut = "", "", false
}

// applyParams records each ';'-separated mode number in t.params with value set.
// Caller holds t.mu.
func (t *Tracker) applyParams(set bool) {
	start := 0
	for i := 0; i <= len(t.params); i++ {
		if i == len(t.params) || t.params[i] == ';' {
			if i > start {
				if n, err := strconv.Atoi(string(t.params[start:i])); err == nil {
					t.modes[n] = set
				}
			}
			start = i + 1
		}
	}
}

// applyKitty applies one kitty keyboard sequence, t.intro + t.params + 'u'.
// Caller holds t.mu.
func (t *Tracker) applyKitty() {
	var nums []int
	start := 0
	for i := 0; i <= len(t.params); i++ {
		if i == len(t.params) || t.params[i] == ';' {
			n := -1 // absent: the sequence's own default applies
			if i > start {
				if v, err := strconv.Atoi(string(t.params[start:i])); err == nil {
					n = v
				}
			}
			nums = append(nums, n)
			start = i + 1
		}
	}
	arg := func(i, def int) int {
		if i < len(nums) && nums[i] >= 0 {
			return nums[i]
		}
		return def
	}
	switch t.intro {
	case '>':
		t.kitty = append(t.kitty, arg(0, 0))
	case '<':
		n := arg(0, 1)
		if n >= len(t.kitty) {
			t.kitty = t.kitty[:0]
		} else {
			t.kitty = t.kitty[:len(t.kitty)-n]
		}
	case '=':
		cur := &t.kittyBase
		if len(t.kitty) > 0 {
			cur = &t.kitty[len(t.kitty)-1]
		}
		flags := arg(0, 0)
		switch arg(1, 1) {
		case 1:
			*cur = flags
		case 2:
			*cur |= flags
		case 3:
			*cur &^= flags
		}
	}
}

// Mode reports the last value seen for private mode n, and whether it has been
// seen at all.
func (t *Tracker) Mode(n int) (set, seen bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	set, seen = t.modes[n]
	return set, seen
}

// OnAltScreen reports whether the session is currently in an alternate-screen
// buffer (any of the 47 / 1047 / 1049 modes last seen set). Reattach uses this
// to decide replay scope: while a full-screen app is live we replay the whole
// ring (the app repaints over any partial frame), but once it has exited we
// skip the now-meaningless alt-screen episode — replaying its absolute-cursor
// frame fragments onto the primary screen is exactly what corrupts the display.
func (t *Tracker) OnAltScreen() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.modes[47] || t.modes[1047] || t.modes[1049]
}

// Preamble returns the escape-sequence bytes that re-establish every tracked,
// non-excluded mode at its last-known value: the screen-switch head described
// below, then Modes. nil if there is nothing to restore.
//
// Special case — the alternate screen. The alt-screen modes (47/1047/1049) are
// excluded from the generic loop because we must never replay a *reset*
// (ESC[?1049l) on the primary screen, and replaying a stale *set* when the app
// has already exited would strand the client on an empty alt buffer. But when
// the session is CURRENTLY in the alt screen (a full-screen app is live), the
// reattaching client must enter it too — otherwise, if the establishing
// ESC[?1049h has already been evicted from the ring window, the app's
// absolute-cursor frame fragments replay onto the primary screen and corrupt
// it. So we emit the entry near the front (before the mouse modes and the
// replayed ring), and only when on the alt screen. The reset direction is left
// to SnapshotFrom, which trims a finished episode instead.
//
// Three sequences therefore lead, in this order, and the order is not
// cosmetic. On a real Windows console the alternate buffer's cursor visibility
// is FROZEN at whatever the primary buffer held at the instant of the
// ESC[?1049h: DECTCEM issued afterwards, from inside the alternate buffer,
// does not reach it in either direction — it silently lands on the primary
// buffer instead. Measured on conhost; vtgrid/repaint_console_windows_test.go
// asserts it.
//
//  1. ESC[?1049l, so that the entry below is a REAL switch even when the
//     client's terminal is already on the alternate buffer (a reattach into
//     the same terminal, or a replay that already carried it there). Against a
//     client on the primary buffer this is inert.
//  2. DECTCEM at its tracked value, while the primary buffer is current, so
//     the switch carries it across.
//  3. ESC[?1049h.
//
// With DECTCEM after the entry — where ascending mode order would put it — a
// full-screen app that hides its cursor AFTER going full-screen, which is the
// ordinary pattern, leaves every reattaching Windows client with a cursor it
// asked to have hidden, and one that hides before going full-screen loses the
// cursor it asked to keep. Neither is recoverable later in the stream.
func (t *Tracker) Preamble() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []byte
	onAlt := t.modes[1049] || t.modes[1047] || t.modes[47]
	cursorVis, haveCursor := t.modes[decCursorVisible]
	// The leave exists ONLY to give the cursor bit a real switch to ride, so it
	// is emitted only when there is one to carry. With no tracked DECTCEM the
	// entry alone is what it always was, and a client already on the alternate
	// buffer is not dragged through a switch that would buy it nothing.
	if onAlt && haveCursor {
		out = appendMode(out, 1049, false)
	}
	if haveCursor {
		out = appendMode(out, decCursorVisible, cursorVis)
	}
	if onAlt {
		out = appendMode(out, 1049, true)
	}
	out = t.appendModesLocked(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// Modes returns Preamble without its head: every tracked mode except DECTCEM
// and the excluded ones, at its last value, in ascending mode order for
// determinism. It is what has to follow a vtgrid Repaint, which carries DECTCEM
// and the screen selection itself and none of the input-affecting modes. nil
// if there is nothing to restore.
func (t *Tracker) Modes() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.appendModesLocked(nil)
	if len(out) == 0 {
		return nil
	}
	return out
}

// appendModesLocked is Modes into out. Caller holds t.mu.
func (t *Tracker) appendModesLocked(out []byte) []byte {
	keys := make([]int, 0, len(t.modes))
	for m := range t.modes {
		if m == decCursorVisible {
			continue // Preamble emits it ahead of the screen switch
		}
		if !excludedFromPreamble(m) {
			keys = append(keys, m)
		}
	}
	sort.Ints(keys)
	for _, m := range keys {
		out = appendMode(out, m, t.modes[m])
	}
	// The kitty keyboard flags last, on whichever screen the head selected:
	// the protocol keeps one stack per screen, and the client's was emptied
	// when it last detached. One push restores the app's current flags.
	switch {
	case len(t.kitty) > 0 && t.kitty[len(t.kitty)-1] != 0:
		out = append(out, "\x1b[>"+strconv.Itoa(t.kitty[len(t.kitty)-1])+"u"...)
	case len(t.kitty) == 0 && t.kittyBase != 0:
		out = append(out, "\x1b[="+strconv.Itoa(t.kittyBase)+";1u"...)
	}
	// Then the state that is not a DEC mode, each only when it differs from
	// the terminal's default, in a fixed order for determinism.
	if t.keypadApp {
		out = append(out, "\x1b="...)
	}
	if t.otherKeys != 0 {
		out = append(out, "\x1b[>4;"+strconv.Itoa(t.otherKeys)+"m"...)
	}
	if t.cursorStyle != 0 {
		out = append(out, "\x1b["+strconv.Itoa(t.cursorStyle)+" q"...)
	}
	if t.g0 != "" {
		out = append(out, "\x1b("+t.g0...)
	}
	if t.g1 != "" {
		out = append(out, "\x1b)"+t.g1...)
	}
	if t.shiftOut {
		out = append(out, 0x0e)
	}
	idx := make([]int, 0, len(t.palette))
	for i := range t.palette {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		out = append(out, "\x1b]4;"+strconv.Itoa(i)+";"+t.palette[i]+"\x07"...)
	}
	for i, c := range t.dynColor {
		if c != "" {
			out = append(out, "\x1b]"+strconv.Itoa(10+i)+";"+c+"\x07"...)
		}
	}
	return out
}

func appendMode(out []byte, mode int, set bool) []byte {
	final := byte('l')
	if set {
		final = 'h'
	}
	out = append(out, 0x1b, '[', '?')
	out = append(out, strconv.Itoa(mode)...)
	return append(out, final)
}
