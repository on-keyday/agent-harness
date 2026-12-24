package runner

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// maxFileErrorLen bounds the reason of a failed reread on the wire.
const maxFileErrorLen = 256

// fileStamp is what a poll compares: a change is the stamp moving.
type fileStamp struct {
	ok   bool
	mod  time.Time
	size int64
	err  string
}

// watchedFile is what a file reread while the runner runs has in common,
// whatever it holds (RootsWatcher, AgentsWatcher): when it is due to be read,
// and which failure the server was last told. mu guards the fields below it.
type watchedFile struct {
	Path string
	Stat func(string) (os.FileInfo, error)
	Read func(string) ([]byte, error)

	mu      sync.Mutex
	applied fileStamp // the stamp the state was last read at (or failed at)
	last    fileStamp // the stamp the previous poll saw
	lastErr string    // the reason in force; "" when the file read well
	sentErr string    // the reason the server was last told
}

// unsentReason differs from every reason, so the next one goes out.
const unsentReason = "\x00unsent"

func (w *watchedFile) stamp() fileStamp {
	fi, err := w.Stat(w.Path)
	if err != nil {
		return fileStamp{err: err.Error()}
	}
	return fileStamp{ok: true, mod: fi.ModTime(), size: fi.Size()}
}

// prime takes the file as it is now as already read.
func (w *watchedFile) prime() {
	w.applied = w.stamp()
	w.last = w.applied
}

// next is one look at the file: due once a changed stamp held still for two
// looks (a file mid-write is not read), then with its content or why it could
// not be read. what names the file in that reason.
func (w *watchedFile) next(what string) (data []byte, due bool, err error) {
	s := w.stamp()
	if s == w.applied {
		w.last = s
		return nil, false, nil
	}
	if s != w.last {
		w.last = s // moving: wait for it to hold still
		return nil, false, nil
	}
	w.applied = s
	if !s.ok {
		return nil, true, fmt.Errorf("%s %s: %s", what, w.Path, s.err)
	}
	data, err = w.Read(w.Path)
	if err != nil {
		return nil, true, fmt.Errorf("%s %s: %w", what, w.Path, err)
	}
	return data, true, nil
}

// failed records reason, cut to what the wire carries, as the one in force.
// told is true when the server has it already.
func (w *watchedFile) failed(reason string) (cut string, told bool) {
	if len(reason) > maxFileErrorLen {
		reason = strings.ToValidUTF8(reason[:maxFileErrorLen], "")
	}
	w.lastErr = reason
	return reason, reason == w.sentErr
}

// pollUntil calls poll every interval until ctx ends.
func pollUntil(ctx context.Context, interval time.Duration, poll func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			poll()
		}
	}
}
