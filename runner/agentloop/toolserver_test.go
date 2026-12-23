//go:build linux

package agentloop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// call runs one tool as the server does, from its JSON arguments.
func call(t *testing.T, tool string, args any) toolReply {
	t.Helper()
	b, err := json.Marshal(args)
	must(t, err)
	return runTool(context.Background(), toolRequest{ID: 1, Tool: tool, Args: b})
}

func wantErr(t *testing.T, rep toolReply, part string) {
	t.Helper()
	if !rep.IsError || !strings.Contains(rep.Content, part) {
		t.Errorf("reply = %+v, want an error with %q", rep, part)
	}
}

func TestReadTool(t *testing.T) {
	t.Chdir(t.TempDir())
	must(t, os.WriteFile("f", []byte("one\ntwo\nthree\nfour"), 0o644))
	for _, c := range []struct {
		args      obj
		want      string
		truncated bool
	}{
		{obj{"path": "f"}, "one\ntwo\nthree\nfour", false},
		{obj{"path": "f", "offset": 2, "limit": 2}, "two\nthree\n" + truncatedNoteStart, true},
		{obj{"path": "f", "offset": 3, "limit": 2}, "three\nfour", false},
	} {
		rep := call(t, toolRead, c.args)
		if rep.IsError || rep.Truncated != c.truncated || !strings.HasPrefix(rep.Content, c.want) || (!c.truncated && rep.Content != c.want) {
			t.Errorf("read %v = %+v", c.args, rep)
		}
	}
	wantErr(t, call(t, toolRead, obj{"path": "f", "offset": 9}), "past the end")
	wantErr(t, call(t, toolRead, obj{"path": "absent"}), "no such file")
	wantErr(t, call(t, toolRead, obj{"path": "."}), "a directory")
	wantErr(t, call(t, toolRead, obj{"path": ""}), "empty")

	// Over the cap: cut, and the reply says so and where to go on.
	must(t, os.WriteFile("big", bytes.Repeat([]byte("0123456789abcde\n"), 10000), 0o644))
	rep := call(t, toolRead, obj{"path": "big"})
	if !rep.Truncated || len(rep.Content) > maxResultText+300 || !strings.Contains(rep.Content, "offset 4097") {
		t.Errorf("big: %d bytes, truncated %v, end %q", len(rep.Content), rep.Truncated, rep.Content[len(rep.Content)-150:])
	}
	must(t, os.WriteFile("line", bytes.Repeat([]byte("x"), 1<<20), 0o644))
	if rep := call(t, toolRead, obj{"path": "line"}); !rep.Truncated || len(rep.Content) > maxResultText+300 {
		t.Errorf("one long line: %d bytes, truncated %v", len(rep.Content), rep.Truncated)
	}

	// Told apart by content: an image comes back as bytes, a PDF (which a
	// provider would parse on its side) and other binaries not at all.
	png := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0)
	must(t, os.WriteFile("pic.txt", png, 0o644))
	if rep := call(t, toolRead, obj{"path": "pic.txt"}); rep.IsError || !bytes.Equal(rep.Image, png) {
		t.Errorf("image = %+v", rep)
	}
	must(t, os.WriteFile("doc.png", []byte("%PDF-1.7 text"), 0o644))
	wantErr(t, call(t, toolRead, obj{"path": "doc.png"}), "binary")
	must(t, os.WriteFile("bin", []byte("a\x00b"), 0o644))
	wantErr(t, call(t, toolRead, obj{"path": "bin"}), "binary")
	must(t, os.WriteFile("huge.png", append(png, make([]byte, maxImageBytes)...), 0o644))
	wantErr(t, call(t, toolRead, obj{"path": "huge.png"}), "the most is")
}

// A FIFO nobody writes to is refused, not waited on, by every file tool.
func TestFIFOIsRefused(t *testing.T) {
	t.Chdir(t.TempDir())
	must(t, syscall.Mkfifo("p", 0o644))
	done := make(chan struct{})
	go func() {
		defer close(done)
		wantErr(t, call(t, toolRead, obj{"path": "p"}), "not a regular file")
		wantErr(t, call(t, toolWrite, obj{"path": "p", "content": "x"}), "not a regular file")
		wantErr(t, call(t, toolEdit, obj{"path": "p", "old_text": "a", "new_text": "b"}), "not a regular file")
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a file tool waits on a FIFO")
	}
}

