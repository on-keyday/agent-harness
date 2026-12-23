//go:build linux

package agentloop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// imageTypes are the only things sent to the provider as an image.
var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// imageType is the listed type b's own bytes say it is, or "".
func imageType(b []byte) string {
	if t := http.DetectContentType(b); slices.Contains(imageTypes, t) {
		return t
	}
	return ""
}

// errToolServer wraps everything that ends the tool server's use: it broke the
// protocol, did not answer, or ended. There is no way back from it: the loop
// reports it and exits, and never runs a tool anywhere else.
var errToolServer = errors.New("tool server")

// cancelGrace is how long a cancelled call may take to answer.
const cancelGrace = 10 * time.Second

// maxPreamble bounds what may be printed before the first answer.
const maxPreamble = 64 << 10

// toolClient is the loop's end of the tool protocol. One call at a time.
type toolClient struct {
	in      io.Writer
	errOut  io.Writer // where what the container's start prints goes
	replies chan toolReply
	grace   time.Duration

	lines chan []byte // to in, in order: a cancel must not overtake its call

	mu   sync.Mutex
	last int64 // the last id used
	want int64 // the id that may be answered now; 0 = none
	err  error // latched
	met  bool  // an answer has come

	broken chan struct{} // closed once err is set
}

func newToolClient(in io.Writer, out io.ReadCloser, errOut io.Writer) *toolClient {
	c := &toolClient{in: in, errOut: errOut, replies: make(chan toolReply, 1), broken: make(chan struct{}), grace: cancelGrace, lines: make(chan []byte, 16)}
	go c.pump(out)
	go c.write()
	return c
}

// fail latches the first reason the tool server is no longer used.
func (c *toolClient) fail(format string, args ...any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = fmt.Errorf("%w: %s", errToolServer, fmt.Sprintf(format, args...))
		close(c.broken)
	}
	return c.err
}

func (c *toolClient) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// started reports whether the tool server has answered at all.
func (c *toolClient) started() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.met
}

// lastLine keeps the last line that was written through it: why a sandbox that
// never started did not is what its wrapper said last.
type lastLine struct {
	w   io.Writer
	mu  sync.Mutex
	buf []byte
}

func (l *lastLine) Write(p []byte) (int, error) {
	l.mu.Lock()
	l.buf = append(l.buf, p...)
	if i := bytes.LastIndexByte(bytes.TrimRight(l.buf, "\r\n"), '\n'); i >= 0 {
		l.buf = append(l.buf[:0], l.buf[i+1:]...)
	}
	if len(l.buf) > 4096 {
		l.buf = append(l.buf[:0], l.buf[len(l.buf)-2048:]...)
	}
	l.mu.Unlock()
	return l.w.Write(p)
}

func (l *lastLine) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return oneLine(strings.ToValidUTF8(string(l.buf), "\uFFFD"), 300)
}

func (c *toolClient) pump(r io.ReadCloser) {
	// Closed, not left: a server that goes on writing to a pipe nobody reads
	// would keep the wait for the process from ever returning.
	defer r.Close()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxToolLine)
	preamble := 0
	for sc.Scan() {
		// Before the server the container's entrypoint runs, and prints on the
		// same stdout (the firewall modes do). Such a line is never an answer.
		if line := sc.Bytes(); !c.started() && !bytes.HasPrefix(line, []byte("{")) {
			if preamble += len(line) + 1; preamble > maxPreamble {
				c.fail("printed more than %d bytes before its first answer", maxPreamble)
				return
			}
			fmt.Fprintf(c.errOut, "%s\n", line)
			continue
		}
		var rep toolReply
		if err := json.Unmarshal(sc.Bytes(), &rep); err != nil {
			c.fail("sent a line that is not an answer: %q", clip(sc.Text(), 200))
			return
		}
		c.mu.Lock()
		ok := rep.ID != 0 && rep.ID == c.want
		if ok {
			c.want = 0
			c.met = true
		}
		c.mu.Unlock()
		if !ok {
			c.fail("answered id %d, which is not the call in progress", rep.ID)
			return
		}
		c.replies <- rep // never blocks: one call, one answer
	}
	if err := sc.Err(); errors.Is(err, bufio.ErrTooLong) {
		c.fail("sent a line longer than %d bytes", maxToolLine)
	} else if err != nil {
		c.fail("read: %v", err)
	} else {
		c.fail("ended")
	}
}

// send writes one line without waiting for it: a server that stops reading must
// not hold the caller past its deadline.
func (c *toolClient) send(req toolRequest) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(b)+1 > maxToolLine {
		return fmt.Errorf("the call is %d bytes; the most is %d", len(b), maxToolLine-1)
	}
	select {
	case c.lines <- append(b, '\n'):
		return nil
	default: // it answers calls it has not read
		return c.fail("does not read its input")
	}
}

func (c *toolClient) write() {
	for {
		select {
		case b := <-c.lines:
			if _, err := c.in.Write(b); err != nil {
				c.fail("write: %v", err)
				return
			}
		case <-c.broken:
			return
		}
	}
}

// call runs one tool. A cancelled ctx ends the command and still returns its
// answer. An error wrapping errToolServer is final; any other is this call's.
func (c *toolClient) call(ctx context.Context, tool string, args json.RawMessage, deadline time.Duration) (toolReply, error) {
	if err := c.failure(); err != nil {
		return toolReply{}, err
	}
	c.mu.Lock()
	c.last++
	id := c.last
	c.want = id
	c.mu.Unlock()
	if err := c.send(toolRequest{ID: id, Tool: tool, Args: args}); err != nil {
		c.mu.Lock()
		c.want = 0
		c.mu.Unlock()
		return toolReply{}, err
	}
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	done := ctx.Done()
	for {
		select {
		case rep := <-c.replies:
			return checkReply(tool, rep), nil
		case <-c.broken:
			// An answer that arrived just before the end still counts.
			select {
			case rep := <-c.replies:
				return checkReply(tool, rep), nil
			default:
			}
			return toolReply{}, c.failure()
		case <-timer.C:
			return toolReply{}, c.fail("did not answer %s in time", tool)
		case <-done:
			done = nil
			_ = c.send(toolRequest{ID: id, Cancel: true})
			timer.Reset(c.grace)
		}
	}
}

// checkReply enforces the caps on this side too.
func checkReply(tool string, rep toolReply) toolReply {
	if tool == toolDescribe {
		return rep // JSON, which a cut would break; start caps what it takes from it
	}
	// Room for the note a cut result ends with.
	if limit := maxResultText + 1024; len(rep.Content) > limit {
		rep.Content = clip(rep.Content, limit) + "\n" + truncatedNoteStart + "cut by the loop ...]"
		rep.Truncated = true
	}
	if rep.Image != nil && (len(rep.Image) > maxImageBytes || imageType(rep.Image) == "") {
		rep.Image = nil
		rep.IsError = true
		rep.Content += "\n[not an image that can be shown]"
	}
	return rep
}
