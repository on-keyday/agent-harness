package vtgrid

// SPIKE — throwaway, NOT FOR LANDING. Reconstruction: what the mirror paints,
// fed to a second terminal, must show the mirror's grid.

import (
	"bytes"
	"testing"
)

func spikeCheck(t *testing.T, name string, data []byte, cols, rows, chunk int) {
	var out bytes.Buffer
	m := NewSpikeMirror(&out, cols, rows)
	ref := New(cols, rows)
	frames, bad := 0, 0
	for i := 0; i < len(data); i += chunk {
		end := min(i+chunk, len(data))
		m.Write(data[i:end])
		m.Flush()
		frames++
		ref.Write(out.Bytes())
		out.Reset()
		want, got := spikeVisual(m.t), spikeVisual(ref)
		for y := range want {
			if want[y] != got[y] {
				if bad < 3 {
					t.Errorf("%s frame %d row %d:\n want %q\n got  %q", name, frames, y, want[y], got[y])
				}
				bad++
				break
			}
		}
	}
	t.Logf("%s: %d frames, %d mismatched", name, frames, bad)
}

func TestSpikeMirrorReconstructsTheCorpus(t *testing.T) {
	for _, name := range []string{"agy-start", "agy-tui", "claude-tui", "codex-tui", "opencode-tui", "htop", "altscreen", "torture", "pwsh"} {
		spikeCheck(t, name, loadVTCorpus(t, name), 150, 40, 997)
	}
}

func TestSpikeMirrorFullWidth(t *testing.T) {
	var in bytes.Buffer
	in.WriteString("\x1b[?1049h\x1b[2J\x1b[H")
	for i := 0; i < 30; i++ {
		in.WriteString("SSH越しのTUIは本当につらい ❤️ 全角と半角が混ざる\r\n")
		in.WriteString("\x1b[3D\x1b[1A残像\x1b[1B\r")
	}
	spikeCheck(t, "fullwidth", in.Bytes(), 60, 20, 37)
}

// spikeVisual is what a terminal shows: an orphaned right half as a blank.
func spikeVisual(t *Terminal) []string {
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
