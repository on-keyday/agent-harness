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
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// ServeTools is `harness-agent tool-server`: it runs the calls it reads from in,
// one at a time, in the working directory it was started in, and returns when
// in ends. It is started inside the sandbox and enforces nothing: the
// container is the bound.
func ServeTools(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	var mu sync.Mutex
	cancels := map[int64]context.CancelFunc{}
	type job struct {
		req toolRequest
		ctx context.Context
	}
	jobs := make(chan job, 16)
	readErr := make(chan error, 1)
	go func() {
		defer close(jobs)
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 0, 64<<10), maxToolLine)
		for sc.Scan() {
			var req toolRequest
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				readErr <- fmt.Errorf("bad request line: %w", err)
				stop()
				return
			}
			if req.Cancel {
				mu.Lock()
				if c := cancels[req.ID]; c != nil {
					c()
				}
				mu.Unlock()
				continue
			}
			jctx, cancel := context.WithCancel(ctx)
			mu.Lock()
			cancels[req.ID] = cancel
			mu.Unlock()
			jobs <- job{req, jctx}
		}
		// The loop is gone or done: what still runs has nobody to answer.
		stop()
		readErr <- sc.Err()
	}()

	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for j := range jobs {
		rep := runTool(j.ctx, j.req)
		rep.ID = j.req.ID
		mu.Lock()
		cancels[j.req.ID]()
		delete(cancels, j.req.ID)
		mu.Unlock()
		if err := enc.Encode(rep); err != nil {
			return err
		}
	}
	return <-readErr
}

func runTool(ctx context.Context, req toolRequest) toolReply {
	fail := func(err error) toolReply { return toolReply{Content: err.Error(), IsError: true} }
	switch req.Tool {
	case toolDescribe:
		b, err := json.Marshal(describe())
		if err != nil {
			return fail(err)
		}
		return toolReply{Content: string(b)}
	case toolShell:
		var a shellArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(fmt.Errorf("arguments: %w", err))
		}
		return runShell(ctx, a)
	case toolRead:
		var a readArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(fmt.Errorf("arguments: %w", err))
		}
		rep, err := readFile(a)
		if err != nil {
			return fail(err)
		}
		return rep
	case toolWrite:
		var a writeArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(fmt.Errorf("arguments: %w", err))
		}
		if err := writeFile(a); err != nil {
			return fail(err)
		}
		return toolReply{Content: fmt.Sprintf("wrote %d bytes to %s", len(a.Content), a.Path)}
	case toolEdit:
		var a editArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return fail(fmt.Errorf("arguments: %w", err))
		}
		n, err := editFile(a)
		if err != nil {
			return fail(err)
		}
		return toolReply{Content: fmt.Sprintf("replaced %d occurrence(s) in %s", n, a.Path)}
	}
	return fail(fmt.Errorf("unknown tool %q", req.Tool))
}

// runShell runs one command in a process group of its own, with no input. What
// leaves the group (setsid) is not found by the kill and ends with the container.
func runShell(ctx context.Context, a shellArgs) toolReply {
	if strings.TrimSpace(a.Command) == "" {
		return toolReply{Content: "command is empty", IsError: true}
	}
	timeout := time.Duration(a.timeout()) * time.Second
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sh := "bash"
	if _, err := exec.LookPath(sh); err != nil {
		sh = "sh"
	}
	cmd := hostcmd.CommandContext(tctx, sh, "-c", a.Command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// A process the command left in the background can hold the output open;
	// the answer does not wait for it longer than this.
	cmd.WaitDelay = time.Second
	buf := &headTail{headCap: maxResultText / 4, tailCap: maxResultText * 3 / 4}
	cmd.Stdout, cmd.Stderr = buf, buf
	err := cmd.Run()

	rep := toolReply{}
	rep.Content, rep.Truncated = buf.text()
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			code = 128 + int(ws.Signal())
		}
		rep.ExitCode = &code
		rep.IsError = code != 0
	}
	note := ""
	switch {
	case ctx.Err() != nil:
		note = "interrupted: the command was killed"
	case tctx.Err() != nil:
		note = fmt.Sprintf("timed out after %s: the command and its process group were killed", timeout)
	case err != nil && cmd.ProcessState == nil:
		note = err.Error()
	}
	if note != "" {
		rep.IsError = true
		if rep.Content != "" && !strings.HasSuffix(rep.Content, "\n") {
			rep.Content += "\n"
		}
		rep.Content += "[" + note + "]"
	}
	return rep
}

