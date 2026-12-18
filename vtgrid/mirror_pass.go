package vtgrid

import "strings"

// passScanner finds, in a session's output, the sequences a Mirror hands to
// the operator's terminal unchanged rather than drawing
// (docs/superpowers/specs/2026-12-19-rendered-attach-design.md §4, items
// 4–6). The Mirror paints the screen, but input is spliced raw, so whatever
// changes what the terminal SENDS has to reach it as the app wrote it, at the
// point the app wrote it; and a query has to reach a terminal that answers it,
// because the app is live and waits (this package drops queries: see Write).
//
// Passed: the input-affecting DEC private modes (passModes; other modes in
// the same sequence are dropped from it), keypad mode (ESC = / ESC >),
// modifyOtherKeys (CSI > … m), the kitty keyboard protocol (CSI ? u, CSI > … u,
// CSI < … u, CSI = … u), device and status queries (CSI … n, CSI … c,
// CSI > … q, CSI ? … $ p), OSC 52, the colour queries (OSC 10/11/12 ;?), the
// program-status probe (OSC 7501 ;?) and BEL. A sequence split across writes
// is recognised: the scanner keeps its partial bytes between calls.
type passScanner struct {
	seq   []byte
	inOSC bool
}

// passMaxSeq bounds a sequence kept across bytes. Nothing passed is longer
// except an OSC 52 payload, which is dropped past it rather than kept growing.
const passMaxSeq = 64 << 10

var passModes = map[string]bool{
	"1": true, "9": true, "66": true,
	"1000": true, "1001": true, "1002": true, "1003": true, "1004": true, "1005": true, "1006": true,
	"1015": true, "1016": true, "2004": true, "2031": true, "9001": true,
}

// step advances over one output byte. pass is a sequence to write to the
// operator's terminal now; paintFirst asks the Mirror to paint before it (a
// cursor-position report must describe the screen the grid holds).
func (s *passScanner) step(b byte) (pass []byte, paintFirst bool) {
	if len(s.seq) == 0 {
		switch b {
		case 0x1b:
			s.seq = append(s.seq, b)
		case 0x07:
			return []byte{0x07}, false
		}
		return nil, false
	}
	if b == 0x1b && !s.inOSC {
		// An ESC inside a CSI cancels it and starts a new sequence.
		s.seq = append(s.seq[:0], b)
		return nil, false
	}
	s.seq = append(s.seq, b)
	if len(s.seq) > passMaxSeq {
		s.reset()
		return nil, false
	}
	seq := s.seq
	if len(seq) == 2 {
		switch b {
		case '[':
			return nil, false
		case ']':
			s.inOSC = true
			return nil, false
		case '=', '>':
			return s.take(), false
		}
		s.reset()
		return nil, false
	}
	if s.inOSC {
		end := 0
		switch {
		case b == 0x07:
			end = 1
		case b == '\\' && seq[len(seq)-2] == 0x1b:
			end = 2
		}
		if end == 0 {
			return nil, false
		}
		body := string(seq[2 : len(seq)-end])
		out := s.take()
		if strings.HasPrefix(body, "52;") || body == "10;?" || body == "11;?" || body == "12;?" || strings.HasPrefix(body, "7501;?") {
			return out, false
		}
		return nil, false
	}
	if b < 0x40 || b > 0x7e {
		return nil, false // a parameter or intermediate byte of a CSI
	}
	out := s.take()
	params := string(out[2 : len(out)-1])
	switch {
	case b == 'n':
		return out, params == "6" || params == "?6"
	case b == 'c', b == 'q' && strings.HasPrefix(params, ">"), b == 'p' && strings.HasPrefix(params, "?") && strings.HasSuffix(params, "$"):
		return out, false
	case b == 'u' && params != "" && strings.ContainsAny(params[:1], "?><="):
		return out, false
	case b == 'm' && strings.HasPrefix(params, ">"):
		return out, false
	case (b == 'h' || b == 'l') && strings.HasPrefix(params, "?"):
		var keep []string
		for _, n := range strings.Split(params[1:], ";") {
			if passModes[n] {
				keep = append(keep, n)
			}
		}
		if len(keep) == 0 {
			return nil, false
		}
		return []byte("\x1b[?" + strings.Join(keep, ";") + string(b)), false
	}
	return nil, false
}

// take returns the completed sequence and starts over.
func (s *passScanner) take() []byte {
	out := append([]byte(nil), s.seq...)
	s.reset()
	return out
}

func (s *passScanner) reset() {
	s.seq, s.inOSC = s.seq[:0], false
}
