//go:build unix

package runner

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A FIFO in the worktree is refused before open(2). Before: pull blocked in
// open(O_RDONLY) and push --force in open(O_WRONLY|O_TRUNC), each waiting for
// a peer that never comes, so the handler goroutine outlived its client.
// ackWithin turns that hang into a failure.
func TestHandleOpenFileTransfer_PullPushFIFO(t *testing.T) {
	cases := []struct {
		name  string
		dir   protocol.FileTransferDirection
		force bool
	}{
		{"pull", protocol.FileTransferDirection_Pull, false},
		{"push", protocol.FileTransferDirection_Push, false},
		{"push --force", protocol.FileTransferDirection_Push, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			fifo := filepath.Join(tmp, "myfifo")
			if err := syscall.Mkfifo(fifo, 0o644); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
			ack := runKindCase(t, tmp, "myfifo", tc.dir, tc.force)
			if ack.Status != protocol.FileTransferStatus_UnsupportedFileType {
				t.Fatalf("ack status = %v want unsupported_file_type", ack.Status)
			}
			fi, err := os.Lstat(fifo)
			if err != nil || fi.Mode().Type() != os.ModeNamedPipe {
				t.Errorf("fifo replaced or removed: %v, %v", fi, err)
			}
		})
	}
}