// headTail keeps the first headCap and the last tailCap bytes written to it: a
// build's or a test run's verdict is at the end, its first error at the start.
type headTail struct {
	mu               sync.Mutex
	headCap, tailCap int
	head, tail       []byte
	total            int64
}

func (h *headTail) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(p)
	h.total += int64(n)
	if room := h.headCap - len(h.head); room > 0 {
		k := min(room, len(p))
		h.head = append(h.head, p[:k]...)
		p = p[k:]
	}
	if len(p) >= h.tailCap {
		p = p[len(p)-h.tailCap:]
		h.tail = h.tail[:0]
	}
	h.tail = append(h.tail, p...)
	if len(h.tail) > 2*h.tailCap {
		h.tail = append(h.tail[:0], h.tail[len(h.tail)-h.tailCap:]...)
	}
	return n, nil
}

func (h *headTail) text() (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tail := h.tail
	if len(tail) > h.tailCap {
		tail = tail[len(tail)-h.tailCap:]
	}
	cut := h.total - int64(len(h.head)) - int64(len(tail))
	if cut <= 0 {
		return strings.ToValidUTF8(string(h.head)+string(tail), "\uFFFD"), false
	}
	return fmt.Sprintf("%s\n%s%d bytes of output not shown ...]\n%s",
		strings.ToValidUTF8(string(h.head), "\uFFFD"), truncatedNoteStart, cut,
		strings.ToValidUTF8(string(tail), "\uFFFD")), true
}

// openRegular opens path for reading if it is a regular file. O_NONBLOCK so
// that a FIFO is refused instead of waited on.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	if path == "" {
		return nil, nil, errors.New("path is empty")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		what := "not a regular file"
		if st.IsDir() {
			what = "a directory; list it with shell"
		}
		err = fmt.Errorf("%s is %s", path, what)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, st, nil
}

func readFile(a readArgs) (toolReply, error) {
	f, st, err := openRegular(a.Path)
	if err != nil {
		return toolReply{}, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	head, _ := br.Peek(512)
	if imageType(head) != "" {
		if st.Size() > maxImageBytes {
			return toolReply{}, fmt.Errorf("%s is an image of %d bytes; the most is %d", a.Path, st.Size(), maxImageBytes)
		}
		b, err := io.ReadAll(io.LimitReader(br, maxImageBytes+1))
		if err != nil {
			return toolReply{}, err
		}
		if len(b) > maxImageBytes {
			return toolReply{}, fmt.Errorf("%s is an image larger than %d bytes", a.Path, maxImageBytes)
		}
		return toolReply{Content: fmt.Sprintf("%s: an image, %d bytes", a.Path, len(b)), Image: b}, nil
	}
	if bytes.IndexByte(head, 0) >= 0 || bytes.HasPrefix(head, []byte("%PDF-")) {
		return toolReply{}, fmt.Errorf("%s is a binary file (%d bytes); only text and images can be read", a.Path, st.Size())
	}

	first := max(a.Offset, 1)
	var out bytes.Buffer
	line, shown := 0, 0
	atLineStart := true
	for {
		// ReadSlice, not ReadString: a file that is one line of gigabytes
		// passes through in buffer-sized pieces.
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			if atLineStart {
				line++
				if line >= first {
					shown++
				}
			}
			atLineStart = chunk[len(chunk)-1] == '\n'
			if a.Limit > 0 && shown > a.Limit {
				fmt.Fprintf(&out, "%sline %d and on not shown; read again with offset %d ...]", truncatedNoteStart, line, line)
				return textReply(out.Bytes(), true), nil
			}
			if line >= first {
				if out.Len()+len(chunk) > maxResultText {
					fmt.Fprintf(&out, "\n%scut at %d bytes, in line %d; read again with offset %d, or a part of a long line with shell ...]",
						truncatedNoteStart, maxResultText, line, line)
					return textReply(out.Bytes(), true), nil
				}
				out.Write(chunk)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return toolReply{}, err
		}
	}
	if line < first && line > 0 {
		return toolReply{}, fmt.Errorf("%s has %d line(s); offset %d is past the end", a.Path, line, first)
	}
	return textReply(out.Bytes(), false), nil
}

func textReply(b []byte, truncated bool) toolReply {
	return toolReply{Content: strings.ToValidUTF8(string(b), "\uFFFD"), Truncated: truncated}
}

func writeFile(a writeArgs) error {
	if a.Path == "" {
		return errors.New("path is empty")
	}
	if st, err := os.Stat(a.Path); err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("%s exists and is not a regular file", a.Path)
	}
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(a.Path, []byte(a.Content), 0o644)
}

