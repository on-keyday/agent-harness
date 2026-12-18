package vtgrid

// SPIKE — throwaway, NOT FOR LANDING (docs/superpowers/specs/2026-12-19-rendered-attach-design.md §7).
// Checks the design's diagnosis on a real Windows terminal: a session's output
// drawn through vtgrid, rows at absolute positions, the position re-set after
// every non-ASCII cell, input modes and queries passed through.

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// SpikeMirror is an io.Writer that feeds a session's output to a Terminal and
// paints the operator's terminal from it.
type SpikeMirror struct {
	mu      sync.Mutex
	t       *Terminal
	out     io.Writer
	painted []string
	pending bool
	closed  bool
	seq     []byte // the escape sequence being scanned, across writes
	inOSC   bool
}

const spikeFrame = 16 * time.Millisecond

func NewSpikeMirror(out io.Writer, cols, rows int) *SpikeMirror {
	m := &SpikeMirror{t: New(cols, rows), out: out}
	io.WriteString(out, "\x1b[?1049h\x1b[H\x1b[2J")
	return m
}

// Resize follows the operator's terminal; the next frame repaints every row.
func (m *SpikeMirror) Resize(cols, rows int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.t.Resize(cols, rows)
	m.painted = nil
	io.WriteString(m.out, "\x1b[H\x1b[2J")
	m.schedule()
}

func (m *SpikeMirror) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	start := 0
	for i, b := range p {
		pass, paintFirst := m.scan(b)
		if pass == nil {
			continue
		}
		if paintFirst {
			m.t.Write(p[start : i+1])
			start = i + 1
			m.paint()
		}
		m.out.Write(pass)
	}
	m.t.Write(p[start:])
	m.schedule()
	return len(p), nil
}

// scan advances over one output byte and returns a sequence to pass through to
// the operator's terminal when one completes (paintFirst: paint the grid before
// it, for a cursor-position query).
func (m *SpikeMirror) scan(b byte) (pass []byte, paintFirst bool) {
	if len(m.seq) == 0 {
		if b == 0x1b {
			m.seq = append(m.seq, b)
		} else if b == 0x07 {
			return []byte{0x07}, false // BEL
		}
		return nil, false
	}
	m.seq = append(m.seq, b)
	if len(m.seq) > 512 { // not a sequence worth keeping
		m.seq, m.inOSC = m.seq[:0], false
		return nil, false
	}
	s := m.seq
	if len(s) == 2 {
		switch b {
		case '[':
			return nil, false
		case ']':
			m.inOSC = true
			return nil, false
		case '=', '>': // DECKPAM / DECKPNM
			out := append([]byte(nil), s...)
			m.seq = m.seq[:0]
			return out, false
		default:
			m.seq = m.seq[:0]
			return nil, false
		}
	}
	if m.inOSC {
		end := 0
		if b == 0x07 {
			end = 1
		} else if b == '\\' && s[len(s)-2] == 0x1b {
			end = 2
		}
		if end == 0 {
			return nil, false
		}
		body := string(s[2 : len(s)-end])
		out := append([]byte(nil), s...)
		m.seq, m.inOSC = m.seq[:0], false
		if strings.HasPrefix(body, "52;") || body == "10;?" || body == "11;?" || body == "12;?" || strings.HasPrefix(body, "7501;?") {
			return out, false
		}
		return nil, false
	}
	// CSI: ESC [ params intermediates final(0x40-0x7e)
	if b < 0x40 || b > 0x7e {
		return nil, false
	}
	out := append([]byte(nil), s...)
	m.seq = m.seq[:0]
	params := string(s[2 : len(s)-1])
	final := b
	switch {
	case final == 'n': // DSR
		return out, strings.HasSuffix(params, "6")
	case final == 'c', final == 'q' && strings.HasPrefix(params, ">"), final == 'p' && strings.HasSuffix(params, "$"):
		return out, false // DA, XTVERSION, DECRQM
	case final == 'u' && params != "" && strings.ContainsAny(params[:1], "?><="):
		return out, false // kitty keyboard query / push / pop / set
	case final == 'm' && strings.HasPrefix(params, ">"):
		return out, false // modifyOtherKeys
	case (final == 'h' || final == 'l') && strings.HasPrefix(params, "?"):
		var keep []string
		for _, n := range strings.Split(params[1:], ";") {
			switch n {
			case "1", "66", "9", "1000", "1001", "1002", "1003", "1004", "1005", "1006", "1015", "1016", "2004", "2031", "9001":
				keep = append(keep, n)
			}
		}
		if len(keep) == 0 {
			return nil, false
		}
		return []byte("\x1b[?" + strings.Join(keep, ";") + string(final)), false
	}
	return nil, false
}

func (m *SpikeMirror) schedule() {
	if m.pending || m.closed {
		return
	}
	m.pending = true
	time.AfterFunc(spikeFrame, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.pending = false
		if !m.closed {
			m.paint()
		}
	})
}

// paint writes every row that differs from what was last painted, each at an
// absolute position, with the position re-set after every non-ASCII cell.
func (m *SpikeMirror) paint() {
	cols, rows := m.t.Size()
	if len(m.painted) != rows {
		m.painted = make([]string, rows)
	}
	var f strings.Builder
	f.WriteString("\x1b[?2026h\x1b[?7l\x1b[?25l")
	for y := 0; y < rows; y++ {
		row := m.rowString(y, cols)
		if row == m.painted[y] {
			continue
		}
		m.painted[y] = row
		fmt.Fprintf(&f, "\x1b[%d;1H\x1b[0m\x1b[2K", y+1)
		f.WriteString(row)
	}
	x, y, vis := m.t.Cursor()
	fmt.Fprintf(&f, "\x1b[0m\x1b[?7h\x1b[%d;%dH", y+1, x+1)
	if vis {
		f.WriteString("\x1b[?25h")
	}
	f.WriteString("\x1b[?2026l")
	io.WriteString(m.out, f.String())
}

func (m *SpikeMirror) rowString(y, cols int) string {
	var b strings.Builder
	var cur pen
	covered := 0 // the first column not covered by the glyph painted last
	for x := 0; x < cols; x++ {
		c := m.t.CellAt(x, y)
		if c.Width == 0 {
			if x < covered {
				continue // the right half of the wide glyph to its left
			}
			// An orphaned right half (its left half was overwritten): a real
			// terminal shows a blank there.
			c = Cell{Rune: ' ', Width: 1, Attr: c.Attr, FG: c.FG, BG: c.BG}
		}
		covered = x + int(c.Width)
		want := pen{Attr: c.Attr, Under: c.Under, FG: c.FG, BG: c.BG, UnderFG: c.UnderFG}
		if want != cur {
			b.WriteString(sgr(want))
			cur = want
		}
		text := m.t.Text(c)
		b.WriteString(text)
		if c.Rune >= 0x80 || len(text) > 1 {
			fmt.Fprintf(&b, "\x1b[%d;%dH", y+1, x+int(c.Width)+1)
		}
	}
	return b.String()
}

// Close paints nothing more and leaves the operator's alternate screen.
func (m *SpikeMirror) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.paint()
	m.closed = true
	io.WriteString(m.out, "\x1b[?1049l")
}

// Flush paints now (spike test hook).
func (m *SpikeMirror) Flush() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.paint()
}

// Lines is the grid the mirror holds (spike test hook).
func (m *SpikeMirror) Lines() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.t.Lines()
}
