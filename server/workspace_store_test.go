package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wsText(name string, tasks ...string) string {
	var b strings.Builder
	b.WriteString("[workspace " + name + "]\nserver-cid  = ws:example.invalid:8539-*\n")
	for _, id := range tasks {
		b.WriteString("\n[workspace " + name + " task " + id + "]\nresume   = continue\nrunner   = assigned\n")
	}
	return b.String()
}

const (
	wsT1 = "3f2a9c00000000000000000000000001"
	wsT2 = "3f2a9c00000000000000000000000002"
)

func TestWorkspaceStorePushChecksTheRev(t *testing.T) {
	st, _ := LoadWorkspaceStore("")
	c, err := st.Push("dev", wsText("dev", wsT1), 0, false, "")
	if err != nil || c.Rev != 1 || c.TaskCount != 1 {
		t.Fatalf("first push: %+v %v", c, err)
	}
	// Another PC that never pulled it: expected 0 against rev 1.
	var mm *ErrWorkspaceRevMismatch
	if _, err := st.Push("dev", wsText("dev"), 0, false, ""); !errors.As(err, &mm) || mm.Cur == nil || mm.Cur.Rev != 1 {
		t.Fatalf("stale push: %v", err)
	}
	c2, err := st.Push("dev", wsText("dev", wsT1, wsT2), 1, false, "aa")
	if err != nil || c2.Rev != 2 || c2.TaskCount != 2 || c2.UpdatedBy != "aa" {
		t.Fatalf("second push: %+v %v", c2, err)
	}
	// force skips the comparison.
	if c3, err := st.Push("dev", wsText("dev"), 1, true, ""); err != nil || c3.Rev != 3 {
		t.Fatalf("forced push: %+v %v", c3, err)
	}
	// A copy that is gone: expected 3 against none is a mismatch with no row.
	if _, err := st.Remove("dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Push("dev", wsText("dev"), 3, false, ""); !errors.As(err, &mm) || mm.Cur != nil {
		t.Fatalf("push over a removed copy: %v", err)
	}
	// Re-pushed after rm, it gets a rev no client has seen.
	if c4, err := st.Push("dev", wsText("dev"), 0, false, ""); err != nil || c4.Rev != 4 {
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
		if _, err := st.Push(tc[0], tc[1], 0, false, ""); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWorkspaceStoreRenameRewritesHeaders(t *testing.T) {
	st, _ := LoadWorkspaceStore("")
	st.Push("dev", wsText("dev", wsT1), 0, false, "")
	st.Push("other", wsText("other"), 0, false, "")
	var ex *ErrWorkspaceExists
	if _, err := st.Rename("dev", "other", ""); !errors.As(err, &ex) || ex.Cur.Name != "other" {
		t.Fatalf("rename onto a taken name: %v", err)
	}
	c, err := st.Rename("dev", "laptop", "")
	if err != nil || c.Rev != 3 || strings.Contains(c.Text, "workspace dev") || strings.Count(c.Text, "[workspace laptop") != 2 {
		t.Fatalf("rename: %+v %v", c, err)
	}
	if _, ok := st.Get("dev"); ok {
		t.Error("the old name is still kept")
	}
	if _, err := st.Rename("nope", "x", ""); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Errorf("rename of a missing copy: %v", err)
	}
}

func TestWorkspaceStoreFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspaces.json")
	st, err := LoadWorkspaceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Push("dev", wsText("dev", wsT1), 0, false, "bb")
	st.Push("tmp", wsText("tmp"), 0, false, "")
	st.Remove("tmp") // next_rev must survive the copy that held the highest rev
	back, err := LoadWorkspaceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := back.Get("dev")
	if !ok || c.Rev != 1 || c.TaskCount != 1 || c.UpdatedBy != "bb" || c.Text != wsText("dev", wsT1) {
		t.Fatalf("reloaded: %+v %v", c, ok)
	}
	if c2, _ := back.Push("x", wsText("x"), 0, false, ""); c2.Rev != 3 {
		t.Errorf("rev after reload = %d, want 3 (2 was used by the removed copy)", c2.Rev)
	}
	// A file the server cannot read stops it, rather than starting empty.
	os.WriteFile(path, []byte(`{"version":1,"next_rev":5,"workspaces":[{"name":"d","rev":1,"text":"[workspace e]\n"}]}`), 0o600)
	if _, err := LoadWorkspaceStore(path); err == nil {
		t.Error("a stored text naming another workspace loaded")
	}
	os.WriteFile(path, []byte(`{"version":2}`), 0o600)
	if _, err := LoadWorkspaceStore(path); err == nil {
		t.Error("version 2 loaded")
	}
}

func TestWorkspaceStoreFailedSaveRollsBack(t *testing.T) {
	st, _ := LoadWorkspaceStore(filepath.Join(t.TempDir(), "w.json"))
	st.Push("dev", wsText("dev"), 0, false, "")
	st.writeFn = func(string, []byte) error { return errors.New("disk full") }
	if _, err := st.Push("dev", wsText("dev", wsT1), 1, false, ""); err == nil {
		t.Fatal("push with a failing save succeeded")
	}
	if c, _ := st.Get("dev"); c.Rev != 1 || c.TaskCount != 0 {
		t.Errorf("memory not rolled back: %+v", c)
	}
	st.writeFn = writeFileAtomic
	if c, err := st.Push("dev", wsText("dev"), 1, false, ""); err != nil || c.Rev != 2 {
		t.Errorf("rev after a failed save: %+v %v (want 2: the failed push must not consume one)", c, err)
	}
}
