package cli

import (
	"bytes"
	"context"
	"fmt"
)

// HostLogOlderChunk is how much one "read older" step of a log view asks for:
// the size of a tail read, so each step is one more screenful of the same kind.
const HostLogOlderChunk = 64 << 10

// HostLogBeforeWith reads the part of a process log that ends at byte before,
// for a view that already shows the log from before onwards: the server's when
// runnerPrefix is "", else that runner's. The answer ends exactly at before, so
// it joins what the view shows without a gap or an overlap, and starts at a
// line boundary unless it starts the log.
//
// oldest reports that nothing older can be read after this answer: it starts
// at byte 0, or the in-process ring has already dropped what lies before it
// (the ring keeps its last 1 MiB; a --log-file keeps everything).
func HostLogBeforeWith(ctx context.Context, c *Client, runnerPrefix string, before uint64) (snap HostLogSnapshot, oldest bool, err error) {
	if before == 0 {
		return HostLogSnapshot{}, true, nil
	}
	asked, n := hostLogOlderWindow(before)
	opts := HostLogOpts{HasOffset: true, Offset: asked, MaxBytes: n}
	if runnerPrefix == "" {
		snap, err = HostLogServerWith(ctx, c, opts)
	} else {
		snap, err = HostLogRunnerWith(ctx, c, runnerPrefix, opts)
	}
	if err != nil {
		return HostLogSnapshot{}, false, err
	}
	return trimHostLogOlder(snap, asked, before)
}

// hostLogOlderWindow is the range one older step asks for: up to
// HostLogOlderChunk bytes ending at before.
func hostLogOlderWindow(before uint64) (offset uint64, n uint32) {
	size := uint64(HostLogOlderChunk)
	if before < size {
		size = before
	}
	return before - size, uint32(size)
}

// trimHostLogOlder fits a range answer to the view it is prepended to. A ring
// that dropped the bytes asked for answers from its earliest byte instead, so
// the answer can run past before (cut) or start at or after it (nothing older
// is left). An answer that stops short of before means the log shrank since the
// view read it (a truncated or replaced --log-file): joining the two would
// show a gap as continuous text, so it is an error and the view is reloaded.
func trimHostLogOlder(snap HostLogSnapshot, asked, before uint64) (HostLogSnapshot, bool, error) {
	if snap.StartOffset >= before {
		snap.StartOffset, snap.Data = before, nil
		return snap, true, nil
	}
	if keep := before - snap.StartOffset; uint64(len(snap.Data)) > keep {
		snap.Data = snap.Data[:keep]
	}
	if end := snap.StartOffset + uint64(len(snap.Data)); end < before {
		return HostLogSnapshot{}, false, fmt.Errorf("the log is shorter than when it was read (it ends at byte %d, the view starts at %d): reload it", end, before)
	}
	if snap.StartOffset == 0 || snap.StartOffset > asked {
		// The start of the log, or the earliest byte the ring still holds: its
		// first line is all there is of that line.
		return snap, true, nil
	}
	return AlignHostLogToLine(snap), false, nil
}

// AlignHostLogToLine drops a partial first line from a snapshot that does not
// start the log, so a view shows whole lines and a multi-byte character is not
// cut at its start. The bytes dropped are the end of the line before, which the
// next older read brings back. A snapshot with no line break before its last
// byte (one line longer than the read) is left as it is.
func AlignHostLogToLine(snap HostLogSnapshot) HostLogSnapshot {
	if snap.StartOffset == 0 {
		return snap
	}
	i := bytes.IndexByte(snap.Data, '\n')
	if i < 0 || i+1 >= len(snap.Data) {
		return snap
	}
	snap.StartOffset += uint64(i + 1)
	snap.Data = snap.Data[i+1:]
	return snap
}
