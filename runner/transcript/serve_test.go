package transcript

import (
	"archive/tar"
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/claudedir"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// serve runs one request through Serve, as the helper binary does, and
// returns the decoded answer line and the bytes after it.
func serve(t *testing.T, req transcriptproto.Request, vars map[string]string) (transcriptproto.Response, []byte) {
	t.Helper()
	if req.V == 0 {
		req.V = transcriptproto.Version
	}
	line, _ := json.Marshal(req)
	var out bytes.Buffer
	if err := Serve(bytes.NewReader(append(line, '\n')), &out, env(vars)); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	return decodeAnswer(t, out.Bytes())
}

func decodeAnswer(t *testing.T, b []byte) (transcriptproto.Response, []byte) {
	t.Helper()
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		t.Fatalf("no answer line in %q", b)
	}
	var resp transcriptproto.Response
	if err := json.Unmarshal(b[:i], &resp); err != nil {
		t.Fatalf("answer %q: %v", b[:i], err)
	}
	if resp.V != transcriptproto.Version {
		t.Fatalf("answer version %d", resp.V)
	}
	return resp, b[i+1:]
}

// storeFixture is one store kind set up in temp dirs: its environment, the
// profile bins a runner would hand over, and a way to record a session.
type storeFixture struct {
	vars map[string]string
	bins []string
	// plant records session id as run in dir, with at least one file. It
	// returns false when the store cannot hold that id at all (an id that
	// cannot be a file name in a store that names files by id).
	plant func(t *testing.T, dir, id string) bool
}