// maxEditFile bounds what edit loads whole.
const maxEditFile = 32 << 20

func editFile(a editArgs) (int, error) {
	if a.OldText == "" {
		return 0, errors.New("old_text is empty; use write for a new file")
	}
	if a.OldText == a.NewText {
		return 0, errors.New("old_text and new_text are the same")
	}
	f, st, err := openRegular(a.Path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if st.Size() > maxEditFile {
		return 0, fmt.Errorf("%s is %d bytes; edit takes at most %d", a.Path, st.Size(), maxEditFile)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxEditFile+1))
	if err != nil {
		return 0, err
	}
	n := strings.Count(string(b), a.OldText)
	switch {
	case n == 0:
		return 0, fmt.Errorf("old_text is not in %s", a.Path)
	case n > 1 && !a.ReplaceAll:
		return 0, fmt.Errorf("old_text is in %s %d times; give more of the text around it, or set replace_all", a.Path, n)
	}
	// In place: the mode, the owner and a link stay what they were.
	return n, os.WriteFile(a.Path, []byte(strings.ReplaceAll(string(b), a.OldText, a.NewText)), st.Mode().Perm())
}

func describe() description {
	d := description{Network: netOpen}
	switch {
	case os.Getenv("SANDBOX_NO_NETWORK") != "":
		d.Network = netNone
	case os.Getenv("SANDBOX_HARNESS_ONLY") != "":
		d.Network = netHarness
	case os.Getenv("SANDBOX_FIREWALL_PROXY") != "":
		d.Network = netProxy
	case os.Getenv("SANDBOX_FIREWALL") != "":
		d.Network = netIP
	}
	_, err := exec.LookPath("harness-cli")
	d.HarnessCLI = err == nil
	d.Skills = listSkills(".")
	return d
}

// listSkills names the skills of the tree at root: .agents/skills, or where
// there is none .claude/skills. A skill whose name or description cannot be read is
// listed by its directory's name all the same: none is left out silently.
func listSkills(root string) []skill {
	for _, dir := range []string{".agents/skills", ".claude/skills"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			continue
		}
		var out []skill
		for _, e := range entries {
			path := filepath.Join(dir, e.Name(), "SKILL.md")
			f, _, err := openRegular(filepath.Join(root, path))
			if err != nil {
				continue
			}
			b, _ := io.ReadAll(io.LimitReader(f, 16<<10))
			f.Close()
			s := parseSkill(string(b))
			if s.Name == "" {
				s.Name = e.Name()
			}
			s.Name, s.Description, s.Path = clip(s.Name, maxSkillNameLen), clip(s.Description, maxSkillDescLen), path
			out = append(out, s)
		}
		if len(out) == 0 {
			continue
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
		return out
	}
	return nil
}

// parseSkill reads name and description out of a SKILL.md's frontmatter: plain
// or quoted scalars, and the folded and literal blocks YAML writes a long
// description in.
func parseSkill(text string) skill {
	var s skill
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return s
	}
	for i := 1; i < len(lines) && strings.TrimSpace(lines[i]) != "---"; i++ {
		key, val, ok := strings.Cut(lines[i], ":")
		if !ok || (key != "name" && key != "description") {
			continue
		}
		val = strings.TrimSpace(val)
		if strings.HasPrefix(val, ">") || strings.HasPrefix(val, "|") {
			val = ""
		}
		for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
			i++
			val = strings.TrimSpace(val + " " + strings.TrimSpace(lines[i]))
		}
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		if key == "name" {
			s.Name = val
		} else {
			s.Description = val
		}
	}
	return s
}

// clip cuts s to at most n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
