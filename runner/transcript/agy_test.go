package transcript

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// agy's index as agy 1.5.8 creates it (B-F1, B-F10); the fixture uses the
// real sqlite3, so a query that does not fit agy's schema fails here.
const agySchema = "CREATE TABLE `conversation_summaries` (`conversation_id` text,`title` text NOT NULL DEFAULT \"\",`preview` text NOT NULL DEFAULT \"\",`step_count` integer NOT NULL DEFAULT 0,`last_modified_time` datetime NOT NULL,`workspace_uris` text NOT NULL,`status` text NOT NULL DEFAULT \"\",`source` text NOT NULL DEFAULT \"\",`project_id` text NOT NULL DEFAULT \"\",`agent_name` text NOT NULL DEFAULT \"\",`parent_conversation_id` text NOT NULL DEFAULT \"\",`nesting_depth` integer NOT NULL DEFAULT 0,`battle_id` text NOT NULL DEFAULT \"\",`winning_conversation_id` text NOT NULL DEFAULT \"\",`not_fully_idle` numeric NOT NULL DEFAULT false,`killed` numeric NOT NULL DEFAULT false,`last_user_input_time` datetime NOT NULL,`last_user_input_step_index` integer NOT NULL DEFAULT -1,`app_data_dir` text NOT NULL DEFAULT \"\", raw_summary BLOB, group_id TEXT NOT NULL DEFAULT '',PRIMARY KEY (`conversation_id`));"

func needSqlite3(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not on PATH")
	}
}

func sqlExec(t *testing.T, db, sql string) {
	t.Helper()
	if out, err := exec.Command("sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v: %s", err, out)
	}
}

func fileURI(p string) string { return (&url.URL{Scheme: "file", Path: filepath.ToSlash(p)}).String() }

type agyFixture struct {
	home, root, dir, other string
}

// newAgyFixture: conversation A ran in dir (a path with a space), B in other,
// C has no workspace. A has its .db, a -wal and a brain directory.
func newAgyFixture(t *testing.T) *agyFixture {
	t.Helper()
	needSqlite3(t)
	f := &agyFixture{home: t.TempDir()}
	f.root = filepath.Join(f.home, ".gemini", "antigravity-cli")
	f.dir = filepath.Join(t.TempDir(), "work tree")
	f.other = filepath.Join(t.TempDir(), "other")
	for _, p := range []string{"conversations/A.db", "conversations/A.db-wal", "conversations/B.db", "brain/A/notes/plan.md"} {
		writeAgy(t, filepath.Join(f.root, filepath.FromSlash(p)), "x"+p)
	}
	db := filepath.Join(f.root, "conversation_summaries.db")
	sqlExec(t, db, agySchema+
		`INSERT INTO conversation_summaries (conversation_id, last_modified_time, workspace_uris, last_user_input_time) VALUES `+
		`('A', '2026-11-13 08:45:44.339760715+00:00', '["`+fileURI(f.dir)+`"]', '2026-11-13 08:45:41+00:00'),`+
		`('B', '2026-11-12 01:00:00+00:00', '["`+fileURI(f.other)+`"]', '2026-11-12 01:00:00+00:00'),`+
		`('C', '2026-11-11 01:00:00+00:00', '', '2026-11-11 01:00:00+00:00');`)
	return f
}