// storeFixtures holds one fixture per store kind. TestEveryKindConforms walks
// Kinds, not this map, so a store added to New without a fixture here fails
// rather than going untested.
var storeFixtures = map[string]func(t *testing.T) *storeFixture{
	"claude": func(t *testing.T) *storeFixture {
		root := t.TempDir()
		return &storeFixture{vars: map[string]string{"CLAUDE_CONFIG_DIR": root}, plant: func(t *testing.T, dir, id string) bool {
			if strings.ContainsAny(id, `/\`) {
				return false
			}
			proj := filepath.Join(root, "projects", claudedir.ProjectDirName(dir))
			write(t, filepath.Join(proj, id+".jsonl"), `{"type":"user","cwd":"`+inJSON(dir)+`","timestamp":"2026-11-14T01:02:03.000Z"}`+"\n")
			if localID(id) {
				write(t, filepath.Join(proj, id, "subagents", "a.jsonl"), "sub\n")
			}
			return true
		}}
	},
	"codex": func(t *testing.T) *storeFixture {
		root := t.TempDir()
		n := 0
		return &storeFixture{vars: map[string]string{"CODEX_HOME": root}, plant: func(t *testing.T, dir, id string) bool {
			n++
			p := filepath.Join(root, "sessions", "2026", "11", "14", fmt.Sprintf("rollout-2026-11-14T00-00-%02d-x.jsonl", n))
			idj, _ := json.Marshal(id)
			write(t, p, `{"type":"session_meta","timestamp":"2026-11-14T00:00:00Z","payload":{"id":`+string(idj)+`,"cwd":"`+inJSON(dir)+`"}}`+"\n")
			return true
		}}
	},
	"pi": func(t *testing.T) *storeFixture {
		root := t.TempDir()
		n := 0
		return &storeFixture{vars: map[string]string{"PI_CODING_AGENT_SESSION_DIR": root}, plant: func(t *testing.T, dir, id string) bool {
			n++
			idj, _ := json.Marshal(id)
			write(t, filepath.Join(root, "--w--", fmt.Sprintf("2026-11-14_%02d.jsonl", n)),
				`{"type":"session","id":`+string(idj)+`,"cwd":"`+inJSON(dir)+`","timestamp":"2026-11-14T00:00:00Z"}`+"\n")
			return true
		}}
	},
	"kiro": func(t *testing.T) *storeFixture {
		root := t.TempDir()
		return &storeFixture{vars: map[string]string{"KIRO_HOME": root}, plant: func(t *testing.T, dir, id string) bool {
			if !localID(id) {
				return false // kiro names the session's directory by its id
			}
			d := filepath.Join(root, "sessions", "1dc903fcb6065588", id)
			write(t, filepath.Join(d, "session.json"), kiroMeta(id, dir))
			write(t, filepath.Join(d, "messages.jsonl"), `{"id":"m1"}`+"\n")
			return true
		}}
	},
	"harness-agent": func(t *testing.T) *storeFixture {
		state := t.TempDir()
		return &storeFixture{vars: map[string]string{"XDG_STATE_HOME": state}, plant: func(t *testing.T, dir, id string) bool {
			if !localID(id) {
				return false // the file's name is the id
			}
			write(t, filepath.Join(state, "harness", "harness-agent", id+".jsonl"), haLine(0, "session", `{"dir":"`+inJSON(dir)+`","model":"m"}`)+"\n")
			return true
		}}
	},
	"agy": func(t *testing.T) *storeFixture {
		needSqlite3(t)
		home := t.TempDir()
		root := filepath.Join(home, ".gemini", "antigravity-cli")
		db := filepath.Join(root, "conversation_summaries.db")
		write(t, filepath.Join(root, "conversations", ".keep"), "")
		sqlExec(t, db, agySchema)
		return &storeFixture{vars: map[string]string{"HOME": home, "USERPROFILE": home}, plant: func(t *testing.T, dir, id string) bool {
			if localID(id) {
				write(t, filepath.Join(root, "conversations", id+".db"), "x"+id)
			}
			sqlExec(t, db, `INSERT INTO conversation_summaries (conversation_id, last_modified_time, workspace_uris, last_user_input_time) VALUES (`+
				`'`+strings.ReplaceAll(id, "'", "''")+`', '2026-11-13 00:00:00+00:00', '["`+fileURI(dir)+`"]', '2026-11-13 00:00:00+00:00');`)
			return true
		}}
	},
	"opencode": func(t *testing.T) *storeFixture {
		if runtime.GOOS == "windows" {
			t.Skip("shell-script fake")
		}
		d := t.TempDir()
		list := filepath.Join(d, "list.json")
		bin := filepath.Join(d, "opencode")
		script := `#!/bin/sh
if [ "$1 $2" = "session list" ]; then cat '` + list + `'; exit 0; fi
if [ "$1 $2" = "session export" ]; then for id; do :; done; printf '{"id":"%s"}\n' "$id"; exit 0; fi
exit 9
`
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		return &storeFixture{bins: []string{"/x/opencode-in-podman.sh", bin}, plant: func(t *testing.T, dir, id string) bool {
			rows = append(rows, map[string]any{"id": id, "directory": dir, "created": 1, "updated": 2})
			b, _ := json.Marshal(rows)
			if err := os.WriteFile(list, b, 0o644); err != nil {
				t.Fatal(err)
			}
			return true
		}}
	},
}

// Every kind New knows answers the protocol the same way: only what was
// recorded in the directory asked about, every listed file readable with its
// exact size, the whole session as a tar of the listing, and nothing for a
// session recorded elsewhere, a name the listing did not produce, or an id a
// writable store could use to reach outside itself (final review of pillar B,
// Important 1). hostile_unix_test.go keeps the symlink cases per store.
func TestEveryKindConforms(t *testing.T) {
	for _, kind := range Kinds {
		t.Run(kind, func(t *testing.T) {
			mk, ok := storeFixtures[kind]
			if !ok {
				t.Fatalf("store %q has no fixture in storeFixtures: a store is not done until it conforms here", kind)
			}
			f := mk(t)
			dir, other := t.TempDir(), t.TempDir()
			stores := []transcriptproto.Store{{Kind: kind, Bins: f.bins}}
			ask := func(op transcriptproto.Op, session, file string) (transcriptproto.Response, []byte) {
				return serve(t, transcriptproto.Request{Op: op, Dir: dir, Session: session, File: file, Stores: stores}, f.vars)
			}
			f.plant(t, dir, "mine")
			f.plant(t, other, "theirs")
			var hostile []string
			for _, id := range []string{"..", "../x", "a/b"} {
				if f.plant(t, dir, id) {
					hostile = append(hostile, id)
				}
			}

			resp, _ := ask(transcriptproto.OpSessions, "", "")
			var got []string
			for _, s := range resp.Sessions {
				got = append(got, s.Agent+":"+s.ID)
			}
			if resp.Status != transcriptproto.StatusOK || strings.Join(got, ",") != kind+":mine" {
				t.Fatalf("sessions: %s %q %v, want %s:mine alone (hostile ids planted: %q)", resp.Status, resp.Message, got, kind, hostile)
			}

			resp, _ = ask(transcriptproto.OpFiles, "mine", "")
			if resp.Status != transcriptproto.StatusOK || len(resp.Files) == 0 {
				t.Fatalf("files: %s %q %v", resp.Status, resp.Message, resp.Files)
			}
			var listed []string
			for _, fl := range resp.Files {
				listed = append(listed, fl.Name)
				g, body := ask(transcriptproto.OpGet, "mine", fl.Name)
				if g.Status != transcriptproto.StatusOK || g.Size != int64(len(body)) {
					t.Fatalf("get %s: %s %q, size %d, %d bytes followed", fl.Name, g.Status, g.Message, g.Size, len(body))
				}
				if fl.SizeKnown && fl.Size != g.Size {
					t.Fatalf("get %s: %d bytes, the listing said %d", fl.Name, g.Size, fl.Size)
				}
			}

			g, body := ask(transcriptproto.OpGet, "mine", "")
			if g.Status != transcriptproto.StatusOK || g.Size != int64(len(body)) {
				t.Fatalf("whole session: %s %q, size %d, %d bytes followed", g.Status, g.Message, g.Size, len(body))
			}
			var inTar []string
			tr := tar.NewReader(bytes.NewReader(body))
			for {
				h, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				inTar = append(inTar, h.Name)
			}
			sort.Strings(listed)
			sort.Strings(inTar)
			if !slices.Equal(listed, inTar) {
				t.Fatalf("tar %v, listing %v", inTar, listed)
			}

			for _, op := range []transcriptproto.Op{transcriptproto.OpFiles, transcriptproto.OpGet} {
				for _, id := range append([]string{"theirs"}, hostile...) {
					if r, b := ask(op, id, ""); r.Status != transcriptproto.StatusNoSuchSession || len(b) != 0 {
						t.Fatalf("%s %q: %s, %d bytes; want no_such_session and nothing", op, id, r.Status, len(b))
					}
				}
			}
			if r, b := ask(transcriptproto.OpGet, "mine", "../theirs"); r.Status != transcriptproto.StatusNoSuchFile || len(b) != 0 {
				t.Fatalf("an unlisted name: %s, %d bytes", r.Status, len(b))
			}
		})
	}
}

// The kinds answer is exactly Kinds: agent-runner warns at startup about a
// profile naming anything else.
func TestServeKinds(t *testing.T) {
	resp, rest := serve(t, transcriptproto.Request{Op: transcriptproto.OpKinds}, nil)
	if resp.Status != transcriptproto.StatusOK || !slices.Equal(resp.Kinds, Kinds) || len(rest) != 0 {
		t.Fatalf("%+v, %d bytes after", resp, len(rest))
	}
}

// A request that is not this protocol is answered, not crashed on: the
// runner reports the message.
func TestServeBadRequests(t *testing.T) {
	for name, in := range map[string]string{
		"not json":        "hello\n",
		"empty":           "",
		"another version": `{"v":2,"op":"sessions"}` + "\n",
		"unknown op":      `{"v":1,"op":"delete"}` + "\n",
	} {
		var out bytes.Buffer
		if err := Serve(strings.NewReader(in), &out, env(nil)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		resp, rest := decodeAnswer(t, out.Bytes())
		if resp.Status != transcriptproto.StatusBadRequest || resp.Message == "" || len(rest) != 0 {
			t.Errorf("%s: %+v", name, resp)
		}
	}
	// The last line may come without its newline.
	var out bytes.Buffer
	if err := Serve(strings.NewReader(`{"v":1,"op":"kinds"}`), &out, env(nil)); err != nil {
		t.Fatal(err)
	}
	if resp, _ := decodeAnswer(t, out.Bytes()); resp.Status != transcriptproto.StatusOK {
		t.Fatalf("%+v", resp)
	}
}

// Kinds this helper does not know are skipped, as a runner's own filter
// skipped them; when no kind is left the answer says so, and the runner words
// it (a profile naming no store).
func TestServeUnknownKindsOnly(t *testing.T) {
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpSessions, Dir: t.TempDir(),
		Stores: []transcriptproto.Store{{Kind: "nope"}}}, nil)
	if resp.Status != transcriptproto.StatusNoStore {
		t.Fatalf("%+v", resp)
	}
	root := t.TempDir()
	dir := "/w/repo/.harness-worktrees/aaaa"
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"), `{"cwd":"`+inJSON(dir)+`"}`+"\n")
	resp, _ = serve(t, transcriptproto.Request{Op: transcriptproto.OpSessions, Dir: dir,
		Stores: []transcriptproto.Store{{Kind: "nope"}, {Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root})
	if resp.Status != transcriptproto.StatusOK || len(resp.Sessions) != 1 || resp.Message != "" {
		t.Fatalf("an unknown kind beside a known one: %+v", resp)
	}
}

// A store that cannot be read (agy, whose environment names no home) does
// not turn "not here" into store_error; a listing where no store answered
// is one (review of Tasks 2–4, I1).
func TestServeUnavailableStore(t *testing.T) {
	root := t.TempDir()
	dir := "/w/repo/.harness-worktrees/aaaa"
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"), `{"cwd":"`+inJSON(dir)+`"}`+"\n")
	both := []transcriptproto.Store{{Kind: "claude"}, {Kind: "agy"}}
	vars := map[string]string{"CLAUDE_CONFIG_DIR": root}
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpFiles, Dir: dir, Session: "nope", Stores: both}, vars)
	if resp.Status != transcriptproto.StatusNoSuchSession || !strings.Contains(resp.Message, "agy") {
		t.Fatalf("%+v, want no_such_session naming agy", resp)
	}
	resp, _ = serve(t, transcriptproto.Request{Op: transcriptproto.OpSessions, Dir: dir, Stores: both}, vars)
	if resp.Status != transcriptproto.StatusOK || len(resp.Sessions) != 1 || !strings.Contains(resp.Message, "agy") {
		t.Fatalf("%+v, want claude's row and a message naming agy", resp)
	}
	resp, _ = serve(t, transcriptproto.Request{Op: transcriptproto.OpSessions, Dir: dir, Stores: both[1:]}, vars)
	if resp.Status != transcriptproto.StatusStoreError {
		t.Fatalf("%+v, want store_error when no store answered", resp)
	}
	// With no session named, the newest is of the stores read: the store left
	// out may hold a newer one, so the answer names it rather than passing
	// another agent's session off as the task's newest.
	for _, op := range []transcriptproto.Op{transcriptproto.OpMessages, transcriptproto.OpTiming} {
		resp, _ = serve(t, transcriptproto.Request{Op: op, Dir: dir, Stores: both}, vars)
		if resp.Status != transcriptproto.StatusOK || resp.Session != "s1" || !strings.Contains(resp.Message, "agy") {
			t.Fatalf("%s: %+v, want claude's s1 and a message naming agy", op, resp)
		}
		resp, _ = serve(t, transcriptproto.Request{Op: op, Dir: dir, Stores: both[:1]}, vars)
		if resp.Status != transcriptproto.StatusOK || resp.Message != "" {
			t.Fatalf("%s: %+v, want no message when every store was read", op, resp)
		}
	}
}

// Sessions from several stores come oldest first; a store with no creation
// time (the zero time) sorts as the wire's u64 orders it, last.
func TestServeSessionsOrder(t *testing.T) {
	root := t.TempDir()
	codex := t.TempDir()
	dir := "/w/repo/.harness-worktrees/aaaa"
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "late.jsonl"), `{"cwd":"`+inJSON(dir)+`","timestamp":"2026-11-15T00:00:00Z"}`+"\n")
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "none.jsonl"), `{"cwd":"`+inJSON(dir)+`"}`+"\n")
	write(t, filepath.Join(codex, "sessions", "rollout-1.jsonl"), `{"type":"session_meta","timestamp":"2026-11-14T00:00:00Z","payload":{"id":"early","cwd":"`+inJSON(dir)+`"}}`+"\n")
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpSessions, Dir: dir,
		Stores: []transcriptproto.Store{{Kind: "claude"}, {Kind: "codex"}}},
		map[string]string{"CLAUDE_CONFIG_DIR": root, "CODEX_HOME": codex})
	var got []string
	for _, s := range resp.Sessions {
		got = append(got, s.ID)
	}
	// "none" has no timestamp: claude's store then dates it by its file's
	// mtime, which is now, so it sorts after the fixed dates.
	if strings.Join(got, ",") != "early,late,none" {
		t.Fatalf("order %v", got)
	}
}

