package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A direction that removes or replaces its leaf, pointed at the worktree root
// by any spelling that cleans to it, is refused and leaves the tree intact.
// Run as a --no-worktree task, where the root is the repository itself.
func TestHandleOpenFileTransfer_RootIsNeverRemoved(t *testing.T) {
	const taskIDHex = "00000000000000000000000000000050"
	dirs := []protocol.FileTransferDirection{
		protocol.FileTransferDirection_Push,
		protocol.FileTransferDirection_Delete,
		protocol.FileTransferDirection_DirPush,
		protocol.FileTransferDirection_DirDelete,
	}
	for _, dir := range dirs {
		for _, rel := range []string{".", "./", "sub/.."} {
			t.Run(dir.String()+"/"+rel, func(t *testing.T) {
				tmp := t.TempDir()
				if err := os.MkdirAll(filepath.Join(tmp, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(tmp, "keep.txt"), []byte("k"), 0o644); err != nil {
					t.Fatal(err)
				}
				sess, clientEnd := newFileSession(t, tmp, taskIDHex)
				req := pushReq(t, taskIDHex, rel, dir, true)
				req.SetForce(true)
				go sess.handleOpenFileTransfer(context.Background(), req)
				_ = clientEnd.AppendData(true)
				if ack := readAck(t, clientEnd); ack.Status != protocol.FileTransferStatus_PathInvalid {
					t.Fatalf("ack = %v want path_invalid", ack.Status)
				}
				for _, p := range []string{".git", "keep.txt"} {
					if _, err := os.Lstat(filepath.Join(tmp, p)); err != nil {
						t.Errorf("%s gone after refused %v: %v", p, dir, err)
					}
				}
			})
		}
	}
}

// The root is still a valid target for the directions that only read it.
func TestHandleOpenFileTransfer_DirPullOfRootStillAllowed(t *testing.T) {
	const taskIDHex = "00000000000000000000000000000051"
	tmp := t.TempDir()
	sess, clientEnd := newFileSession(t, tmp, taskIDHex)
	go sess.handleOpenFileTransfer(context.Background(), pushReq(t, taskIDHex, ".", protocol.FileTransferDirection_DirPull, false))
	_ = clientEnd.AppendData(true)
	if ack := readAck(t, clientEnd); ack.Status != protocol.FileTransferStatus_Ok {
		t.Fatalf("ack = %v want ok", ack.Status)
	}
	// Read the archive to its end: until then the transfer holds tmp open, and
	// on Windows the test's cleanup cannot remove it.
	if _, err := io.Copy(io.Discard, clientEnd); err != nil {
		t.Fatal(err)
	}
}

// dir_push onto the staging root would RemoveAll (force) or rename into
// itself (no force) the tree being pushed.
func TestHandleOpenFileTransfer_DirPushOntoStagingRootRefused(t *testing.T) {
	const taskIDHex = "00000000000000000000000000000052"
	for _, force := range []bool{false, true} {
		tmp := t.TempDir()
		sess, clientEnd := newFileSession(t, tmp, taskIDHex)
		req := pushReq(t, taskIDHex, stagingRoot, protocol.FileTransferDirection_DirPush, false)
		req.SetForce(force)
		go sess.handleOpenFileTransfer(context.Background(), req)
		pushTar(t, clientEnd, map[string][]byte{"a.txt": []byte("A")})
		if ack := readAck(t, clientEnd); ack.Status != protocol.FileTransferStatus_PathInvalid {
			t.Fatalf("force=%v: ack = %v want path_invalid", force, ack.Status)
		}
	}
}

// The staging root does not outlive a dir_push, whether it succeeded or failed,
// and is already gone when the client reads the ack.
func TestHandleOpenFileTransfer_DirPushLeavesNoStagingRoot(t *testing.T) {
	const taskIDHex = "00000000000000000000000000000053"
	cases := []struct {
		name    string
		entries map[string][]byte
		want    protocol.FileTransferStatus
	}{
		{"ok", map[string][]byte{"a.txt": []byte("A")}, protocol.FileTransferStatus_Ok},
		{"bad-entry", map[string][]byte{"../escape.txt": []byte("X")}, protocol.FileTransferStatus_PathInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			sess, clientEnd := newFileSession(t, tmp, taskIDHex)
			go sess.handleOpenFileTransfer(context.Background(), pushReq(t, taskIDHex, "incoming", protocol.FileTransferDirection_DirPush, false))
			pushTar(t, clientEnd, tc.entries)
			if ack := readAck(t, clientEnd); ack.Status != tc.want {
				t.Fatalf("ack = %v want %v", ack.Status, tc.want)
			}
			if _, err := os.Lstat(filepath.Join(tmp, stagingRoot)); !os.IsNotExist(err) {
				t.Fatalf("%s still present after ack: lstat err=%v", stagingRoot, err)
			}
		})
	}
}

// A staging root holding another transfer's dir is left for that transfer.
func TestHandleOpenFileTransfer_DirPushKeepsBusyStagingRoot(t *testing.T) {
	const taskIDHex = "00000000000000000000000000000054"
	tmp := t.TempDir()
	other := filepath.Join(tmp, stagingRoot, "inflight")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	sess, clientEnd := newFileSession(t, tmp, taskIDHex)
	go sess.handleOpenFileTransfer(context.Background(), pushReq(t, taskIDHex, "incoming", protocol.FileTransferDirection_DirPush, false))
	pushTar(t, clientEnd, map[string][]byte{"a.txt": []byte("A")})
	if ack := readAck(t, clientEnd); ack.Status != protocol.FileTransferStatus_Ok {
		t.Fatalf("ack = %v want ok", ack.Status)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("in-flight staging dir removed: %v", err)
	}
}