func TestWriteAndEditTools(t *testing.T) {
	t.Chdir(t.TempDir())
	if rep := call(t, toolWrite, obj{"path": "d/e/f", "content": "a b a"}); rep.IsError {
		t.Fatal(rep.Content)
	}
	content := func() string { b, _ := os.ReadFile("d/e/f"); return string(b) }
	wantErr(t, call(t, toolEdit, obj{"path": "d/e/f", "old_text": "a", "new_text": "c"}), "2 times")
	wantErr(t, call(t, toolEdit, obj{"path": "d/e/f", "old_text": "zz", "new_text": "c"}), "not in")
	wantErr(t, call(t, toolEdit, obj{"path": "d/e/f", "old_text": "", "new_text": "c"}), "empty")
	wantErr(t, call(t, toolEdit, obj{"path": "d/e/f", "old_text": "b", "new_text": "b"}), "the same")
	wantErr(t, call(t, toolEdit, obj{"path": "none", "old_text": "b", "new_text": "c"}), "no such file")
	if content() != "a b a" {
		t.Errorf("a refused edit wrote %q", content())
	}
	must(t, os.Chmod("d/e/f", 0o755))
	if rep := call(t, toolEdit, obj{"path": "d/e/f", "old_text": "b", "new_text": "$1"}); rep.IsError || content() != "a $1 a" {
		t.Errorf("edit = %+v, file %q", rep, content())
	}
	if rep := call(t, toolEdit, obj{"path": "d/e/f", "old_text": "a", "new_text": "c", "replace_all": true}); rep.IsError || content() != "c $1 c" {
		t.Errorf("replace_all = %+v, file %q", rep, content())
	}
	if st, _ := os.Stat("d/e/f"); st.Mode().Perm() != 0o755 {
		t.Errorf("mode after edit = %v", st.Mode())
	}
	wantErr(t, call(t, "nonesuch", obj{}), "unknown tool")
	wantErr(t, runTool(context.Background(), toolRequest{Tool: toolWrite, Args: json.RawMessage(`{"path":1}`)}), "arguments")
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestShellTool(t *testing.T) {
	t.Chdir(t.TempDir())
	rep := call(t, toolShell, obj{"command": "echo out; echo err >&2; exit 3"})
	if rep.ExitCode == nil || *rep.ExitCode != 3 || !rep.IsError || rep.Content != "out\nerr\n" {
		t.Errorf("exit 3: %+v", rep)
	}
	if rep := call(t, toolShell, obj{"command": "cat; pwd"}); rep.IsError || *rep.ExitCode != 0 {
		t.Errorf("a command reading its input: %+v", rep)
	}
	wantErr(t, call(t, toolShell, obj{"command": "  "}), "empty")

	// The start and the end are kept, and what is between is counted.
	rep = call(t, toolShell, obj{"command": "echo first; head -c 300000 /dev/zero | tr '\\0' x; echo last"})
	if !rep.Truncated || !strings.HasPrefix(rep.Content, "first\n") || !strings.HasSuffix(rep.Content, "last\n") ||
		!strings.Contains(rep.Content, fmt.Sprintf("%d bytes of output not shown", 300011-maxResultText)) || len(rep.Content) > maxResultText+200 {
		t.Errorf("long output: %d bytes, truncated %v", len(rep.Content), rep.Truncated)
	}
}

// A timeout and an interrupt end the command and what it started.
func TestShellKillsTheGroup(t *testing.T) {
	for _, c := range []struct {
		name string
		args shellArgs
		stop time.Duration
		note string
	}{
		{"timeout", shellArgs{TimeoutSec: 1}, 0, "timed out"},
		{"interrupt", shellArgs{}, 500 * time.Millisecond, "interrupted"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.stop > 0 {
				time.AfterFunc(c.stop, cancel)
			}
			c.args.Command = "sleep 60 & echo $! > pid; echo before; wait"
			start := time.Now()
			rep := runShell(ctx, c.args)
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("took %v", d)
			}
			wantErr(t, rep, c.note)
			if !strings.HasPrefix(rep.Content, "before\n") {
				t.Errorf("output lost: %q", rep.Content)
			}
			b, err := os.ReadFile("pid")
			must(t, err)
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			must(t, err)
			for i := 0; alive(pid) && i < 50; i++ {
				time.Sleep(20 * time.Millisecond)
			}
			if st, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil && !strings.Contains(string(st), ") Z ") {
				t.Errorf("the command's child %d still runs: %s", pid, st)
			}
		})
	}
}

func TestListSkills(t *testing.T) {
	root := t.TempDir()
	put := func(path, text string) {
		p := filepath.Join(root, path)
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, []byte(text), 0o644))
	}
	if got := listSkills(root); got != nil {
		t.Errorf("no skills: %+v", got)
	}
	put(".claude/skills/c/SKILL.md", "---\nname: c\ndescription: from claude\n---\n")
	if got := listSkills(root); len(got) != 1 || got[0] != (skill{Name: "c", Description: "from claude", Path: ".claude/skills/c/SKILL.md"}) {
		t.Errorf(".claude alone: %+v", got)
	}
	put(".agents/skills/b/SKILL.md", "---\nname: \"bee\"\ndescription: >\n  folded\n  text: here\nother: x\n---\nbody\ndescription: not this\n")
	put(".agents/skills/a/SKILL.md", "no frontmatter")
	must(t, os.MkdirAll(filepath.Join(root, ".agents/skills/empty"), 0o755))
	must(t, os.MkdirAll(filepath.Join(root, ".agents/skills/fifo"), 0o755))
	must(t, syscall.Mkfifo(filepath.Join(root, ".agents/skills/fifo/SKILL.md"), 0o644))
	got := listSkills(root)
	want := []skill{{Name: "a", Path: ".agents/skills/a/SKILL.md"}, {Name: "bee", Description: "folded text: here", Path: ".agents/skills/b/SKILL.md"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf(".agents first: %+v", got)
	}
}

func TestDescribeNetwork(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, c := range []struct{ env, want string }{
		{"", netOpen}, {"SANDBOX_NO_NETWORK", netNone}, {"SANDBOX_HARNESS_ONLY", netHarness}, {"SANDBOX_FIREWALL_PROXY", netProxy}, {"SANDBOX_FIREWALL", netIP},
	} {
		t.Run(c.want, func(t *testing.T) {
			for _, k := range []string{"SANDBOX_NO_NETWORK", "SANDBOX_HARNESS_ONLY", "SANDBOX_FIREWALL_PROXY", "SANDBOX_FIREWALL"} {
				t.Setenv(k, "")
			}
			if c.env != "" {
				t.Setenv(c.env, "1")
			}
			if d := describe(); string(d.Network) != c.want {
				t.Errorf("network = %q", d.Network)
			}
		})
	}
}
