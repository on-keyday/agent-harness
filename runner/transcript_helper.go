package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// TranscriptHelperName is the transcript helper's file name, without the
// Windows extension: what agent-runner runs when --transcript-helper is not
// given, from its own directory.
const TranscriptHelperName = "harness-transcript"

// transcriptHelperExitGrace bounds how long a helper that has answered may
// take to exit before it is killed.
const transcriptHelperExitGrace = 10 * time.Second

// ResolveTranscriptHelper returns the helper to run: configured
// (--transcript-helper) as exec.LookPath finds it, or, when that is empty,
// harness-transcript in the directory agent-runner itself runs from — where
// `make build` puts both, and where the runner already takes the harness-cli
// it hands its agents from (Session.BinDir).
//
// Resolved per request, as a stream adapter is per task: replacing the helper
// reaches the next request with no restart, which is what it exists for.
func ResolveTranscriptHelper(configured string) (string, error) {
	p := configured
	if p == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("no --transcript-helper given, and this runner's own directory is unknown: %w", err)
		}
		p = filepath.Join(filepath.Dir(exe), TranscriptHelperName)
		if runtime.GOOS == "windows" {
			p += ".exe"
		}
	}
	return exec.LookPath(p)
}

// TranscriptHelperKinds asks the helper which store kinds it knows.
func TranscriptHelperKinds(ctx context.Context, path string) ([]string, error) {
	resp, body, err := askTranscriptHelper(ctx, path, nil, transcriptproto.Request{Op: transcriptproto.OpKinds})
	if err != nil {
		return nil, err
	}
	if body != nil {
		body.Close()
	}
	if resp.Status != transcriptproto.StatusOK {
		return nil, fmt.Errorf("%s: %s", resp.Status, resp.Message)
	}
	return resp.Kinds, nil
}

// askTranscriptHelper runs the helper at path on req (transcriptproto) and
// returns its answer. env is the helper's environment, nil for this
// process's. For a get answered ok, body reads exactly resp.Size bytes and
// must be closed; a body that ends short reads io.ErrUnexpectedEOF. Every
// other answer has a nil body and the helper has already exited.
//
// The helper is started through hostcmd, so on Windows it gets no console
// window: it runs once per request, and a window per `transcript ls` would
// blink on the runner host's desktop.
func askTranscriptHelper(ctx context.Context, path string, env []string, req transcriptproto.Request) (transcriptproto.Response, io.ReadCloser, error) {
	req.V = transcriptproto.Version
	line, err := json.Marshal(req)
	if err != nil {
		return transcriptproto.Response{}, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := hostcmd.CommandContext(ctx, path)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(append(line, '\n'))
	stderr := &tailBuffer{max: 4 << 10}
	cmd.Stderr = stderr
	// Should anything the helper started hold its stdout past its exit,
	// Wait still returns.
	cmd.WaitDelay = transcriptHelperExitGrace
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return transcriptproto.Response{}, nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return transcriptproto.Response{}, nil, fmt.Errorf("transcript helper %s: %w", path, err)
	}
	p := &helperProc{cmd: cmd, out: out, cancel: cancel}
	br := bufio.NewReaderSize(out, 64<<10)
	failed := func(what error) error {
		werr := p.finish()
		msg := fmt.Sprintf("transcript helper %s: %v", path, what)
		if werr != nil {
			msg += " (" + werr.Error() + ")"
		}
		if s := strings.TrimSpace(stderr.String()); s != "" {
			msg += ": " + s
		}
		return errors.New(msg)
	}
	respLine, err := readLine(br, transcriptproto.MaxLine)
	if err != nil {
		return transcriptproto.Response{}, nil, failed(fmt.Errorf("no answer: %w", err))
	}
	var resp transcriptproto.Response
	if err := json.Unmarshal(respLine, &resp); err != nil {
		return transcriptproto.Response{}, nil, failed(fmt.Errorf("the answer is not JSON: %w", err))
	}
	if resp.V != transcriptproto.Version {
		return transcriptproto.Response{}, nil, failed(fmt.Errorf("it speaks protocol version %d, this runner %d", resp.V, transcriptproto.Version))
	}
	if req.Op != transcriptproto.OpGet || resp.Status != transcriptproto.StatusOK {
		// Nothing follows; how the helper exits no longer changes the answer.
		_ = p.finish()
		return resp, nil, nil
	}
	if resp.Size < 0 {
		return transcriptproto.Response{}, nil, failed(fmt.Errorf("announced %d bytes", resp.Size))
	}
	return resp, &helperBody{r: br, left: resp.Size, p: p}, nil
}

// readLine reads one line of at most max bytes, without its newline.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > max {
			return nil, fmt.Errorf("a line longer than %d bytes", max)
		}
		if err == nil {
			return bytes.TrimSuffix(line, []byte{'\n'}), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

type helperProc struct {
	cmd    *exec.Cmd
	out    io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
	err    error
}

// finish lets a helper that has said everything exit on its own — so its
// deferred cleanup runs, which on Windows removes a spool file — and kills it
// only past a grace. Reading to EOF first unblocks one still writing.
func (p *helperProc) finish() error {
	p.once.Do(func() {
		t := time.AfterFunc(transcriptHelperExitGrace, p.cancel)
		defer t.Stop()
		_, _ = io.Copy(io.Discard, p.out)
		p.err = p.cmd.Wait()
		p.cancel()
	})
	return p.err
}

// abort ends a helper whose answer is no longer wanted: closing its stdout
// fails its next write, so it stops and cleans up as it would on any write
// error, and the grace still bounds it.
func (p *helperProc) abort() {
	_ = p.out.Close()
	_ = p.finish()
}

// helperBody is a get's bytes as they come from the helper.
type helperBody struct {
	r    io.Reader
	left int64
	p    *helperProc
}

func (b *helperBody) Read(buf []byte) (int, error) {
	if b.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(buf)) > b.left {
		buf = buf[:b.left]
	}
	n, err := b.r.Read(buf)
	b.left -= int64(n)
	if errors.Is(err, io.EOF) && b.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	if b.left == 0 && err == nil {
		err = io.EOF
	}
	return n, err
}

func (b *helperBody) Close() error {
	if b.left > 0 {
		b.p.abort()
		return nil
	}
	return b.p.finish()
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
