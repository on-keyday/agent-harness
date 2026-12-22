package transcript

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kiroMeta is a session.json in the shape kiro-cli 3.8.0 writes: one object
// over several lines, so the line-at-a-time header reader cannot read it.
func kiroMeta(id, ws string) string {
	return "{\n  \"schemaVersion\": \"1.0.0\",\n  \"id\": \"" + id + "\",\n  \"workspacePaths\": [\n    \"" + inJSON(ws) +
		"\"\n  ],\n  \"createdAt\": \"2026-12-01T18:57:16.996Z\",\n  \"status\": \"idle\"\n}\n"
}

// kiro: a session is listed when the first workspace its session.json
// records is the task's directory, whichever key directory kiro filed it
// under (B-D3), and its files are everything in its own directory.
func TestKiroSessionsMatchWorkspace(t *testing.T) {
	root := t.TempDir()
	dir := "/w/r/.harness-worktrees/kkkk"
	sess := filepath.Join(root, "sessions")
	write(t, filepath.Join(sess, "1dc903fcb6065588", "sess_a", "session.json"), kiroMeta("sess_a", dir))
	write(t, filepath.Join(sess, "1dc903fcb6065588", "sess_a", "messages.jsonl"), `{"id":"m1","payload":{"type":"user","content":"hi"}}`+"\n")
	write(t, filepath.Join(sess, "abc1f4eef0f5e0a4", "sess_b", "session.json"), kiroMeta("sess_b", "/elsewhere"))
	// A session.json whose id is not its directory's name is not a session:
	// the id names files here, and a store the agent writes is not trusted.
	write(t, filepath.Join(sess, "1dc903fcb6065588", "sess_c", "session.json"), kiroMeta("sess_other", dir))
	// kiro's own index beside the sessions is not one.
	write(t, filepath.Join(sess, "1dc903fcb6065588", ".index", "index.json"), `{"entries":[]}`)

	st, err := New("kiro", env(map[string]string{"KIRO_HOME": root}), "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := st.Sessions(dir)
	if err != nil || strings.Join(ids(ss), ",") != "sess_a" {
		t.Fatalf("sessions %v err %v, want sess_a", ids(ss), err)
	}
	if want := time.Date(2026, 12, 1, 18, 57, 16, 996e6, time.UTC); !ss[0].Created.Equal(want) || ss[0].Size == 0 {
		t.Errorf("created %v size %d, want %v and non-zero", ss[0].Created, ss[0].Size, want)
	}
	fs, err := st.Files(dir, "sess_a")
	if err != nil || strings.Join(names(fs), ",") != "messages.jsonl,session.json" {
		t.Fatalf("files %v err %v", names(fs), err)
	}
	rc, err := st.Open(dir, "sess_a", "messages.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if !strings.Contains(string(b), `"content":"hi"`) {
		t.Errorf("read %q", b)
	}
	if _, err := st.Files(dir, "sess_b"); !errors.Is(err, ErrNoSession) {
		t.Errorf("a session recorded elsewhere: err %v, want ErrNoSession", err)
	}
	if _, err := st.Open(dir, "sess_a", "../sess_b/session.json"); !errors.Is(err, ErrNoFile) {
		t.Errorf("a name the listing did not produce: err %v, want ErrNoFile", err)
	}
}

// Without KIRO_HOME the store is ~/.kiro, as kiro-cli's own is.
func TestKiroHomeDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // the home on Windows
	got, err := KiroHome(env(nil))
	if err != nil || got != filepath.Join(home, ".kiro") {
		t.Errorf("KiroHome = %q, %v; want %q", got, err, filepath.Join(home, ".kiro"))
	}
}