func writeAgy(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *agyFixture) store(t *testing.T) Store {
	t.Helper()
	st, err := New("agy", env(map[string]string{"HOME": f.home, "USERPROFILE": f.home}), "")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// agy's index names each conversation's workspace as a file URI (B-F10): a
// conversation is listed for the directory its URI decodes to, with the
// index's time and the size of all its files.
func TestAgySessionsByWorkspace(t *testing.T) {
	f := newAgyFixture(t)
	ss, err := f.store(t).Sessions(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].ID != "A" || ss[0].Agent != "agy" {
		t.Fatalf("sessions %+v, want A alone", ss)
	}
	want := time.Date(2026, 11, 13, 8, 45, 44, 339760715, time.UTC)
	if !ss[0].Updated.Equal(want) || !ss[0].SizeKnown {
		t.Fatalf("updated %v size_known %v, want %v", ss[0].Updated, ss[0].SizeKnown, want)
	}
	var size int64
	for _, p := range []string{"conversations/A.db", "conversations/A.db-wal", "brain/A/notes/plan.md"} {
		size += int64(len("x" + p))
	}
	if ss[0].Size != size {
		t.Fatalf("size %d, want %d (the .db, its -wal and brain/)", ss[0].Size, size)
	}
}

// A session is its .db, the -wal / -shm beside it (without which recent writes
// are missing), and brain/<id>/ (B-F1a); only those names open.
func TestAgyFilesIncludeWalAndBrain(t *testing.T) {
	f := newAgyFixture(t)
	st := f.store(t)
	fs, err := st.Files(f.dir, "A")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range fs {
		names = append(names, x.Name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "brain/A/notes/plan.md,conversations/A.db,conversations/A.db-wal" {
		t.Fatalf("files %v", names)
	}
	rc, err := st.Open(f.dir, "A", "conversations/A.db-wal")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "xconversations/A.db-wal" {
		t.Fatalf("read %q", b)
	}
	for _, name := range []string{"conversations/B.db", "../x", "conversation_summaries.db"} {
		if _, err := st.Open(f.dir, "A", name); !errors.Is(err, ErrNoFile) {
			t.Fatalf("open %q: %v, want ErrNoFile", name, err)
		}
	}
	if _, err := st.Files(f.dir, "B"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("another directory's conversation: %v, want ErrNoSession", err)
	}
}

// agy never run on this host: nothing to list, not an error.
func TestAgyNeverRunIsEmpty(t *testing.T) {
	needSqlite3(t)
	st, err := New("agy", env(map[string]string{"HOME": t.TempDir(), "USERPROFILE": t.TempDir()}), "")
	if err != nil {
		t.Fatal(err)
	}
	if ss, err := st.Sessions(t.TempDir()); err != nil || len(ss) != 0 {
		t.Fatalf("%v %v, want nothing", ss, err)
	}
}

// agy's store present but laid out differently from what this runner knows —
// the index gone, or its column renamed — is an error that names itself, not
// an empty list: an empty list would hide that the runner needs updating.
func TestAgyLayoutChangeIsAnError(t *testing.T) {
	f := newAgyFixture(t)
	db := filepath.Join(f.root, "conversation_summaries.db")
	sqlExec(t, db, "ALTER TABLE conversation_summaries RENAME COLUMN workspace_uris TO workspaces;")
	if _, err := f.store(t).Sessions(f.dir); err == nil || !strings.Contains(err.Error(), "workspace_uris") {
		t.Fatalf("renamed column: %v, want an error naming it", err)
	}
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store(t).Sessions(f.dir); err == nil || !strings.Contains(err.Error(), "conversation_summaries.db") {
		t.Fatalf("index gone: %v, want an error naming it", err)
	}
}

// The index is read with the sqlite3 CLI (operator, 2026-11-15); a host
// without it says so.
func TestAgyWithoutSqlite3IsAnError(t *testing.T) {
	f := newAgyFixture(t)
	old := sqlite3Bin
	sqlite3Bin = filepath.Join(t.TempDir(), "no-sqlite3")
	t.Cleanup(func() { sqlite3Bin = old })
	if _, err := f.store(t).Sessions(f.dir); err == nil || !strings.Contains(err.Error(), "sqlite3") {
		t.Fatalf("%v, want an error naming sqlite3", err)
	}
}

// A read while another holds the database's lock waits for it instead of
// failing: two helpers read agy's store at once whenever the WebUI shows a
// task's last message and timing, and sqlite3 alone gives up at once with
// "database is locked".
func TestAgyReadWaitsOutAnotherLock(t *testing.T) {
	f := newAgyFixture(t)
	db := filepath.Join(f.root, "conversation_summaries.db")
	holder := exec.Command("sqlite3", db)
	in, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); holder.Wait() })
	// The holder waits too: the probe below holds a read lock for an instant,
	// and a BEGIN EXCLUSIVE that meets it without a timeout fails for good.
	if _, err := io.WriteString(in, ".timeout 10000\nBEGIN EXCLUSIVE;\n"); err != nil {
		t.Fatal(err)
	}
	// Held once a plain read (no busy timeout) is refused. It reads a table:
	// `SELECT 1` needs no lock, and sqlite 3.46.1 answers it while the database
	// is held exclusively (3.54.1 refuses it).
	for deadline := time.Now().Add(10 * time.Second); ; {
		out, err := exec.Command("sqlite3", "-readonly", db, "SELECT count(*) FROM conversation_summaries").CombinedOutput()
		if err != nil && strings.Contains(string(out), "locked") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lock was never taken: %v %s", err, out)
		}
		time.Sleep(20 * time.Millisecond)
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		io.WriteString(in, "COMMIT;\n")
	}()
	if got := sessionIDs(t, f.store(t), f.dir); got != "A" {
		t.Fatalf("sessions %s, want A", got)
	}
}

