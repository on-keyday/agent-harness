//go:build unix

package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// A reader that stops early (the client went away) does not leave the helper
// running: Close ends it.
func TestTranscriptHelperBodyCloseEndsTheHelper(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	helper := fakeHelper(t, "echo $$ > '"+pidFile+"'\n"+
		`printf '{"v":1,"status":"ok","size":1000000000}\n'`+"\nexec cat /dev/zero\n")
	resp, body, err := askTranscriptHelper(context.Background(), helper, nil, transcriptproto.Request{Op: transcriptproto.OpGet})
	if err != nil || resp.Size != 1e9 {
		t.Fatalf("resp %+v err %v", resp, err)
	}
	if _, err := io.ReadFull(body, make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { body.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(transcriptHelperExitGrace + 5*time.Second):
		t.Fatal("Close did not return")
	}
	b, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid == 0 {
		t.Fatalf("pid file %q", b)
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("helper %d still running after Close", pid)
	}
}
