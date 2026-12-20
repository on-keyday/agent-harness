package cli

import (
	"strings"
	"testing"
)

func TestHostLogOlderWindow(t *testing.T) {
	for _, c := range []struct {
		before uint64
		off    uint64
		n      uint32
	}{
		{before: 100, off: 0, n: 100},
		{before: HostLogOlderChunk, off: 0, n: HostLogOlderChunk},
		{before: HostLogOlderChunk + 5, off: 5, n: HostLogOlderChunk},
	} {
		off, n := hostLogOlderWindow(c.before)
		if off != c.off || n != c.n {
			t.Errorf("hostLogOlderWindow(%d) = %d, %d; want %d, %d", c.before, off, n, c.off, c.n)
		}
	}
}

func TestTrimHostLogOlder(t *testing.T) {
	// A file read answered as asked: cut to whole lines, ends at before.
	snap, oldest, err := trimHostLogOlder(HostLogSnapshot{StartOffset: 90, Data: []byte("tail\nline1\nline2\n")}, 90, 107)
	if err != nil || oldest || snap.StartOffset != 95 || string(snap.Data) != "line1\nline2\n" {
		t.Errorf("as asked: %d %q %v %v", snap.StartOffset, snap.Data, oldest, err)
	}
	// From byte 0: nothing dropped, and nothing older.
	snap, oldest, err = trimHostLogOlder(HostLogSnapshot{StartOffset: 0, Data: []byte("first\nsecond\n")}, 0, 13)
	if err != nil || !oldest || string(snap.Data) != "first\nsecond\n" {
		t.Errorf("from 0: %q %v %v", snap.Data, oldest, err)
	}
	// A ring that dropped what was asked answers from its earliest byte, past
	// before: cut at before, keep its first line, nothing older.
	snap, oldest, err = trimHostLogOlder(HostLogSnapshot{StartOffset: 150, Data: []byte("artial\nA\nshown already")}, 100, 159)
	if err != nil || !oldest || snap.StartOffset != 150 || string(snap.Data) != "artial\nA\n" {
		t.Errorf("ring clamp: %d %q %v %v", snap.StartOffset, snap.Data, oldest, err)
	}
	// The ring holds nothing before before any more.
	snap, oldest, err = trimHostLogOlder(HostLogSnapshot{StartOffset: 200, Data: []byte("x")}, 100, 160)
	if err != nil || !oldest || snap.StartOffset != 160 || len(snap.Data) != 0 {
		t.Errorf("ring past: %d %q %v %v", snap.StartOffset, snap.Data, oldest, err)
	}
	// The log shrank: an answer that stops short of before is refused.
	if _, _, err = trimHostLogOlder(HostLogSnapshot{StartOffset: 50, Data: []byte("ab\n")}, 50, 100); err == nil || !strings.Contains(err.Error(), "reload") {
		t.Errorf("shrunk: err = %v", err)
	}
}

func TestAlignHostLogToLine(t *testing.T) {
	s := AlignHostLogToLine(HostLogSnapshot{StartOffset: 10, Data: []byte("rtial\nwhole\n")})
	if s.StartOffset != 16 || string(s.Data) != "whole\n" {
		t.Errorf("align: %d %q", s.StartOffset, s.Data)
	}
	// One line longer than the read: left as it is, so the view still moves.
	s = AlignHostLogToLine(HostLogSnapshot{StartOffset: 10, Data: []byte("only-part-of-a-line\n")})
	if s.StartOffset != 10 {
		t.Errorf("single line: %d", s.StartOffset)
	}
	s = AlignHostLogToLine(HostLogSnapshot{StartOffset: 0, Data: []byte("a\nb")})
	if s.StartOffset != 0 || string(s.Data) != "a\nb" {
		t.Errorf("start of log: %d %q", s.StartOffset, s.Data)
	}
}
