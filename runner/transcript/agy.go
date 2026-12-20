package transcript

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// sqlite3Bin reads agy's index (operator, 2026-11-15: the sqlite3 CLI rather
// than a Go SQLite module); a variable so a test can take it away.
var sqlite3Bin = "sqlite3"

// agyIndexTimeout bounds one read of the index, as opencodeListTimeout does
// for opencode's listing.
const agyIndexTimeout = 30 * time.Second

// agyBusyTimeout is how long sqlite3 waits on a lock another reader holds.
// agy's databases are WAL; a reader opening one while no connection holds it
// rebuilds the -shm index under an exclusive lock, and sqlite3 without a busy
// timeout fails at once with "database is locked". The WebUI asks for a
// task's last message and its timing together, so two helpers read at once
// (measured 2026-12-21, six parallel reads of one conversation fifteen times:
// 3 of 90 failed without it, 0 of 90 with it).
const agyBusyTimeout = 10 * time.Second

// agySQLite runs sqlite3 read-only on db with sql, waiting out another
// reader's lock (agyBusyTimeout); opts go before the database, as sqlite3
// reads them. Every read of agy's store goes through here.
func agySQLite(ctx context.Context, db, sql string, opts ...string) *exec.Cmd {
	args := append([]string{"-readonly", "-cmd", fmt.Sprintf(".timeout %d", agyBusyTimeout.Milliseconds())}, opts...)
	return hostcmd.CommandContext(ctx, sqlite3Bin, append(args, db, sql)...)
}

// agyStore reads agy's store, ~/.gemini/antigravity-cli (B-F8): one SQLite
// file per conversation under conversations/, its brain/<id>/ beside them,
// and the conversation→workspace index conversation_summaries.db (B-F10).
//
// What this knows about agy's layout — those names, the table and its
// columns — is agy's private format. When agy changes it the transcript
// helper needs a matching change, so a store that exists but no longer reads
// as expected is an error naming what is missing, never an empty list.
type agyStore struct{ root string }

func newAgy(getenv func(string) string) (Store, error) {
	home := getenv("HOME")
	if runtime.GOOS == "windows" {
		home = getenv("USERPROFILE")
	}
	if home == "" {
		return nil, errors.New("no home directory in the agent's environment")
	}
	return &agyStore{root: filepath.Join(home, ".gemini", "antigravity-cli")}, nil
}

func (s *agyStore) Agent() string { return "agy" }

type agyRow struct {
	ID        string `json:"conversation_id"`
	Workspace string `json:"workspace_uris"`
	Modified  string `json:"last_modified_time"`
	// Parent is the conversation that started this one as a subagent; empty
	// for a top-level conversation.
	Parent  string `json:"parent_conversation_id"`
	updated time.Time
}

// index reads agy's whole conversation index. It is read whole and matched
// in Go, so no caller's path reaches the SQL.
func (s *agyStore) index() ([]agyRow, error) {
	if _, err := os.Stat(s.root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil // agy never ran on this host
	}
	index := filepath.Join(s.root, "conversation_summaries.db")
	if _, err := os.Stat(index); err != nil {
		return nil, fmt.Errorf("%s: %v (agy's layout differs from what this transcript helper reads)", index, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), agyIndexTimeout)
	defer cancel()
	cmd := agySQLite(ctx, index,
		"SELECT conversation_id, workspace_uris, last_modified_time, parent_conversation_id FROM conversation_summaries", "-json")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("sqlite3 %s: %v: %s", index, err, strings.TrimSpace(stderr.String()))
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil // an empty index prints nothing
	}
	var all []agyRow
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("sqlite3 %s: %v", index, err)
	}
	return all, nil
}

