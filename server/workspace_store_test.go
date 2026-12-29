package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func wsText(name string, tasks ...string) string {
	var b strings.Builder
	b.WriteString("[workspace " + name + "]\nserver-cid  = ws:example.invalid:8539-*\n")
	for _, id := range tasks {
		b.WriteString("\n[workspace " + name + " task " + id + "]\nresume   = continue\nrunner   = assigned\n")
	}
	return b.String()
}

var opOwner protocol.TaskID // the operator

const (
	wsT1 = "3f2a9c00000000000000000000000001"
	wsT2 = "3f2a9c00000000000000000000000002"
)

func TestWorkspaceStorePushChecksTheRev(t *testing.T) {
	st, _ := LoadWorkspaceStore("")
	c, err := st.Push(opOwner, "dev", wsText("dev", wsT1), 0, false, "")
	if err != nil || c.Rev != 1 || c.TaskCount != 1 {
		t.Fatalf("first push: %+v %v", c, err)
	}
	// Another PC that never pulled it: expected 0 against rev 1.
	var mm *ErrWorkspaceRevMismatch
	if _, err := st.Push(opOwner, "dev", wsText("dev"), 0, false, ""); !errors.As(err, &mm) || mm.Cur == nil || mm.Cur.Rev != 1 {
		t.Fatalf("stale push: %v", err)
	}
	c2, err := st.Push(opOwner, "dev", wsText("dev", wsT1, wsT2), 1, false, "aa")
	if err != nil || c2.Rev != 2 || c2.TaskCount != 2 || c2.UpdatedBy != "aa" {
		t.Fatalf("second push: %+v %v", c2, err)
	}
	// force skips the comparison.
	if c3, err := st.Push(opOwner, "dev", wsText("dev"), 1, true, ""); err != nil || c3.Rev != 3 {
		t.Fatalf("forced push: %+v %v", c3, err)
	}
	// A copy that is gone: expected 3 against none is a mismatch with no row.
	if _, err := st.Remove(opOwner, "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Push(opOwner, "dev", wsText("dev"), 3, false, ""); !errors.As(err, &mm) || mm.Cur != nil {
		t.Fatalf("push over a removed copy: %v", err)
	}
	// Re-pushed after rm, it gets a rev no client has seen.
	if c4, err := st.Push(opOwner, "dev", wsText("dev"), 0, false, ""); err != nil || c4.Rev != 4 {
		t.Fatalf("push after rm: %+v %v", c4, err)
	}
}

func TestWorkspaceStoreRefusesBadText(t *testing.T) {
	st, _ := LoadWorkspaceStore("")
	var bad *ErrWorkspaceBadText
	for name, tc := range map[string][2]string{
		"name mismatch": {"dev", wsText("other")},
		"server-rev":    {"dev", wsText("dev") + "server-rev = 4\n"},
		"bad key":       {"dev", "[workspace dev]\nbogus = 1\n"},
		"bad name":      {"a b", wsText("a b")},
	} {
		if _, err := st.Push(opOwner, tc[0], tc[1], 0, false, ""); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWorkspaceStoreRenameRewritesHeaders(t *testing.T) {
	st, _ := LoadWorkspaceStore("")
	st.Push(opOwner, "dev", wsText("dev", wsT1), 0, false, "")
	st.Push(opOwner, "other", wsText("other"), 0, false, "")
	var ex *ErrWorkspaceExists
	if _, err := st.Rename(opOwner, "dev", "other", ""); !errors.As(err, &ex) || ex.Cur.Name != "other" {
		t.Fatalf("rename onto a taken name: %v", err)
	}
	c, err := st.Rename(opOwner, "dev", "laptop", "")
	if err != nil || c.Rev != 3 || strings.Contains(c.Text, "workspace dev") || strings.Count(c.Text, "[workspace laptop") != 2 {
		t.Fatalf("rename: %+v %v", c, err)
	}
	if _, ok := st.Get(opOwner, "dev"); ok {
		t.Error("the old name is still kept")
	}
	if _, err := st.Rename(opOwner, "nope", "x", ""); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Errorf("rename of a missing copy: %v", err)
	}
}

func TestWorkspaceStoreFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspaces.json")
	st, err := LoadWorkspaceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Push(opOwner, "dev", wsText("dev", wsT1), 0, false, "bb")
	st.Push(opOwner, "tmp", wsText("tmp"), 0, false, "")
	st.Remove(opOwner, "tmp") // next_rev must survive the copy that held the highest rev
	back, err := LoadWorkspaceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := back.Get(opOwner, "dev")
	if !ok || c.Rev != 1 || c.TaskCount != 1 || c.UpdatedBy != "bb" || c.Text != wsText("dev", wsT1) {
		t.Fatalf("reloaded: %+v %v", c, ok)
	}
	if c2, _ := back.Push(opOwner, "x", wsText("x"), 0, false, ""); c2.Rev != 3 {
		t.Errorf("rev after reload = %d, want 3 (2 was used by the removed copy)", c2.Rev)
	}
	// A file the server cannot read stops it, rather than starting empty.
	os.WriteFile(path, []byte(`{"version":1,"next_rev":5,"workspaces":[{"name":"d","rev":1,"text":"[workspace e]\n"}]}`), 0o600)
	if _, err := LoadWorkspaceStore(path); err == nil {
		t.Error("a stored text naming another workspace loaded")
	}
	os.WriteFile(path, []byte(`{"version":3}`), 0o600)
	if _, err := LoadWorkspaceStore(path); err == nil {
		t.Error("a version this server does not know loaded")
	}
}

