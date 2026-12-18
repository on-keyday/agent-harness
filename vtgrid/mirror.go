package vtgrid

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Mirror draws a live session on the operator's terminal from a Terminal fed
// with the session's output, instead of passing those bytes on
// (docs/superpowers/specs/2026-12-19-rendered-attach-design.md). An app that
// updates its screen with relative cursor moves drifts on a terminal that
// counts some character's width differently from the app, and the drift
// accumulates until something repaints everything. Here only this package
// counts widths, and the operator's terminal is given whole rows at absolute
// positions, the position re-set after every non-ASCII cell: a disagreement
// left between this package and the terminal can shift at most one cell, for
// one frame.
//
// Painting is coalesced into frames: a frame is painted one Frame interval
// after the first byte not yet painted, so a burst is one frame. What changes
// what the terminal sends, and every query the app expects an answer to, is
// passed through as it arrives (passScanner).
type Mirror struct {
	mu      sync.Mutex
	out     io.Writer
	opts    MirrorOptions
	t       *Terminal
	scan    passScanner
	painted []string
	// termCols, termRows: the operator's terminal at the last frame; a change
	// repaints everything.
	termCols, termRows int
	title              string
	status             ProgramStatus
	pending            bool
	closed             bool
	timer              *time.Timer
}

// MirrorOptions sizes a Mirror. TermSize is the operator's terminal, read at
// every frame. SessionSize, when it reports ok, is the size of the session's
// screen (a view attach is told the PTY's size); otherwise the screen is the
// terminal's size (a control attach sets the PTY to it). Frame is the
// coalescing interval; 0 means mirrorFrame.
type MirrorOptions struct {
	TermSize    func() (cols, rows int, ok bool)
	SessionSize func() (cols, rows int, ok bool)
	Frame       time.Duration
}

const mirrorFrame = 16 * time.Millisecond

// NewMirror starts drawing on out: it enters the operator's alternate screen,
// so the operator's own shell output is not painted over, and Close leaves it.
func NewMirror(out io.Writer, opts MirrorOptions) *Mirror {
	if opts.Frame <= 0 {
		opts.Frame = mirrorFrame
	}
	m := &Mirror{out: out, opts: opts}
	cols, rows := m.gridSize(80, 24)
	m.t = New(cols, rows)
	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[H\x1b[2J")
	return m
}

// gridSize is the session's screen size: SessionSize's, else the terminal's,
// else def.
func (m *Mirror) gridSize(defCols, defRows int) (int, int) {
	if m.opts.SessionSize != nil {
		if c, r, ok := m.opts.SessionSize(); ok && c > 0 && r > 0 {
			return c, r
		}
	}
	return m.termSize(defCols, defRows)
}

func (m *Mirror) termSize(defCols, defRows int) (int, int) {
	if m.opts.TermSize != nil {
		if c, r, ok := m.opts.TermSize(); ok && c > 0 && r > 0 {
			return c, r
		}
	}
	return defCols, defRows
}

// Write feeds the session's output. It never fails; after Close it does
// nothing.
func (m *Mirror) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return len(p), nil
	}
	m.fitLocked()
	start := 0
	for i, b := range p {
		pass, paintFirst := m.scan.step(b)
		if pass == nil {
			continue
		}
		if paintFirst {
			_, _ = m.t.Write(p[start : i+1])
			start = i + 1
			m.paintLocked()
		}
		_, _ = m.out.Write(pass)
	}
	_, _ = m.t.Write(p[start:])
	m.schedule()
	return len(p), nil
}

// schedule arranges a frame one interval from now unless one is pending.
func (m *Mirror) schedule() {
	if m.pending || m.closed {
		return
	}
	m.pending = true
	m.timer = time.AfterFunc(m.opts.Frame, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.pending = false
		if !m.closed {
			m.paintLocked()
		}
	})
}

// paint paints a frame now.
func (m *Mirror) paint() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.paintLocked()
}