// agy writes a zero last_modified_time for some conversations (17 of 263 on
// the measured host); those take their files' latest mtime instead of
// showing year 1.
func TestAgyZeroIndexTimeFallsBackToFiles(t *testing.T) {
	f := newAgyFixture(t)
	db := filepath.Join(f.root, "conversation_summaries.db")
	sqlExec(t, db, `UPDATE conversation_summaries SET last_modified_time = '0001-01-01 00:00:00+00:00' WHERE conversation_id = 'A';`)
	mt := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	for _, p := range []string{"conversations/A.db", "conversations/A.db-wal", "brain/A/notes/plan.md"} {
		if err := os.Chtimes(filepath.Join(f.root, filepath.FromSlash(p)), mt, mt.Add(-time.Duration(len(p))*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	ss, err := f.store(t).Sessions(f.dir)
	if err != nil || len(ss) != 1 {
		t.Fatalf("%v %v", ss, err)
	}
	want := mt.Add(-time.Duration(len("conversations/A.db")) * time.Minute) // the newest of the three
	if !ss[0].Updated.Equal(want) {
		t.Fatalf("updated %v, want %v", ss[0].Updated, want)
	}
}

// The steps table of a conversation's .db, as agy 1.5.27 creates it.
const agyStepsSchema = "CREATE TABLE `steps` (`idx` integer,`step_type` integer NOT NULL DEFAULT 0,`status` integer NOT NULL DEFAULT 0,`has_subtrajectory` numeric NOT NULL DEFAULT false,`metadata` blob,`error_details` blob,`permissions` blob,`task_details` blob,`render_info` blob,`step_payload` blob,`step_format` integer NOT NULL DEFAULT 0,PRIMARY KEY (`idx`));"

// conversation adds conversation id to the fixture's index, with the given
// workspace_uris and parent, and a .db whose steps are the given payloads.
// Each payload is wrapped the way a protobuf string field sits in agy's
// steps: a tag before it and the next field's tag — a byte past ASCII —
// right after it.
func (f *agyFixture) conversation(t *testing.T, id, uris, parent string, steps ...string) {
	t.Helper()
	sqlExec(t, filepath.Join(f.root, "conversation_summaries.db"),
		`INSERT INTO conversation_summaries (conversation_id, last_modified_time, workspace_uris, last_user_input_time, parent_conversation_id) VALUES `+
			`('`+id+`', '2026-12-09 21:00:00+00:00', '`+uris+`', '2026-12-09 21:00:00+00:00', '`+parent+`');`)
	sql := agyStepsSchema
	for i, s := range steps {
		payload := hex.EncodeToString(append(append([]byte{0x0a, 0x40}, s...), 0x82, 0x01))
		sql += fmt.Sprintf("INSERT INTO steps (idx, step_payload) VALUES (%d, X'%s');", i, payload)
	}
	sqlExec(t, filepath.Join(f.root, "conversations", id+".db"), sql)
}

func sessionIDs(t *testing.T, st Store, dir string) string {
	t.Helper()
	ss, err := st.Sessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range ss {
		ids = append(ids, s.ID)
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

// agy leaves workspace_uris empty for a conversation started in a directory
// it was not yet told to trust (measured 2026-12-10, agy 1.5.27). Such a
// conversation is the directory's when its steps name that directory; one
// whose steps name another directory is not.
func TestAgyEmptyWorkspaceMatchedBySteps(t *testing.T) {
	f := newAgyFixture(t)
	f.conversation(t, "D", "", "",
		"Command output:\n"+f.dir+"\nPWD="+f.dir+"\n",
		`{"Path":"`+filepath.Join(f.dir, "go.mod")+`"}`)
	f.conversation(t, "E", "[]", "", `{"Path":"`+filepath.Join(f.other, "go.mod")+`"}`)
	st := f.store(t)
	if got := sessionIDs(t, st, f.dir); got != "A,D" {
		t.Fatalf("sessions for dir: %s, want A,D", got)
	}
	if got := sessionIDs(t, st, f.other); got != "B,E" {
		t.Fatalf("sessions for other: %s, want B,E", got)
	}
	if _, err := st.Files(f.dir, "D"); err != nil {
		t.Fatalf("files of D: %v", err)
	}
	if _, err := st.Files(f.dir, "E"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("files of E in dir: %v, want ErrNoSession", err)
	}
}

// A conversation whose index row names a directory is that directory's alone:
// its steps naming another directory do not move it.
func TestAgyNamedWorkspaceIgnoresSteps(t *testing.T) {
	f := newAgyFixture(t)
	f.conversation(t, "F", `["`+fileURI(f.other)+`"]`, "", "PWD="+f.dir+"\n", "PWD="+f.dir+"\n")
	if got := sessionIDs(t, f.store(t), f.dir); got != "A" {
		t.Fatalf("sessions for dir: %s, want A alone", got)
	}
}

// A subagent's row has no workspace either; it belongs where the conversation
// that started it (parent_conversation_id) belongs, whatever its own steps say.
func TestAgySubagentFollowsParent(t *testing.T) {
	f := newAgyFixture(t)
	f.conversation(t, "D", "", "", "PWD="+f.dir+"\n")
	f.conversation(t, "SA", "", "A", "read nothing")    // parent named by the index
	f.conversation(t, "SD", "", "D", "read nothing")    // parent found by its steps
	f.conversation(t, "SB", "", "B", "PWD="+f.dir+"\n") // parent is other's
	f.conversation(t, "SSA", "", "SA", "read nothing")  // a subagent's subagent
	f.conversation(t, "X1", "", "X2", "read nothing")   // a parent cycle names nothing
	f.conversation(t, "X2", "", "X1", "PWD="+f.dir+"\n")
	st := f.store(t)
	if got := sessionIDs(t, st, f.dir); got != "A,D,SA,SD,SSA" {
		t.Fatalf("sessions for dir: %s, want A,D,SA,SD,SSA", got)
	}
	if got := sessionIDs(t, st, f.other); got != "B,SB" {
		t.Fatalf("sessions for other: %s, want B,SB", got)
	}
}

// Other directories beside dir show up in a conversation's steps too — a
// `git worktree list` names every sibling worktree. Steps belong to dir only
// when they name it more often than any sibling, comparing whole path
// components: /w/abc is not named by /w/abcd.
func TestAgyStepsNamingSiblings(t *testing.T) {
	f := newAgyFixture(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "abc")
	longer := filepath.Join(parent, "abcd")
	sib := filepath.Join(parent, "zzz")
	worktreeList := dir + " 1234abcd [harness/abc]\n" + sib + " 1234abcd [harness/zzz]\n" + longer + " 1234abcd [harness/abcd]\n"
	// Worked in dir, listed the siblings once.
	f.conversation(t, "IN", "", "", worktreeList, "PWD="+dir+"\n", `{"Path":"`+dir+`/x.go"}`)
	// Worked in longer: every mention of it is a path that starts with dir's
	// spelling, and none is dir's.
	f.conversation(t, "LONG", "", "", longer+"/x.go", longer+"/y.go")
	// Worked in sib, listed dir once.
	f.conversation(t, "SIB", "", "", worktreeList, "PWD="+sib+"\n")
	// Only listed them all, once each: names no directory over another.
	f.conversation(t, "LIST", "", "", worktreeList)
	// Every mention of jp runs straight into a byte past ASCII — the next
	// protobuf tag, or Japanese prose — which ends the name.
	jp := filepath.Join(parent, "jp")
	f.conversation(t, "JP", "", "", worktreeList, jp, jp+"の中で作業した")
	st := f.store(t)
	for _, c := range []struct{ dir, want string }{{dir, "IN"}, {longer, "LONG"}, {sib, "SIB"}, {jp, "JP"}} {
		if got := sessionIDs(t, st, c.dir); got != c.want {
			t.Fatalf("sessions for %s: %s, want %s", filepath.Base(c.dir), got, c.want)
		}
	}
}

// A --no-worktree task runs in the repo itself, whose worktree tasks' paths
// all start with the repo's: a path into .harness-worktrees/ is the worktree
// task's, not the repo's. agy's own store under the same parent does not
// count either.
func TestAgyStepsRepoRootVersusWorktrees(t *testing.T) {
	f := newAgyFixture(t)
	repo := filepath.Join(f.home, "repo")
	wt := filepath.Join(repo, ".harness-worktrees", "0123")
	// The harness prompt names the repo; the work names the worktree.
	f.conversation(t, "WT", "", "", "Repo: "+repo+"\n", "PWD="+wt+"\n", wt+"/x.go")
	f.conversation(t, "ROOT", "", "", "PWD="+repo+"\n",
		// The store sits beside repo under $HOME and is named more often.
		filepath.Join(f.root, "brain", "ROOT", "a.md"), filepath.Join(f.root, "brain", "ROOT", "b.md"))
	st := f.store(t)
	if got := sessionIDs(t, st, repo); got != "ROOT" {
		t.Fatalf("sessions for repo: %s, want ROOT", got)
	}
	if got := sessionIDs(t, st, wt); got != "WT" {
		t.Fatalf("sessions for worktree: %s, want WT", got)
	}
	// A directory holding the repo (a roots-file root with "worktree": false)
	// does not take the worktree's conversation either.
	if got := sessionIDs(t, st, f.home); strings.Contains(got, "WT") {
		t.Fatalf("sessions for the repo's parent: %s, want no WT", got)
	}
}

// A conversation in one repo's worktree that names another repo's worktree
// once is not that worktree's, though nothing beside that worktree is named.
func TestAgyStepsNamingAnotherReposWorktree(t *testing.T) {
	f := newAgyFixture(t)
	mine := filepath.Join(t.TempDir(), "a", ".harness-worktrees", "0aaa")
	theirs := filepath.Join(t.TempDir(), "b", ".harness-worktrees", "0bbb")
	f.conversation(t, "MINE", "", "", "PWD="+mine+"\n", mine+"/x.go", "see "+theirs+"/y.go")
	st := f.store(t)
	if got := sessionIDs(t, st, theirs); got != "" {
		t.Fatalf("sessions for the other repo's worktree: %s, want none", got)
	}
	if got := sessionIDs(t, st, mine); got != "MINE" {
		t.Fatalf("sessions for the worktree: %s, want MINE", got)
	}
}

// A conversation .db that no longer reads as agy's layout is an error naming
// what is missing, as the index is; a row whose .db is gone has no steps and
// is nobody's.
func TestAgyUnreadableStepsAreAnError(t *testing.T) {
	f := newAgyFixture(t)
	f.conversation(t, "D", "", "", "PWD="+f.dir+"\n")
	sqlExec(t, filepath.Join(f.root, "conversations", "D.db"), "ALTER TABLE steps RENAME TO steps2;")
	if _, err := f.store(t).Sessions(f.dir); err == nil || !strings.Contains(err.Error(), "steps") {
		t.Fatalf("renamed steps table: %v, want an error naming it", err)
	}
	if err := os.Remove(filepath.Join(f.root, "conversations", "D.db")); err != nil {
		t.Fatal(err)
	}
	if got := sessionIDs(t, f.store(t), f.dir); got != "A" {
		t.Fatalf("sessions with D's .db gone: %s, want A alone", got)
	}
}

// On Windows a path in the steps may use \, / or JSON's \\, in any case.
func TestAgyBodyNamesWindowsSpellings(t *testing.T) {
	root := `C:\Users\u\.gemini\antigravity-cli`
	dir := `C:\w\.harness-worktrees\abc`
	for _, body := range []string{`cd C:\w\.harness-worktrees\ABC`, `"Path":"c:/w/.harness-worktrees/abc/x.go"`, `{"Cwd":"C:\\w\\.harness-worktrees\\abc"}`} {
		if !agyBodyNames([]byte(body), dir, root, true) {
			t.Errorf("%s: not matched", body)
		}
	}
	if agyBodyNames([]byte(`C:\w\.harness-worktrees\abcd`), dir, root, true) {
		t.Error("abcd matched abc")
	}
	// JSON's \\ holds the \ spelling inside it, but what follows that match is
	// a \, so a worktree written that way counts once.
	json := `{"a":"C:\\w\\.harness-worktrees\\abc\\x","b":"C:\\w\\.harness-worktrees\\abc\\y","c":"C:\\w\\.harness-worktrees\\other"}`
	if !agyBodyNames([]byte(json), dir, root, true) {
		t.Errorf("%s: not matched", json)
	}
}
