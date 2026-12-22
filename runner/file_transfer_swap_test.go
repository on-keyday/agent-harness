package runner

import (
	"archive/tar"
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// swapCase is one file-transfer request run twice against the same layout:
// once as is (the positive control), and once with the worktree's directory
// "d" replaced by a symlink to a directory outside the worktree AFTER the
// handler's symlink check passed and BEFORE it touches the filesystem. The
// agent of the task owns its worktree, so it can make that swap at any time.
type swapCase struct {
	name    string
	rel     string
	dir     protocol.FileTransferDirection
	force   bool
	parents bool
	body    []byte            // push payload
	tar     map[string][]byte // dir_push payload
	// control checks the unswapped run; swapped the run through the symlink.
	control func(t *testing.T, ack *protocol.FileTransferAck, rest []byte, wt string)
	swapped func(t *testing.T, ack *protocol.FileTransferAck, rest []byte, outside string)
}

const (
	swapInside = "inside"
	swapSecret = "secret-outside-the-worktree"
)

// swapLayout builds the same tree under root: d/f.txt, d/sub/g.txt and the
// empty d/e. The worktree's copy holds swapInside, the outside copy
// swapSecret, so whatever a request returns or changes says which it reached.
func swapLayout(t *testing.T, root, content string) {
	t.Helper()
	for _, d := range []string{"sub", "e"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"f.txt", filepath.Join("sub", "g.txt")} {
		if err := os.WriteFile(filepath.Join(root, f), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mustAbsent(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Errorf("%s exists outside the worktree (lstat err=%v)", p, err)
	}
}

func mustContent(t *testing.T, p, want string) {
	t.Helper()
	got, err := os.ReadFile(p)
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v; want %q", p, got, err, want)
	}
}

func mustOk(t *testing.T, ack *protocol.FileTransferAck) {
	t.Helper()
	if ack.Status != protocol.FileTransferStatus_Ok {
		t.Fatalf("ack = %v want ok", ack.Status)
	}
}

func mustNotOk(t *testing.T, ack *protocol.FileTransferAck) {
	t.Helper()
	if ack.Status == protocol.FileTransferStatus_Ok {
		t.Errorf("ack = ok through a symlink leaving the worktree")
	}
}

func mustNotLeak(t *testing.T, rest []byte) {
	t.Helper()
	if bytes.Contains(rest, []byte(swapSecret)) {
		t.Errorf("body carries a file from outside the worktree: %q", rest)
	}
}

func swapCases() []swapCase {
	return []swapCase{
		{
			name: "pull", rel: "d/f.txt", dir: protocol.FileTransferDirection_Pull,
			control: func(t *testing.T, ack *protocol.FileTransferAck, rest []byte, wt string) {
				mustOk(t, ack)
				if string(rest) != swapInside {
					t.Errorf("body = %q want %q", rest, swapInside)
				}
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, rest []byte, out string) {
				mustNotOk(t, ack)
				mustNotLeak(t, rest)
			},
		},
		{
			name: "push", rel: "d/new.txt", dir: protocol.FileTransferDirection_Push, body: []byte("data"),
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				mustContent(t, filepath.Join(wt, "d", "new.txt"), "data")
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustAbsent(t, filepath.Join(out, "new.txt"))
			},
		},
		{
			name: "push-force", rel: "d/f.txt", dir: protocol.FileTransferDirection_Push, force: true, body: []byte("data"),
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				mustContent(t, filepath.Join(wt, "d", "f.txt"), "data")
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustContent(t, filepath.Join(out, "f.txt"), swapSecret)
			},
		},
		{
			name: "push-parents", rel: "d/p/new.txt", dir: protocol.FileTransferDirection_Push, parents: true, body: []byte("data"),
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				mustContent(t, filepath.Join(wt, "d", "p", "new.txt"), "data")
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustAbsent(t, filepath.Join(out, "p"))
			},
		},
		{
			name: "mkdir", rel: "d/m", dir: protocol.FileTransferDirection_Mkdir,
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				if fi, err := os.Lstat(filepath.Join(wt, "d", "m")); err != nil || !fi.IsDir() {
					t.Errorf("d/m not made: %v", err)
				}
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustAbsent(t, filepath.Join(out, "m"))
			},
		},
		{
			name: "mkdir-parents", rel: "d/m/n", dir: protocol.FileTransferDirection_Mkdir, parents: true,
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				if fi, err := os.Lstat(filepath.Join(wt, "d", "m", "n")); err != nil || !fi.IsDir() {
					t.Errorf("d/m/n not made: %v", err)
				}
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustAbsent(t, filepath.Join(out, "m"))
			},
		},
		{
			name: "delete", rel: "d/f.txt", dir: protocol.FileTransferDirection_Delete,
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				if _, err := os.Lstat(filepath.Join(wt, "d", "f.txt")); !os.IsNotExist(err) {
					t.Errorf("d/f.txt not deleted: %v", err)
				}
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustContent(t, filepath.Join(out, "f.txt"), swapSecret)
			},
		},
		{
			name: "dir-delete", rel: "d/e", dir: protocol.FileTransferDirection_DirDelete,
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				if _, err := os.Lstat(filepath.Join(wt, "d", "e")); !os.IsNotExist(err) {
					t.Errorf("d/e not deleted: %v", err)
				}
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				if _, err := os.Lstat(filepath.Join(out, "e")); err != nil {
					t.Errorf("outside e removed: %v", err)
				}
			},
		},
		{
			name: "dir-delete-force", rel: "d/sub", dir: protocol.FileTransferDirection_DirDelete, force: true,
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				if _, err := os.Lstat(filepath.Join(wt, "d", "sub")); !os.IsNotExist(err) {
					t.Errorf("d/sub not deleted: %v", err)
				}
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustContent(t, filepath.Join(out, "sub", "g.txt"), swapSecret)
			},
		},
		{
			name: "dir-push", rel: "d/t", dir: protocol.FileTransferDirection_DirPush,
			tar: map[string][]byte{"x.txt": []byte("data")},
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				mustContent(t, filepath.Join(wt, "d", "t", "x.txt"), "data")
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustAbsent(t, filepath.Join(out, "t"))
			},
		},
		{
			name: "dir-push-force", rel: "d/sub", dir: protocol.FileTransferDirection_DirPush, force: true,
			tar: map[string][]byte{"x.txt": []byte("data")},
			control: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, wt string) {
				mustOk(t, ack)
				mustContent(t, filepath.Join(wt, "d", "sub", "x.txt"), "data")
				mustAbsent(t, filepath.Join(wt, "d", "sub", "g.txt"))
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, _ []byte, out string) {
				mustNotOk(t, ack)
				mustContent(t, filepath.Join(out, "sub", "g.txt"), swapSecret)
				mustAbsent(t, filepath.Join(out, "sub", "x.txt"))
			},
		},
		{
			name: "dir-pull", rel: "d", dir: protocol.FileTransferDirection_DirPull,
			control: func(t *testing.T, ack *protocol.FileTransferAck, rest []byte, wt string) {
				mustOk(t, ack)
				files := untar(t, rest)
				if string(files["f.txt"]) != swapInside || string(files["sub/g.txt"]) != swapInside {
					t.Errorf("tar = %v want f.txt and sub/g.txt", files)
				}
			},
			swapped: func(t *testing.T, ack *protocol.FileTransferAck, rest []byte, out string) {
				mustNotOk(t, ack)
				mustNotLeak(t, rest)
			},
		},
	}
}

