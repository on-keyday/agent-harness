package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// ackWithin reads the runner's ack, failing instead of hanging when the
// handler never writes one — the failure these tests guard against is a
// handler blocked in open(2).
func ackWithin(t *testing.T, st trsf.BidirectionalStream, d time.Duration) *protocol.FileTransferAck {
	t.Helper()
	type res struct {
		body []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		body := make([]byte, protocol.FileTransferAckSize)
		_, err := io.ReadFull(st, body)
		ch <- res{body, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("read ack body: %v", r.err)
		}
		ack := &protocol.FileTransferAck{}
		if _, err := ack.Decode(r.body); err != nil {
			t.Fatalf("decode ack: %v", err)
		}
		return ack
	case <-time.After(d):
		t.Fatalf("no ack within %v: the handler is blocked", d)
		return nil
	}
}

// runKindCase sends one pull or push of rel and returns the ack. A push
// carries a body, so that a handler which wrongly opened the leaf has
// something to write. The body is sent from its own goroutine: memBidi is a
// synchronous pipe, and a handler that refuses without reading blocks on its
// ack until the client reads it (same reason as pushTar).
func runKindCase(t *testing.T, tmp, rel string, dir protocol.FileTransferDirection, force bool) *protocol.FileTransferAck {
	t.Helper()
	taskIDHex := "00000000000000000000000000000050"
	sess, clientEnd := newFileSession(t, tmp, taskIDHex)
	req := pushReq(t, taskIDHex, rel, dir, false)
	req.SetForce(force)
	go sess.handleOpenFileTransfer(context.Background(), req)
	go func() {
		if dir == protocol.FileTransferDirection_Push {
			_ = clientEnd.AppendData(false, []byte("payload"))
		}
		_ = clientEnd.AppendData(true)
	}()
	return ackWithin(t, clientEnd, 5*time.Second)
}

// A single-file pull or push naming a directory is refused as is_directory.
// Before: pull acked the inode's size, then sent 0 bytes (EISDIR swallowed),
// which the client reported as a short read; push --force acked io_error.
func TestHandleOpenFileTransfer_PullPushDirectory(t *testing.T) {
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
			sub := filepath.Join(tmp, "subdir")
			if err := os.Mkdir(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sub, "keep.txt"), []byte("k"), 0o644); err != nil {
				t.Fatal(err)
			}
			ack := runKindCase(t, tmp, "subdir", tc.dir, tc.force)
			if ack.Status != protocol.FileTransferStatus_IsDirectory {
				t.Fatalf("ack status = %v want is_directory", ack.Status)
			}
			if ack.ActualSize != 0 || ack.TotalSize != 0 {
				t.Errorf("ack sizes = %d/%d want 0/0", ack.ActualSize, ack.TotalSize)
			}
			if got, err := os.ReadFile(filepath.Join(sub, "keep.txt")); err != nil || string(got) != "k" {
				t.Errorf("directory contents disturbed: %q, %v", got, err)
			}
		})
	}
}

// pull of "." names the worktree root, which the dispatcher allows for pull;
// it is a directory like any other.
func TestHandleOpenFileTransfer_PullWorktreeRootIsDirectory(t *testing.T) {
	ack := runKindCase(t, t.TempDir(), ".", protocol.FileTransferDirection_Pull, false)
	if ack.Status != protocol.FileTransferStatus_IsDirectory {
		t.Fatalf("ack status = %v want is_directory", ack.Status)
	}
}