// rows reads the conversations whose workspace is dir.
func (s *agyStore) rows(dir string) ([]agyRow, error) {
	all, err := s.index()
	if err != nil {
		return nil, err
	}
	m := newAgyMatch(s, all, dir)
	var mine []agyRow
	for _, r := range all {
		ok, err := m.match(r.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		r.updated, _ = time.Parse("2006-01-02 15:04:05.999999999-07:00", r.Modified)
		mine = append(mine, r)
	}
	return mine, nil
}

// agyMatch decides which conversations belong to dir. agy leaves
// workspace_uris empty for some conversations. Reproduced 2026-12-10 on agy
// 1.5.27 with the preset's --prompt-interactive: in a directory agy has not
// yet been told to trust, it creates the conversation while its trust dialog
// is still up, and workspace_uris stays empty after the dialog is answered;
// the next conversation there, started trusted, has it. Every harness worktree
// is new, so a task's first agy conversation is one of these. The subagent
// rows seen (all of one such conversation) were empty too. For those it falls
// back, in order, to
//
//   - the parent conversation (parent_conversation_id): a subagent belongs to
//     the directory its parent belongs to;
//   - the conversation's own steps, which name the directory it worked in
//     (agyBodyNames).
//
// A workspace_uris that names a directory decides alone, whatever the steps
// say.
type agyMatch struct {
	s    *agyStore
	dir  string
	byID map[string]agyRow
	memo map[string]bool
	busy map[string]bool // the parent chain being resolved, against a cycle
}

func newAgyMatch(s *agyStore, all []agyRow, dir string) *agyMatch {
	m := &agyMatch{s: s, dir: dir, byID: make(map[string]agyRow, len(all)),
		memo: map[string]bool{}, busy: map[string]bool{}}
	for _, r := range all {
		m.byID[r.ID] = r
	}
	return m
}

func (m *agyMatch) match(id string) (bool, error) {
	if v, ok := m.memo[id]; ok {
		return v, nil
	}
	r, ok := m.byID[id]
	if !ok || !localID(id) || m.busy[id] {
		return false, nil
	}
	m.busy[id] = true
	defer delete(m.busy, id)
	var v bool
	switch {
	case !agyNoWorkspace(r.Workspace):
		v = agyWorkspaceIs(r.Workspace, m.dir)
	case r.Parent != "" && m.byID[r.Parent].ID != "":
		var err error
		if v, err = m.match(r.Parent); err != nil {
			return false, err
		}
	default:
		body, err := m.s.body(id)
		if err != nil {
			return false, err
		}
		v = agyBodyNames(body, m.dir, m.s.root, runtime.GOOS == "windows")
	}
	m.memo[id] = v
	return v, nil
}

// agyNoWorkspace reports whether a workspace_uris value names no directory at
// all: empty, or an empty array.
func agyNoWorkspace(uris string) bool {
	var list []string
	return strings.TrimSpace(uris) == "" || (json.Unmarshal([]byte(uris), &list) == nil && len(list) == 0)
}

// agyBodyLimit bounds how much of one conversation's steps is read to find
// its directory. It counts hex text, so half of it is payload: 8 MiB, where
// the largest conversation measured with no workspace (2026-12-10) was
// 2.8 MiB in all.
const agyBodyLimit = 16 << 20

// body reads a conversation's step payloads, each followed by a NUL so a path
// cannot run from one step into the next. A conversation whose .db is not
// there has no steps to read; one whose .db does not read as agy's layout is
// an error, as the index is.
func (s *agyStore) body(id string) ([]byte, error) {
	rel := "conversations/" + id + ".db"
	if _, ok := lstatRegular(s.root, rel); !ok {
		return nil, nil
	}
	db := filepath.Join(s.root, filepath.FromSlash(rel))
	ctx, cancel := context.WithTimeout(context.Background(), agyIndexTimeout)
	defer cancel()
	cmd := agySQLite(ctx, db, "SELECT hex(step_payload) FROM steps ORDER BY idx", "-noheader", "-list")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("sqlite3 %s: %v", db, err)
	}
	text, rerr := io.ReadAll(io.LimitReader(pipe, agyBodyLimit))
	cut := len(text) == agyBodyLimit
	if cut {
		cancel() // what is left is past the bound: stop sqlite3 instead of reading it
	}
	werr := cmd.Wait()
	if !cut && (werr != nil || rerr != nil) {
		return nil, fmt.Errorf("sqlite3 %s: %v: %s", db, errors.Join(werr, rerr), strings.TrimSpace(stderr.String()))
	}
	lines := bytes.Split(text, []byte("\n"))
	if cut {
		lines = lines[:len(lines)-1] // cut short mid-step
	}
	var out []byte
	for _, l := range lines {
		l = bytes.TrimSpace(l)
		if len(l) == 0 {
			continue
		}
		b := make([]byte, hex.DecodedLen(len(l)))
		if _, err := hex.Decode(b, l); err != nil {
			return nil, fmt.Errorf("sqlite3 %s: step_payload: %v", db, err)
		}
		out = append(append(out, b...), 0)
	}
	return out, nil
}

