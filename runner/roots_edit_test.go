package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Editing the roots file for a client
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md §4).

type editRig struct {
	file  string
	repo  string // the top of a git work tree with a commit: the first root
	repo2 string // another, not listed
	plain string // a directory that is no git repository, not listed
	sent  []protocol.RunnerConfig
	st    *RootsState
	w     *RootsWatcher
}

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "seed"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return cleanRoot(dir)
}

// newEditRig is a watcher over a real roots file listing one git root; top is
// put before "roots", e.g. `"remote_edit": true,`.
func newEditRig(t *testing.T, top string) *editRig {
	t.Helper()
	r := &editRig{file: filepath.Join(t.TempDir(), "roots.json"), repo: gitRepo(t), repo2: gitRepo(t), plain: cleanRoot(t.TempDir())}
	r.put(t, "{"+top+`"roots":[{"path":`+quote(r.repo)+`}]}`)
	c, err := ParseRootsConfig([]byte(r.bytes(t)))
	if err != nil {
		t.Fatal(err)
	}
	r.st = NewRootsState(c, 4)
	r.w = NewRootsWatcher(r.file, r.st, func(c protocol.RunnerConfig) error { r.sent = append(r.sent, c); return nil }, nil)
	r.w.Prime()
	return r
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

func (r *editRig) put(t *testing.T, data string) {
	t.Helper()
	if err := os.WriteFile(r.file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *editRig) bytes(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(r.file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (r *editRig) config(t *testing.T) RootsConfig {
	t.Helper()
	c, err := ParseRootsConfig([]byte(r.bytes(t)))
	if err != nil {
		t.Fatalf("the file no longer reads: %v\n%s", err, r.bytes(t))
	}
	return c
}

func editOf(op protocol.RootsEditOp, path string, switches ...string) protocol.RootsEdit {
	e := protocol.RootsEdit{Op: op}
	e.SetPath([]byte(path))
	for _, s := range switches {
		name, v, _ := strings.Cut(s, "=")
		if name == "worktree" {
			e.SetWorktreePresent(true)
			e.SetWorktree(v == "on")
		} else {
			e.SetInjectPresent(true)
			e.SetInject(v == "on")
		}
	}
	return e
}

func maxEdit(n uint16) protocol.RootsEdit {
	return protocol.RootsEdit{Op: protocol.RootsEditOp_SetMaxTasks, MaxTasks: n}
}

const remoteEdit = `"remote_edit": true,`

// done makes the edit and checks what every success is: the answer is the
// entry as it is now, the file and the roots in use agree, the server was told
// once, and the next polls see no change.
func (r *editRig) done(t *testing.T, e protocol.RootsEdit) protocol.RootsEditResult {
	t.Helper()
	r.sent = nil
	res := r.w.Edit(e, "operator")
	if res.Status != protocol.RootsEditStatus_Done {
		t.Fatalf("%v %s: %v %s", e.Op, e.Path, res.Status, res.Message)
	}
	c := r.config(t)
	if !c.RemoteEdit {
		t.Fatalf("the edit dropped remote_edit:\n%s", r.bytes(t))
	}
	if got, want := paths(r.st.Load()), paths(c); got != want {
		t.Fatalf("in use %s, in the file %s", got, want)
	}
	if e.Op != protocol.RootsEditOp_RemoveRoot && e.Op != protocol.RootsEditOp_SetMaxTasks {
		root, ok := LookupRoot(c.Roots, string(res.Path))
		if !ok || root.Worktree != !res.Mode.NoWorktree() || root.Inject != res.Mode.Inject() {
			t.Fatalf("answered %s %+v, the file holds %+v (%v)", res.Path, res.Mode, root, ok)
		}
	}
	if len(r.sent) != 1 || !r.sent[0].RemoteEdit() || len(r.sent[0].AllowedRoots) != len(c.Roots) {
		t.Fatalf("reports to the server: %+v", r.sent)
	}
	r.w.Poll()
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 1 {
		t.Fatalf("a poll after the edit reported again: %d reports", len(r.sent))
	}
	return res
}

// refused checks what every refusal is: the reason names want, and the file's
// bytes, the roots in use and the server's view are as they were.
func (r *editRig) refused(t *testing.T, e protocol.RootsEdit, st protocol.RootsEditStatus, want string) {
	t.Helper()
	before, use := r.bytes(t), paths(r.st.Load())
	r.sent = nil
	res := r.w.Edit(e, "operator")
	if res.Status != st || !strings.Contains(string(res.Message), want) {
		t.Fatalf("%v %s: %v %q, want %v naming %q", e.Op, e.Path, res.Status, res.Message, st, want)
	}
	if r.bytes(t) != before || paths(r.st.Load()) != use || len(r.sent) != 0 {
		t.Fatalf("a refusal changed something:\n%s\nwas\n%s\nin use %s, reports %d", r.bytes(t), before, paths(r.st.Load()), len(r.sent))
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(r.file), ".roots-edit-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

const (
	stRefused = protocol.RootsEditStatus_Refused
	stClosed  = protocol.RootsEditStatus_NotEditable
	opAdd     = protocol.RootsEditOp_AddRoot
	opSet     = protocol.RootsEditOp_SetRoot
	opRm      = protocol.RootsEditOp_RemoveRoot
)

func TestEditAddRoot(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	r.refused(t, editOf(opAdd, r.repo), stRefused, "already a root")
	r.refused(t, editOf(opAdd, r.repo+"/"), stRefused, "already a root")
	r.refused(t, editOf(opAdd, r.repo2+"/nope"), stRefused, "/nope: ")
	r.refused(t, editOf(opAdd, cleanRoot(r.file), "worktree=off"), stRefused, "not a directory")
	r.refused(t, editOf(opAdd, "relative/dir"), stRefused, "not an absolute path")
	r.refused(t, editOf(opAdd, ""), stRefused, "no path")
	r.refused(t, editOf(opAdd, r.repo2+"/\xff"), stRefused, "not valid UTF-8")
	r.refused(t, editOf(opAdd, "/"+strings.Repeat("a", protocol.MaxRootsEditPathLen)), stRefused, "at most")
	r.refused(t, editOf(opAdd, r.plain), stRefused, "worktree=off")

	// The defaults are the file's: worktree on, inject as worktree.
	if res := r.done(t, editOf(opAdd, r.repo2)); res.Mode.NoWorktree() || !res.Mode.Inject() {
		t.Fatalf("defaults: %+v", res.Mode)
	}
	if res := r.done(t, editOf(opAdd, r.plain, "worktree=off")); !res.Mode.NoWorktree() || res.Mode.Inject() {
		t.Fatalf("worktree=off: %+v", res.Mode)
	}
	r.done(t, editOf(opRm, r.plain))
	if res := r.done(t, editOf(opAdd, r.plain, "worktree=off", "inject=on")); !res.Mode.NoWorktree() || !res.Mode.Inject() {
		t.Fatalf("worktree=off inject=on: %+v", res.Mode)
	}
	if got := paths(r.config(t)); got != r.repo+","+r.repo2+","+r.plain {
		t.Fatalf("roots %s", got)
	}
}

func TestEditSetRoot(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	r.refused(t, editOf(opSet, r.repo2, "inject=off"), stRefused, "not a root")
	r.refused(t, editOf(opSet, r.repo), stRefused, "nothing to change")

	// What is not named keeps the value in effect: inject was on by default.
	if res := r.done(t, editOf(opSet, r.repo, "worktree=off")); !res.Mode.NoWorktree() || !res.Mode.Inject() {
		t.Fatalf("worktree=off: %+v", res.Mode)
	}
	if res := r.done(t, editOf(opSet, r.repo, "inject=off")); !res.Mode.NoWorktree() || res.Mode.Inject() {
		t.Fatalf("inject=off: %+v", res.Mode)
	}
	if res := r.done(t, editOf(opSet, r.repo, "worktree=on", "inject=on")); res.Mode.NoWorktree() || !res.Mode.Inject() {
		t.Fatalf("both on: %+v", res.Mode)
	}

	// Turning worktree on asks git; leaving it on does not.
	r.done(t, editOf(opAdd, r.plain, "worktree=off"))
	r.refused(t, editOf(opSet, r.plain, "worktree=on"), stRefused, r.plain)
	r.done(t, editOf(opSet, r.plain, "inject=on"))
	r.done(t, editOf(opSet, r.plain, "worktree=off"))
}

func TestEditRemoveRoot(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	r.refused(t, editOf(opRm, r.repo), stRefused, "only root")
	r.refused(t, editOf(opRm, r.repo2), stRefused, "not a root")
	r.done(t, editOf(opAdd, r.repo2))
	if res := r.done(t, editOf(opRm, r.repo)); string(res.Path) != r.repo {
		t.Fatalf("answered %s", res.Path)
	}
	if got := paths(r.config(t)); got != r.repo2 {
		t.Fatalf("roots %s", got)
	}
	// A root whose directory is gone can still be taken off.
	gone := cleanRoot(filepath.Join(t.TempDir(), "gone"))
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	r.done(t, editOf(opAdd, gone, "worktree=off"))
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	r.done(t, editOf(opRm, gone))
}

func TestEditMaxTasks(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	r.refused(t, maxEdit(0), stRefused, "1..8192")
	r.refused(t, maxEdit(8193), stRefused, "1..8192")
	for _, n := range []uint16{1, 8192} {
		if res := r.done(t, maxEdit(n)); res.MaxTasks != n || r.config(t).MaxTasks != int(n) || r.st.Load().MaxTasks != int(n) {
			t.Fatalf("max tasks %d: answered %d, file %d, in use %d", n, res.MaxTasks, r.config(t).MaxTasks, r.st.Load().MaxTasks)
		}
	}
}

func TestEditRefusesUnknownOperation(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	r.refused(t, editOf(protocol.RootsEditOp(9), r.repo), stRefused, "unknown operation")
}

// The opt-in is the file's own, as it is on disk now.
func TestEditNeedsRemoteEdit(t *testing.T) {
	r := newEditRig(t, "")
	r.refused(t, editOf(opAdd, r.repo2), stClosed, r.file)
	r.refused(t, maxEdit(3), stClosed, `"remote_edit": true`)
	r.put(t, `{"remote_edit": true, "roots":[{"path":`+quote(r.repo)+`}]}`)
	r.done(t, editOf(opAdd, r.repo2))
	r.put(t, `{"remote_edit": false, "roots":[{"path":`+quote(r.repo)+`}]}`)
	r.refused(t, maxEdit(3), stClosed, `"remote_edit": true`)
}

// An edit changes the file as it is on disk, not the state in use, and keeps
// every key it does not name.
func TestEditKeepsTheRestOfTheFile(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	update := `[{"target":"gate-1","argv":["/bin/true","x"]},{"target":"gate-1","name":"probe","restarts":false,"argv":["/bin/probe"]}]`
	r.put(t, `{"remote_edit": true, "max_tasks": 7, "update": `+update+`, "roots":[{"path":`+quote(r.repo)+`,"inject":false}]}`)
	before := r.config(t)
	r.done(t, editOf(opAdd, r.repo2))
	after := r.config(t)
	a, _ := json.Marshal(before.Update)
	b, _ := json.Marshal(after.Update)
	if string(a) != string(b) || len(after.Update) != 2 || after.MaxTasks != 7 || after.Roots[0].Inject {
		t.Fatalf("other keys changed:\n%s", r.bytes(t))
	}
}

func TestEditRefusesAFileThatDoesNotRead(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	r.put(t, `{"remote_edit": true, "roots":[`)
	r.refused(t, editOf(opAdd, r.repo2), stRefused, "does not read")
	if err := os.Remove(r.file); err != nil {
		t.Fatal(err)
	}
	if res := r.w.Edit(maxEdit(2), ""); res.Status != stRefused {
		t.Fatalf("missing file: %v", res.Status)
	}
	if _, err := os.Stat(r.file); err == nil {
		t.Fatal("the edit made a file")
	}
}

// Somebody saves the file between the edit's read and its write: theirs stays.
func TestEditRefusesWhenTheFileChangedMeanwhile(t *testing.T) {
	r := newEditRig(t, remoteEdit)
	theirs := `{"remote_edit": true, "max_tasks": 9, "roots":[{"path":` + quote(r.repo) + `}]}`
	read := r.w.Read
	r.w.Read = func(p string) ([]byte, error) {
		b, err := read(p)
		r.put(t, theirs)
		return b, err
	}
	res := r.w.Edit(editOf(opAdd, r.repo2), "")
	if res.Status != stRefused || !strings.Contains(string(res.Message), "meanwhile") {
		t.Fatalf("%v %s", res.Status, res.Message)
	}
	if r.bytes(t) != theirs {
		t.Fatalf("their save was overwritten:\n%s", r.bytes(t))
	}
	r.w.Read = read
	r.done(t, editOf(opAdd, r.repo2))
	if r.config(t).MaxTasks != 9 {
		t.Fatal("the retry lost their save")
	}
}

func TestEditKeepsModeAndSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes and unprivileged symlinks")
	}
	r := newEditRig(t, remoteEdit)
	target := filepath.Join(t.TempDir(), "real.json")
	if err := os.Rename(r.file, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, r.file); err != nil {
		t.Fatal(err)
	}
	r.done(t, maxEdit(5))
	if fi, err := os.Lstat(r.file); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v %v", fi, err)
	}
	if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v, want 0600", fi.Mode(), err)
	}
}

// A reason longer than the answer holds is cut, on a character.
func TestEditReasonIsBounded(t *testing.T) {
	res := rootsEditRefusal(stRefused, strings.Repeat("あ", 1000))
	if n := len(res.Message); n > protocol.MaxRootsEditMessageLen || n < protocol.MaxRootsEditMessageLen-6 || !strings.HasSuffix(string(res.Message), "あ…") {
		t.Fatalf("%d bytes ending %q", n, res.Message[max(n-8, 0):])
	}
}

// A runner started without --roots-file has no file to change.
func TestEditRootsWithoutARootsFile(t *testing.T) {
	reg := NewTaskRegistry()
	fs := &smallSender{max: 1200}
	reg.setSender(fs)
	reconnected := &smallSender{max: 1200}
	reg.setSender(reconnected) // a later connection: not where the answer goes
	(&Session{reg: reg, Sender: fs}).handleEditRoots(&protocol.EditRootsRequest{RequestId: 7, Edit: maxEdit(2)})
	if len(fs.sent) != 1 || len(reconnected.sent) != 0 {
		t.Fatalf("%d messages, %d on the later connection", len(fs.sent), len(reconnected.sent))
	}
	var m protocol.RunnerMessage
	if _, err := m.Decode(fs.sent[0][1:]); err != nil {
		t.Fatal(err)
	}
	v := m.RootsEdited()
	if v == nil || v.RequestId != 7 || v.Result.Status != stClosed || !strings.Contains(string(v.Result.Message), "--roots-file") {
		t.Fatalf("%+v", v)
	}
}
