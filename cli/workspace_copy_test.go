//go:build !js

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli/workspace"
)

const (
	wcT1 = "3f2a9c00000000000000000000000001"
	wcT2 = "3f2a9c00000000000000000000000002"
)

func readWS(t *testing.T, path string) *workspace.File {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	f, err := workspace.Parse(fh)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Two PCs and one server, through the functions both the CLI and the TUI
// call: the rev check refuses the stale side, the pull refuses a differing
// local block, and --force / --as are the ways past (spec
// 2026-12-14-workspace-server-copy, W1, W5, W6).
func TestWorkspacePushPullBetweenTwoPCs(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	now := time.Now()
	dir := t.TempDir()
	pathA, pathB := filepath.Join(dir, "a", "config"), filepath.Join(dir, "b", "config")

	// PC A has a workspace and pushes it.
	fa := workspace.New()
	fa.Set(&workspace.Workspace{Name: "dev", ServerCID: "ws:example.invalid:8539-*",
		Tasks: []workspace.Task{{ID: wcT1, Resume: workspace.ResumeContinue, Runner: workspace.RunnerAssigned, Forwards: []string{"-L 3000"}}}})
	if err := fa.Save(pathA); err != nil {
		t.Fatal(err)
	}
	line, err := workspace.Push(ctx, c, fa, pathA, "dev", false, now)
	if err != nil || !strings.Contains(line, "rev 1 (1 task(s))") {
		t.Fatalf("push A: %q %v", line, err)
	}
	if ws, _ := readWS(t, pathA).Workspace("dev"); ws.ServerRev != 1 {
		t.Fatalf("A's server-rev = %d", ws.ServerRev)
	}

	// PC B has no file yet: the pull creates it.
	line, fb, err := workspace.Pull(ctx, c, nil, pathB, "dev", "", false, now)
	if err != nil || !strings.Contains(line, "added from rev 1") {
		t.Fatalf("pull B: %q %v", line, err)
	}
	if ws, ok := readWS(t, pathB).Workspace("dev"); !ok || ws.ServerRev != 1 || len(ws.Tasks) != 1 || ws.Tasks[0].Forwards[0] != "-L 3000" {
		t.Fatalf("B's file: %+v", ws)
	}
	if line, _, err := workspace.Pull(ctx, c, fb, pathB, "dev", "", false, now); err != nil || !strings.Contains(line, "already the same as rev 1") {
		t.Fatalf("second pull B: %q %v", line, err)
	}

	// B changes it and pushes: rev 2.
	wsB, _ := fb.Workspace("dev")
	changed := *wsB
	changed.Tasks = append(append([]workspace.Task(nil), wsB.Tasks...), workspace.Task{ID: wcT2, Resume: workspace.ResumeNo, Runner: workspace.RunnerAny})
	fb.Set(&changed)
	if line, err := workspace.Push(ctx, c, fb, pathB, "dev", false, now); err != nil || !strings.Contains(line, "rev 2 (2 task(s))") {
		t.Fatalf("push B: %q %v", line, err)
	}

	// A still holds rev 1: its push is refused and names the server's side.
	fa = readWS(t, pathA)
	if _, err := workspace.Push(ctx, c, fa, pathA, "dev", false, now); err == nil ||
		!strings.Contains(err.Error(), "changed since rev 1") || !strings.Contains(err.Error(), "server: rev 2, 2 task(s)") {
		t.Fatalf("stale push A: %v", err)
	}
	// Its pull is refused too (the local block differs) and names A's side.
	if _, _, err := workspace.Pull(ctx, c, fa, pathA, "dev", "", false, now); err == nil ||
		!strings.Contains(err.Error(), "local: 1 task(s), server-rev 1") {
		t.Fatalf("pull A over a differing block: %v", err)
	}
	// --as takes it under another name, untracked.
	if line, _, err := workspace.Pull(ctx, c, fa, pathA, "dev", "dev-b", false, now); err != nil || !strings.Contains(line, "as dev-b") {
		t.Fatalf("pull --as: %q %v", line, err)
	}
	if ws, ok := readWS(t, pathA).Workspace("dev-b"); !ok || ws.ServerRev != 0 || len(ws.Tasks) != 2 || !strings.Contains(string(workspace.Block(ws)), "[workspace dev-b task "+wcT2+"]") {
		t.Fatalf("dev-b: %+v", ws)
	}
	// --force replaces and tracks rev 2.
	fa = readWS(t, pathA)
	if line, _, err := workspace.Pull(ctx, c, fa, pathA, "dev", "", true, now); err != nil || !strings.Contains(line, "replaced from rev 2") {
		t.Fatalf("pull --force: %q %v", line, err)
	}
	if ws, _ := readWS(t, pathA).Workspace("dev"); ws.ServerRev != 2 || len(ws.Tasks) != 2 {
		t.Fatalf("A after --force: %+v", ws)
	}

	// A never-pushed block over an existing copy is refused: dev-b is new on
	// the server, so it goes through.
	fa = readWS(t, pathA)
	if _, err := workspace.Push(ctx, c, fa, pathA, "dev-b", false, now); err != nil {
		t.Fatalf("push dev-b: %v", err)
	}
	rows, err := c.WorkspaceList(ctx)
	if err != nil || len(rows) != 2 || rows[0].Name != "dev" || rows[1].Name != "dev-b" || rows[1].Rev != 3 {
		t.Fatalf("list: %+v %v", rows, err)
	}

	// A server rename moves the copy; A's next push of dev is told it is gone.
	if _, err := c.WorkspaceRename(ctx, "dev", "dev-b"); err == nil {
		t.Fatal("rename onto an existing copy succeeded")
	}
	if row, err := c.WorkspaceRename(ctx, "dev", "laptop"); err != nil || row.Rev != 4 || row.TaskCount != 2 {
		t.Fatalf("rename: %+v %v", row, err)
	}
	fa = readWS(t, pathA)
	if _, err := workspace.Push(ctx, c, fa, pathA, "dev", false, now); err == nil || !strings.Contains(err.Error(), "no longer keeps it") {
		t.Fatalf("push after a server rename: %v", err)
	}
	if _, text, err := c.WorkspacePull(ctx, "laptop"); err != nil || strings.Contains(text, "workspace dev") || !strings.Contains(text, "[workspace laptop task "+wcT1+"]") {
		t.Fatalf("renamed text: %q %v", text, err)
	}
	if row, err := c.WorkspaceRm(ctx, "laptop"); err != nil || row.Rev != 4 {
		t.Fatalf("rm: %+v %v", row, err)
	}
	if _, _, err := c.WorkspacePull(ctx, "laptop"); err == nil || !strings.Contains(err.Error(), "no_such_workspace") {
		t.Fatalf("pull after rm: %v", err)
	}
}

// A push refuses a local value the client's own parser would not apply, before
// anything is sent; a local rename drops server-rev.
func TestWorkspacePushValidatesAndRenameDropsRev(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	path := filepath.Join(t.TempDir(), "config")
	os.WriteFile(path, []byte("[workspace dev]\nserver-rev  = 4\n\n[workspace dev task "+wcT1+"]\nresume   = continue\nrunner   = assigned\nforward  = -L notaport\n"), 0o600)
	f := readWS(t, path)
	if _, err := workspace.Push(ctx, c, f, path, "dev", false, time.Now()); err == nil {
		t.Fatal("pushed a forward value the parser refuses")
	}
	if rows, _ := c.WorkspaceList(ctx); len(rows) != 0 {
		t.Fatalf("server holds %d copies", len(rows))
	}
	if _, err := workspace.RenameLocal(f, path, "dev", "laptop"); err != nil {
		t.Fatal(err)
	}
	if ws, ok := readWS(t, path).Workspace("laptop"); !ok || ws.ServerRev != 0 {
		t.Fatalf("after rename: %+v", ws)
	}
	if _, _, err := workspace.Pull(ctx, c, f, "", "dev", "", false, time.Now()); err != workspace.ErrNoLocalFile {
		t.Fatalf("pull with no path (in a task): %v", err)
	}
}