// agyBodyNames reports whether body — a conversation's steps — worked in dir.
// The steps carry no field naming the working directory (agy 1.5.27); the
// directory shows up in command output (pwd, PWD=) and in the paths of every
// file read or written under it. But other directories show up too: a
// `git worktree list` names every sibling worktree. So dir must be named more
// often than any other directory beside it (same parent), counting whole path
// components only: dir /w/abc is not named by /w/abcd, which counts for abcd.
// Paths inside agy's own store (root) are not counted: a conversation names
// its own brain/ files there, and the store may sit beside dir (both under
// $HOME). Every one of the runner's worktrees named anywhere in the steps —
// a .harness-worktrees/<w> (worktree.go) under any repo — is a rival too, and
// a path from dir on into one counts for that worktree, not for dir: a
// --no-worktree task runs in a repo (or a directory holding repos), and its
// worktree tasks' conversations name the repo too (the harness prompt's
// "Repo:" line) but name their worktree far more often; and a conversation in
// one repo's worktree that names another repo's worktree once is not that
// worktree's.
func agyBodyNames(body []byte, dir, root string, windows bool) bool {
	parents, name := agyPathForms(dir, windows)
	if name == "" {
		return false
	}
	var skip [][]byte
	if rootParents, rootName := agyPathForms(root, windows); rootName != "" {
		for _, p := range rootParents {
			skip = append(skip, []byte(p+rootName))
		}
	}
	if windows {
		body = bytes.ToLower(body)
	}
	own, rivals := 0, map[string]int{}
	for _, p := range parents {
		for rest := body; ; {
			i := bytes.Index(rest, []byte(p))
			if i < 0 {
				break
			}
			at := rest[i:]
			rest = rest[i+len(p):]
			if agyNamesPath(at, skip) {
				continue
			}
			if agyNamesPath(rest, [][]byte{[]byte(name)}) {
				path := rest[len(name):]
				if !bytes.Contains(path[:agyPathLen(path)], agyWorktrees(p)) {
					own++ // a path on into a worktree is counted for that worktree, below
				}
			} else if n := agyComponentLen(rest); n > 0 {
				rivals[string(rest[:n])]++
			}
		}
		// Every worktree named anywhere, by its name: a task id, which no
		// other worktree in any repo shares.
		for rest := body; ; {
			i := bytes.Index(rest, agyWorktrees(p))
			if i < 0 {
				break
			}
			rest = rest[i+len(agyWorktrees(p)):]
			if n := agyComponentLen(rest); n > 0 && string(rest[:n]) != name {
				rivals[".harness-worktrees/"+string(rest[:n])]++
			}
		}
	}
	if own == 0 {
		return false
	}
	for _, c := range rivals {
		if c >= own {
			return false
		}
	}
	return true
}