func untar(t *testing.T, body []byte) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	tr := tar.NewReader(bytes.NewReader(body))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		if hdr.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(tr)
			files[hdr.Name] = b
		}
	}
}

// swapSetup makes a worktree and an outside directory with the same layout,
// and returns the hook that replaces the worktree's d with a symlink to the
// outside one: an absolute target, or with relative set a "../.." one, which
// os.Root resolves by a different branch. It skips where symlinks cannot be
// made.
func swapSetup(t *testing.T, relative bool) (wt, outside string, swap func()) {
	t.Helper()
	wt, outside = filepath.ToSlash(t.TempDir()), t.TempDir()
	swapLayout(t, filepath.Join(wt, "d"), swapInside)
	swapLayout(t, outside, swapSecret)
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Symlink(outside, probe); err != nil {
		t.Skipf("symlink create failed: %v", err)
	}
	target := outside
	if relative {
		var err error
		if target, err = filepath.Rel(wt, outside); err != nil {
			t.Fatal(err)
		}
	}
	return wt, outside, func() {
		d := filepath.Join(wt, "d")
		if err := os.RemoveAll(d); err != nil {
			t.Errorf("swap: %v", err)
		}
		if err := os.Symlink(target, d); err != nil {
			t.Errorf("swap: %v", err)
		}
	}
}

var swapModes = []string{"control", "swapped", "swapped-relative"}

