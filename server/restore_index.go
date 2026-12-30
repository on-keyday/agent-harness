package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"

	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// restoreIndex answers `restore --list` without parsing the WAL again each
// time. The WAL is append-only (nothing in the server rewrites or compacts it;
// WAL cuts only a last line that does not parse, which the index has not
// consumed), so the index remembers the byte offset it has consumed and, on the
// next question, reads only what was appended since.
//
// It is for the cost of the question, not for its answer: a full read parsed
// every event the server ever wrote (a task_created carries a whole prompt) on
// every open of the WebUI's 削除済み list, which is seconds on a small host.
// The state is every task id's flags, so memory grows with the WAL's tasks; the
// prompts it keeps are the same ones the old read held for the length of one call.
//
// A file smaller than the consumed offset was replaced: the index starts over.
// A last line without its newline is consumed only if it parses (a crashed
// write), otherwise it is left for the next call (a write in progress).
type restoreIndex struct {
	mu     sync.Mutex
	path   string
	offset int64
	line   int
	st     *restoreState
}

func (x *restoreIndex) list(walPath string, live func(string) bool, log *slog.Logger) ([]Restorable, protocol.RestoreWALStatus) {
	if walPath == "" {
		return nil, protocol.RestoreWALStatus_NoDataDir
	}
	// Asked BEFORE the read, because a missing file reads as an empty list --
	// which is how "the server never wrote one" and "no prune is standing"
	// became the same answer.
	fi, err := datadir.At(walPath).Stat()
	if err != nil {
		return nil, protocol.RestoreWALStatus_Missing
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.st == nil || x.path != walPath || fi.Size() < x.offset {
		x.path, x.offset, x.line, x.st = walPath, 0, 0, newRestoreState()
	}
	defects, rerr := x.advance(walPath, log)
	if defects > 0 && log != nil {
		log.Error("WAL: records skipped as unreadable — their tasks are absent",
			"op", "restorable", "path", walPath, "skipped", defects)
	}
	if rerr != nil && log != nil {
		log.Error("restorable: WAL read did not complete", "path", walPath, "err", rerr)
	}
	// Unreadable answers "why is the list empty", so it is reserved for a read
	// that produced nothing at all. Damage to part of the file is damage to the
	// ANSWER, and a list built from the records that did read is a real list.
	if x.offset == 0 && rerr != nil {
		return nil, protocol.RestoreWALStatus_Unreadable
	}
	return x.st.list(live), protocol.RestoreWALStatus_Ok
}

// advance applies the events between the consumed offset and the end the file
// has when it starts: reading on past that could join a torn last line to what
// WAL wrote in its place meanwhile. It returns how many lines did not parse, and a read error that stopped it.
func (x *restoreIndex) advance(walPath string, log *slog.Logger) (defects int, err error) {
	f, err := datadir.At(walPath).Open()
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	br := bufio.NewReaderSize(io.NewSectionReader(f, x.offset, fi.Size()-x.offset), 1<<16)
	for {
		b, rerr := br.ReadBytes('\n')
		complete := rerr == nil
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return defects, rerr
		}
		if len(b) > 0 {
			var ev WALEvent
			blank := len(trimNL(b)) == 0
			perr := error(nil)
			if !blank {
				perr = json.Unmarshal(b, &ev)
			}
			switch {
			case !complete && perr != nil:
				// A write in progress: leave it for the next call.
				return defects, nil
			case perr != nil:
				defects++
			case !blank:
				x.st.apply(ev)
			}
			x.offset += int64(len(b))
			x.line++
		}
		if !complete {
			return defects, nil
		}
	}
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}