// agyPathForms splits dir into the spellings of its parent a body may use —
// each ending in its separator — and its last component. On Windows a path
// may be written with \, with /, or JSON-escaped with \\, and in any case
// (lowercased here; the caller lowercases the body to match).
func agyPathForms(dir string, windows bool) (parents []string, name string) {
	if !windows {
		dir = filepath.Clean(dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, "" // the root names no directory of its own
		}
		return []string{strings.TrimSuffix(parent, "/") + "/"}, filepath.Base(dir)
	}
	dir = strings.ToLower(strings.TrimSuffix(cleanSlash(strings.ReplaceAll(dir, `\`, "/")), "/"))
	i := strings.LastIndex(dir, "/")
	if i < 0 || i == len(dir)-1 {
		return nil, ""
	}
	parent := dir[:i]
	return []string{
		parent + "/",
		strings.ReplaceAll(parent, "/", `\`) + `\`,
		strings.ReplaceAll(parent, "/", `\\`) + `\\`,
	}, dir[i+1:]
}

// agyWorktrees is the runner's worktree directory (worktree.go) between two
// separators, as the parent form p spells them.
func agyWorktrees(p string) []byte {
	return []byte(agySep(p) + ".harness-worktrees" + agySep(p))
}

// agySep is the separator a parent form from agyPathForms ends in.
func agySep(parent string) string {
	if strings.HasSuffix(parent, `\\`) {
		return `\\`
	}
	return parent[len(parent)-1:]
}

// agyNamesPath reports whether b starts with one of the paths followed by the
// end of that path component.
func agyNamesPath(b []byte, paths [][]byte) bool {
	for _, p := range paths {
		if bytes.HasPrefix(b, p) && agyComponentEnds(b[len(p):]) {
			return true
		}
	}
	return false
}

// agyNameByte reports whether c can continue a path component as text writes
// one. A space cannot, nor can a byte past ASCII, though a name may hold
// either: a space ends a path in text far more often (`git worktree list`,
// prose), and so does a byte past ASCII — the steps are protobuf, whose next
// field tag follows a string directly, and Japanese prose runs on from a path
// with no space. A name holding one still counts for itself, being matched
// whole; only its rivals are cut short at it.
func agyNameByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		strings.IndexByte("-_.~+@", c) >= 0
}

// agyComponentEnds reports whether a path component ends where b starts. A
// '.' with no name byte after it ends a sentence, not the name.
func agyComponentEnds(b []byte) bool {
	return len(b) == 0 || !agyNameByte(b[0]) || b[0] == '.' && (len(b) == 1 || !agyNameByte(b[1]))
}

// agyPathLen is the length of the path b starts with: path components and the
// separators between them.
func agyPathLen(b []byte) int {
	n := 0
	for n < len(b) && (b[n] == '/' || b[n] == '\\' || !agyComponentEnds(b[n:])) {
		n++
	}
	return n
}

// agyComponentLen is the length of the path component b starts with.
func agyComponentLen(b []byte) int {
	n := 0
	for n < len(b) && !agyComponentEnds(b[n:]) {
		n++
	}
	return n
}

// agyWorkspaceIs reports whether a workspace_uris value — a JSON array of
// file URIs, empty for a conversation with no workspace — names dir. The
// first URI is the conversation's own workspace; later ones are directories
// added to it (agy --add-dir), which do not make it that directory's session.
func agyWorkspaceIs(uris, dir string) bool {
	var list []string
	if uris == "" || json.Unmarshal([]byte(uris), &list) != nil || len(list) == 0 {
		return false
	}
	u, err := url.Parse(list[0])
	if err != nil || u.Scheme != "file" {
		return false
	}
	p := u.Path
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' { // file:///C:/x on Windows
		p = p[1:]
	}
	return SamePath(filepath.FromSlash(p), dir)
}

// find decides id alone (and its parents), so opening one conversation reads
// no other conversation's steps.
func (s *agyStore) find(dir, id string) error {
	all, err := s.index()
	if err != nil {
		return err
	}
	ok, err := newAgyMatch(s, all, dir).match(id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoSession
	}
	return nil
}

// files lists a conversation's files relative to the store's root: its .db
// and the -wal / -shm beside it, and everything under brain/<id>/ (B-F1a).
func (s *agyStore) files(id string) []File {
	var rel []string
	for _, suffix := range []string{".db", ".db-wal", ".db-shm"} {
		rel = append(rel, "conversations/"+id+suffix)
	}
	rel = append(rel, walkRegular(s.root, "brain/"+id)...)
	var out []File
	for _, r := range rel {
		fi, ok := lstatRegular(s.root, r)
		if !ok {
			continue
		}
		out = append(out, File{Name: r, Size: fi.Size(), SizeKnown: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *agyStore) Sessions(dir string) ([]Session, error) {
	rows, err := s.rows(dir)
	if err != nil {
		return nil, err
	}
	out := make([]Session, 0, len(rows))
	for _, r := range rows {
		// The index keeps no creation time; Created stays zero (shown "-").
		row := Session{Agent: "agy", ID: r.ID, Updated: r.updated, SizeKnown: true}
		var newest time.Time
		for _, f := range s.files(r.ID) {
			row.Size += f.Size
			if fi, ok := lstatRegular(s.root, f.Name); ok && fi.ModTime().After(newest) {
				newest = fi.ModTime()
			}
		}
		// agy writes a zero time for some conversations; its files know better.
		if row.Updated.Year() <= 1 {
			row.Updated = newest
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.Before(out[j].Updated) })
	return out, nil
}

func (s *agyStore) Files(dir, id string) ([]File, error) {
	if err := s.find(dir, id); err != nil {
		return nil, err
	}
	return s.files(id), nil
}

func (s *agyStore) Open(dir, id, name string) (io.ReadCloser, error) {
	if err := s.find(dir, id); err != nil {
		return nil, err
	}
	for _, f := range s.files(id) {
		if f.Name == name {
			fh, _, err := openRegular(s.root, name)
			if err != nil {
				return nil, ErrNoFile
			}
			return fh, nil
		}
	}
	return nil, ErrNoFile
}