func TestWorkspaceStoreFailedSaveRollsBack(t *testing.T) {
	st, _ := LoadWorkspaceStore(filepath.Join(t.TempDir(), "w.json"))
	st.Push(opOwner, "dev", wsText("dev"), 0, false, "")
	st.writeFn = func(string, []byte) error { return errors.New("disk full") }
	if _, err := st.Push(opOwner, "dev", wsText("dev", wsT1), 1, false, ""); err == nil {
		t.Fatal("push with a failing save succeeded")
	}
	if c, _ := st.Get(opOwner, "dev"); c.Rev != 1 || c.TaskCount != 0 {
		t.Errorf("memory not rolled back: %+v", c)
	}
	st.writeFn = writeFileAtomic
	if c, err := st.Push(opOwner, "dev", wsText("dev"), 1, false, ""); err != nil || c.Rev != 2 {
		t.Errorf("rev after a failed save: %+v %v (want 2: the failed push must not consume one)", c, err)
	}
}

func TestWorkspaceStoreKeepsOwnersApart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspaces.json")
	st, err := LoadWorkspaceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	alice, bob := protocol.TaskID{Id: [16]byte{1}}, protocol.TaskID{Id: [16]byte{2}}
	version := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, v, _ := strings.Cut(string(b), `"version": `)
		return v[:1]
	}
	if _, err := st.Push(opOwner, "dev", wsText("dev"), 0, false, ""); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != "1" {
		t.Fatalf("version %s with the operator's copies only: an older server could not read it", v)
	}
	for _, o := range []protocol.TaskID{alice, bob} {
		// Expected 0: another owner's copy of that name is not one.
		if _, err := st.Push(o, "dev", wsText("dev", wsT1), 0, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	if v := version(); v != "2" {
		t.Fatalf("version %s with a user's copy: an older server would take it for the operator's", v)
	}
	if _, err := st.Rename(alice, "dev", "laptop", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Remove(alice, "dev"); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Fatalf("alice removed a copy of somebody's: %v", err)
	}
	if st, err = LoadWorkspaceStore(path); err != nil {
		t.Fatal(err)
	}
	names := func(o protocol.TaskID) (out string) {
		for _, c := range st.List(o) {
			out += c.Name + " "
		}
		return out
	}
	if a, b, o := names(alice), names(bob), names(opOwner); a != "laptop " || b != "dev " || o != "dev " {
		t.Fatalf("after a reload: alice %q, bob %q, the operator %q", a, b, o)
	}
	// The limit is each owner's.
	for i := range protocol.WorkspaceCopiesMax - 1 {
		n := fmt.Sprintf("w%d", i)
		if _, err := st.Push(alice, n, wsText(n), 0, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Push(alice, "more", wsText("more"), 0, false, ""); !errors.Is(err, ErrWorkspaceFull) {
		t.Fatalf("alice past the limit: %v", err)
	}
	if _, err := st.Push(bob, "more", wsText("more"), 0, false, ""); err != nil {
		t.Fatalf("bob, with alice at the limit: %v", err)
	}
	if err := st.ForgetUser(alice); err != nil {
		t.Fatal(err)
	}
	if a, b := names(alice), names(bob); a != "" || b != "dev more " {
		t.Fatalf("after alice is removed: alice %q, bob %q", a, b)
	}
	if err := st.ForgetUser(opOwner); err == nil || names(opOwner) != "dev " {
		t.Fatalf("the operator's copies were forgotten: %v", err)
	}
}

func TestWorkspaceStoreRefusesAnOwnerItCannotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspaces.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"next_rev":2,"workspaces":[{"owner":"xx","name":"dev","rev":1,"text":"[workspace dev]\n"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWorkspaceStore(path); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("loaded: %v", err)
	}
}

// `user rm` takes the user's copies with it, and nobody else's; one that is
// refused takes none.
func TestRemovingAUserRemovesTheirWorkspaces(t *testing.T) {
	f := newUsersFixture(t)
	st, alice, bob := f.s.cfg.Workspaces, taskIDFromHex(f.alice), taskIDFromHex(f.bob)
	for _, o := range []protocol.TaskID{bob, opOwner} {
		if _, err := st.Push(o, "dev", wsText("dev"), 0, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	rm := func(user string) int {
		removed, _, _ := f.s.taskHandler.PruneFn(nil, &protocol.PruneTasksRequest{TaskIdsLen: 1, TaskIds: []protocol.TaskID{taskIDFromHex(user)}})
		return removed
	}
	if n := rm(f.bob); n != 0 || len(st.List(bob)) != 1 {
		t.Fatalf("a live user: removed %d, copies left %d", n, len(st.List(bob)))
	}
	f.s.tasks.Finish(f.bob, 0, nil)
	if n := rm(f.bob); n != 1 || len(st.List(bob)) != 0 {
		t.Fatalf("a disabled user: removed %d, copies left %d", n, len(st.List(bob)))
	}
	if len(st.List(alice)) != 1 || len(st.List(opOwner)) != 1 {
		t.Fatalf("others' copies: alice %d, the operator %d", len(st.List(alice)), len(st.List(opOwner)))
	}
}