// The opencode store runs the opencode the agent runs: the bin of a profile
// naming the store whose file is opencode itself. A sandbox wrapper names the
// same store but is not opencode, so it is never picked.
func TestAgentBinIsTheProfilesOpencode(t *testing.T) {
	wrapper := "/repo/scripts/sandbox/opencode-in-podman.sh"
	for _, tc := range []struct {
		name string
		bins []string
		want string
	}{
		{"wrapper only", []string{wrapper}, ""},
		{"wrapper first", []string{wrapper, "/home/u/.opencode/bin/opencode"}, "/home/u/.opencode/bin/opencode"},
		{"windows extension", []string{"/w/opencode.exe"}, "/w/opencode.exe"},
		{"none", nil, ""},
	} {
		if got := agentBin("opencode", tc.bins); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if got := agentBin("claude", tc.bins); got != "" {
			t.Errorf("%s: claude's store reads files, so no bin: %q", tc.name, got)
		}
	}
}

// countWriter counts and discards.
type countWriter int64

func (c *countWriter) Write(p []byte) (int, error) { *c += countWriter(len(p)); return len(p), nil }

// A large file and a large session's tar leave the helper as they are read,
// never held whole and never staged in the temp dir, which can be RAM (Review
// Focus 4; review of Tasks 2–4, I3).
func TestServeStreamsWithoutStaging(t *testing.T) {
	root := t.TempDir()
	tmp := t.TempDir()
	dir := "/w/repo/.harness-worktrees/aaaa"
	proj := filepath.Join(root, "projects", claudedir.ProjectDirName(dir))
	write(t, filepath.Join(proj, "big.jsonl"), `{"cwd":"`+inJSON(dir)+`"}`+"\n")
	write(t, filepath.Join(proj, "big", "tool-results", "huge.txt"), "")
	if err := os.Truncate(filepath.Join(proj, "big", "tool-results", "huge.txt"), 64<<20); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	for _, file := range []string{"big/tool-results/huge.txt", ""} {
		line, _ := json.Marshal(transcriptproto.Request{V: transcriptproto.Version, Op: transcriptproto.OpGet, Dir: dir,
			Session: "big", File: file, Stores: []transcriptproto.Store{{Kind: "claude"}}})
		pr, pw := io.Pipe()
		done := make(chan error, 1)
		go func() {
			err := Serve(bytes.NewReader(append(line, '\n')), pw, env(map[string]string{"CLAUDE_CONFIG_DIR": root}))
			pw.CloseWithError(err)
			done <- err
		}()
		br := bufio.NewReader(pr)
		hdr, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		if es, _ := os.ReadDir(tmp); len(es) != 0 {
			t.Errorf("%q: %d file(s) staged in the temp dir before streaming", file, len(es))
		}
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		var n countWriter
		if _, err := io.Copy(&n, br); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var resp transcriptproto.Response
		_ = json.Unmarshal(hdr, &resp)
		if resp.Status != transcriptproto.StatusOK || resp.Size != int64(n) || n < 64<<20 {
			t.Fatalf("%q: %+v, %d bytes followed", file, resp, n)
		}
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 8<<20 {
			t.Fatalf("%q: allocated %d bytes for %d: held, not streamed", file, grew, n)
		}
	}
}