// A directory on the path swapped for a symlink after the handler's symlink
// check is not followed out of the worktree, by any direction; unswapped,
// every direction still does its work.
func TestHandleOpenFileTransfer_SwapAfterCheckStaysInWorktree(t *testing.T) {
	const taskIDHex = "00000000000000000000000000000060"
	for _, c := range swapCases() {
		for _, mode := range swapModes {
			swapped := mode != "control"
			t.Run(c.name+"/"+mode, func(t *testing.T) {
				wt, outside, swap := swapSetup(t, mode == "swapped-relative")
				sess, clientEnd := newFileSession(t, wt, taskIDHex)
				hooked := false
				if swapped {
					sess.testHookAfterPathCheck = func() { hooked = true; swap() }
				}
				req := pushReq(t, taskIDHex, c.rel, c.dir, c.parents)
				req.SetForce(c.force)
				done := make(chan struct{})
				go func() {
					defer close(done)
					sess.handleOpenFileTransfer(context.Background(), req)
				}()
				switch {
				case c.tar != nil:
					pushTar(t, clientEnd, c.tar)
				default:
					go func() {
						_ = clientEnd.AppendData(false, c.body)
						_ = clientEnd.AppendData(true)
					}()
				}
				ack := ackWithin(t, clientEnd, 5*time.Second)
				rest := readRestWithin(t, clientEnd, 5*time.Second)
				<-done
				if swapped && !hooked {
					t.Fatal("the hook did not run: the request was refused before the swap")
				}
				if swapped {
					c.swapped(t, ack, rest, outside)
				} else {
					c.control(t, ack, rest, wt)
				}
			})
		}
	}
}

// The same for ls: the listing of a directory swapped after the check is not
// the outside directory's.
func TestHandleListFiles_SwapAfterCheckStaysInWorktree(t *testing.T) {
	const taskIDHex = "00000000000000000000000000000061"
	for _, mode := range swapModes {
		swapped := mode != "control"
		t.Run(mode, func(t *testing.T) {
			wt, _, swap := swapSetup(t, mode == "swapped-relative")
			sess, clientEnd := newFileSession(t, wt, taskIDHex)
			hooked := false
			if swapped {
				sess.testHookAfterPathCheck = func() { hooked = true; swap() }
			}
			req := &protocol.RunnerListFilesRequest{TaskId: mustParseTaskID(t, taskIDHex), StreamId: 1}
			req.SetRelPath([]byte("d"))
			go sess.handleListFiles(context.Background(), req)
			body := readRestWithin(t, clientEnd, 5*time.Second)
			listing := &protocol.FileListing{}
			if _, err := listing.Decode(body); err != nil {
				t.Fatalf("decode listing: %v", err)
			}
			var names []string
			for _, e := range listing.Entries {
				names = append(names, string(e.Name))
			}
			if swapped {
				if !hooked {
					t.Fatal("the hook did not run: the request was refused before the swap")
				}
				if len(names) != 0 {
					t.Errorf("listing through the swapped symlink = %v want none", names)
				}
				return
			}
			if strings.Join(names, ",") != "e,f.txt,sub" {
				t.Errorf("listing = %v want [e f.txt sub]", names)
			}
		})
	}
}

// readRestWithin reads the stream to its end, failing the test rather than
// hanging if the handler never closes it.
func readRestWithin(t *testing.T, st trsf.BidirectionalStream, d time.Duration) []byte {
	t.Helper()
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		b, err := io.ReadAll(streamReader(st))
		ch <- res{b, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("read rest: %v", r.err)
		}
		return r.b
	case <-time.After(d):
		t.Fatal("stream not closed")
		return nil
	}
}

// The swap tests above reach only the first filesystem call of each handler:
// it fails through the swapped symlink, and the calls after it never run. A
// swap can land between any two of them, so every call has to go through the
// os.Root. This holds file_transfer.go to that: no path-based os / filepath
// filesystem call outside rejectIfSymlinkInPath, the early refusal (and
// os.OpenRoot, which opens the root itself).
func TestFileTransferResolvesPathsOnlyThroughTheRoot(t *testing.T) {
	pathCalls := map[string]bool{
		"os.Open": true, "os.OpenFile": true, "os.Create": true, "os.Lstat": true,
		"os.Stat": true, "os.Remove": true, "os.RemoveAll": true, "os.Mkdir": true,
		"os.MkdirAll": true, "os.Rename": true, "os.ReadDir": true, "os.ReadFile": true,
		"os.WriteFile": true, "os.Symlink": true, "os.Link": true, "os.Chmod": true,
		"os.Truncate": true, "os.DirFS": true, "filepath.Walk": true, "filepath.WalkDir": true,
		"filepath.EvalSymlinks": true,
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "file_transfer.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name == "rejectIfSymlinkInPath" {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if ok && pathCalls[pkg.Name+"."+sel.Sel.Name] {
				t.Errorf("%s: %s.%s in %s resolves a path by name; use the os.Root",
					fset.Position(sel.Pos()), pkg.Name, sel.Sel.Name, fn.Name.Name)
			}
			return true
		})
	}
}