// paintLocked writes one frame: every visible row that differs from what was
// last painted, then the cursor, then the title and program status if they
// changed.
func (m *Mirror) paintLocked() {
	m.fitLocked()
	gc, gr := m.t.Size()
	tc, tr := m.termSize(gc, gr)
	var f strings.Builder
	f.WriteString("\x1b[?2026h\x1b[?7l\x1b[?25l")
	if tc != m.termCols || tr != m.termRows {
		m.termCols, m.termRows = tc, tr
		m.painted = nil
		f.WriteString("\x1b[0m\x1b[2J")
	}
	cols, rows := min(gc, tc), min(gr, tr)
	if len(m.painted) != rows {
		m.painted = make([]string, rows)
		for y := range m.painted {
			m.painted[y] = "\x00" // never a painted row: forces the first paint
		}
	}
	for y := 0; y < rows; y++ {
		row := m.rowString(y, cols)
		if row == m.painted[y] {
			continue
		}
		m.painted[y] = row
		fmt.Fprintf(&f, "\x1b[%d;1H\x1b[0m\x1b[2K", y+1)
		f.WriteString(row)
	}
	f.WriteString("\x1b[0m\x1b[?7h")
	if x, y, vis := m.t.Cursor(); x < cols && y < rows {
		fmt.Fprintf(&f, "\x1b[%d;%dH", y+1, x+1)
		if vis {
			f.WriteString("\x1b[?25h")
		}
	}
	f.WriteString("\x1b[?2026l")
	if title := m.t.Title(); title != m.title {
		m.title = title
		f.WriteString(titleOSC(title))
	}
	if st := m.t.ProgramStatus(); st != m.status {
		m.status = st
		if st.State != "" {
			f.WriteString(programStatusOSC(st))
		}
	}
	_, _ = io.WriteString(m.out, f.String())
}

// fitLocked gives the grid the session's current size. Write calls it before
// feeding: the app's redraw for a new size follows the resize at once, often in
// the same Write, and fed to the old size it would stay wrong until the app
// next repaints those rows. A grid resize also clears the operator's screen at
// the next frame, so rows a smaller grid no longer covers do not keep the old
// screen.
func (m *Mirror) fitLocked() {
	gc, gr := m.gridSize(m.t.Size())
	if c, r := m.t.Size(); c != gc || r != gr {
		m.t.Resize(gc, gr)
		m.painted = nil
		m.termCols, m.termRows = -1, -1 // the next frame clears and repaints all
	}
}

// rowString is row y's first cols cells as terminal output: the cells with
// their style, the position re-set after every non-ASCII cell, an orphaned
// right half of a wide glyph (its left half overwritten) as the blank a
// terminal shows there.
func (m *Mirror) rowString(y, cols int) string {
	var b strings.Builder
	var cur pen
	covered := 0 // the first column the glyph painted last does not cover
	for x := 0; x < cols; x++ {
		c := m.t.CellAt(x, y)
		if c.Width == 0 {
			if x < covered {
				continue // the right half of the wide glyph to its left
			}
			c = Cell{Rune: ' ', Width: 1, Attr: c.Attr, FG: c.FG, BG: c.BG}
		}
		if x+int(c.Width) > cols {
			break // a wide glyph that would not fit the terminal's width
		}
		covered = x + int(c.Width)
		want := pen{Attr: c.Attr, Under: c.Under, FG: c.FG, BG: c.BG, UnderFG: c.UnderFG}
		if want != cur {
			b.WriteString(sgr(want))
			cur = want
		}
		text := m.t.Text(c)
		b.WriteString(text)
		if (c.Rune >= 0x80 || len(text) > 1) && covered < cols {
			fmt.Fprintf(&b, "\x1b[%d;%dH", y+1, covered+1)
		}
	}
	return b.String()
}

// Close paints the last frame, leaves the operator's alternate screen and
// stops: later Writes do nothing and no pending frame is painted.
func (m *Mirror) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.paintLocked()
	m.closed = true
	if m.timer != nil {
		m.timer.Stop()
	}
	_, _ = io.WriteString(m.out, "\x1b[?1049l")
	return nil
}