// The helper binary is what the runner starts: built and run once, it speaks
// the protocol on its stdio, so the runner's tests (which run Serve in a test
// binary) and cmd/harness-transcript cannot drift apart.
func TestHelperBinarySpeaksTheProtocol(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the helper")
	}
	bin := filepath.Join(t.TempDir(), "harness-transcript")
	if runtime.GOOS == "windows" {
		bin += ".exe" // what makes a file an executable there
	}
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/harness-transcript").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	root := t.TempDir()
	dir := "/w/repo/.harness-worktrees/aaaa"
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"), `{"cwd":"`+inJSON(dir)+`"}`+"\nBODY\n")
	line, _ := json.Marshal(transcriptproto.Request{V: transcriptproto.Version, Op: transcriptproto.OpGet, Dir: dir,
		Session: "s1", File: "s1.jsonl", Stores: []transcriptproto.Store{{Kind: "claude"}}})
	cmd := exec.Command(bin)
	cmd.Stdin = bytes.NewReader(append(line, '\n'))
	cmd.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+root)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v", err)
	}
	resp, body := decodeAnswer(t, out)
	if resp.Status != transcriptproto.StatusOK || resp.Size != int64(len(body)) || !strings.Contains(string(body), "BODY") {
		t.Fatalf("%+v %q", resp, body)
	}
	v, err := exec.Command(bin, "--version").Output()
	if err != nil || strings.TrimSpace(string(v)) != fmt.Sprint(transcriptproto.Version) {
		t.Fatalf("--version: %q %v", v, err)
	}
}
