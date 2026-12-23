package transcript

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/claudedir"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

func askUsage(t *testing.T, req transcriptproto.Request, vars map[string]string) *transcriptproto.Usage {
	t.Helper()
	req.Op = transcriptproto.OpUsage
	resp, rest := serve(t, req, vars)
	if resp.Status != transcriptproto.StatusOK || resp.Usage == nil || len(rest) != 0 {
		t.Fatalf("status %s %q, usage %v, %d bytes after", resp.Status, resp.Message, resp.Usage, len(rest))
	}
	return resp.Usage
}

// usageText is one line per row: agent/id model[*subagent] requests input
// output cacheRead cacheCreation, and the cost line.
func usageText(u *transcriptproto.Usage) string {
	var b strings.Builder
	for _, s := range u.Sessions {
		if s.Unsupported {
			fmt.Fprintf(&b, "%s/%s unsupported\n", s.Agent, s.ID)
			continue
		}
		for _, r := range s.Rows {
			sub := ""
			if r.Subagent {
				sub = "*"
			}
			fmt.Fprintf(&b, "%s/%s %s%s %d %d %d %d %d\n", s.Agent, s.ID, r.Model, sub, r.Requests, r.Input, r.Output, r.CacheRead, r.CacheCreation)
		}
		if s.CostMicroUSD != nil {
			fmt.Fprintf(&b, "%s/%s cost %d partial=%v\n", s.Agent, s.ID, *s.CostMicroUSD, s.CostPartial)
		}
	}
	return b.String()
}

func wantUsage(t *testing.T, what string, u *transcriptproto.Usage, want ...string) {
	t.Helper()
	if got := usageText(u); got != strings.Join(want, "\n")+"\n" {
		t.Errorf("%s:\n%s\nwant\n%s", what, got, strings.Join(want, "\n"))
	}
}

type claudeUsageFixture struct {
	dir, root, projects string
	vars                map[string]string
	stores              []transcriptproto.Store
}

func newClaudeUsage(t *testing.T) *claudeUsageFixture {
	f := &claudeUsageFixture{dir: t.TempDir(), root: t.TempDir()}
	f.projects = filepath.Join(f.root, "projects", claudedir.ProjectDirName(f.dir))
	f.vars = map[string]string{"CLAUDE_CONFIG_DIR": f.root}
	f.stores = []transcriptproto.Store{{Kind: "claude"}}
	return f
}

func (f *claudeUsageFixture) user(sec int) string {
	return fmt.Sprintf(`{"type":"user","timestamp":"2026-12-23T00:00:%02dZ","cwd":"%s","message":{"role":"user","content":"go"}}`, sec, inJSON(f.dir))
}

func (f *claudeUsageFixture) reply(id, model string, in, out, cr, cc int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-23T00:00:30Z","cwd":"%s","message":{"id":"%s","model":"%s","role":"assistant","content":[],"usage":{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}}}`,
		inJSON(f.dir), id, model, in, out, cr, cc)
}

func costState(usd float64, output int) string {
	return fmt.Sprintf(`{"type":"cost-state","totalCostUSD":%g,"hasUnknownModelCost":false,"modelUsage":{"m1":{"outputTokens":%d}}}`, usd, output)
}

func derivedFrom(pairs ...string) string {
	var s []string
	for i := 0; i < len(pairs); i += 2 {
		s = append(s, fmt.Sprintf(`{"type":"claude_code_session","id":"%s","via":"%s"}`, pairs[i], pairs[i+1]))
	}
	return `{"type":"derived-from","v":1,"sessions":[` + strings.Join(s, ",") + `]}`
}

func jl(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

// One request is one count however many lines carry it; a subagent's is kept
// apart; an entry claude wrote itself is no request; a last line still being
// written waits for the next read.
func TestClaudeUsageCountsARequestOnce(t *testing.T) {
	f := newClaudeUsage(t)
	main := filepath.Join(f.projects, "s1.jsonl")
	partial := f.reply("r3", "m1", 1000, 1000, 1000, 1000)
	write(t, main, jl(f.user(0),
		f.reply("r1", "m1", 1, 2, 3, 4), f.reply("r1", "m1", 1, 20, 3, 4), // the later line has the full output
		f.reply("", claudeSynthetic, 9, 9, 9, 9),
		f.reply("r2", "m2", 10, 20, 30, 40),
		costState(0.5, 22),
	)+partial[:len(partial)-9])
	write(t, filepath.Join(f.projects, "s1", "subagents", "agent-a.jsonl"),
		jl(strings.Replace(f.reply("q1", "m1", 5, 6, 7, 8), `"type":"assistant"`, `"type":"assistant","isSidechain":true`, 1)))
	wantUsage(t, "session", askUsage(t, transcriptproto.Request{Dir: f.dir, Stores: f.stores}, f.vars),
		"claude/s1 m1 1 1 20 3 4", "claude/s1 m2 1 10 20 30 40", "claude/s1 m1* 1 5 6 7 8",
		"claude/s1 cost 500000 partial=true") // the report covers 22 of 46 output tokens
}

// A fork copies its parent's records and starts its cost at the parent's: both
// count once, in the parent, whichever id sorts first.
func TestClaudeUsageForkCountsOnce(t *testing.T) {
	for _, parent := range []string{"a", "z"} {
		f := newClaudeUsage(t)
		first := []string{f.user(0), f.reply("r1", "m1", 1, 2, 3, 4)}
		write(t, filepath.Join(f.projects, parent+".jsonl"), jl(append(first, costState(0.5, 2))...))
		write(t, filepath.Join(f.projects, "k.jsonl"), jl(append(append([]string{}, first...),
			derivedFrom(parent, "resume", "k", "compact"), f.reply("r2", "m1", 10, 20, 30, 40), costState(0.75, 22))...))
		// /clear starts a session's cost anew.
		write(t, filepath.Join(f.projects, "later.jsonl"), jl(f.user(9), derivedFrom("k", "clear"),
			f.reply("r3", "m1", 5, 5, 5, 5), costState(0.1, 5)))
		p := []string{"claude/" + parent + " m1 1 1 2 3 4", "claude/" + parent + " cost 500000 partial=false"}
		k := []string{"claude/k m1 1 10 20 30 40", "claude/k cost 250000 partial=false"}
		l := []string{"claude/later m1 1 5 5 5 5", "claude/later cost 100000 partial=false"}
		wantUsage(t, "directory, parent "+parent, askUsage(t, transcriptproto.Request{Dir: f.dir, Stores: f.stores}, f.vars),
			append(append(p, k...), l...)...)
		// The fork named alone leaves the parent's out of it too.
		wantUsage(t, "fork alone, parent "+parent, askUsage(t, transcriptproto.Request{Dir: f.dir, Session: "k", Stores: f.stores}, f.vars), k...)
		// Without its parent's transcript the copies are all there is, and how
		// much of the cost is the parent's cannot be told.
		if err := os.Remove(filepath.Join(f.projects, parent+".jsonl")); err != nil {
			t.Fatal(err)
		}
		wantUsage(t, "parent gone", askUsage(t, transcriptproto.Request{Dir: f.dir, Session: "k", Stores: f.stores}, f.vars),
			"claude/k m1 2 11 22 33 44")
	}
}

// Read on from an earlier answer's state, the sum is that of one whole read,
// a transcript deleted since still counts, and one replaced is read again.
func TestUsageReadsOnFromItsState(t *testing.T) {
	f := newClaudeUsage(t)
	s1, s2 := filepath.Join(f.projects, "s1.jsonl"), filepath.Join(f.projects, "s2.jsonl")
	next := f.reply("r2", "m1", 10, 20, 30, 40)
	write(t, s1, jl(f.user(0), f.reply("r1", "m1", 1, 2, 3, 4))+next[:50])
	req := transcriptproto.Request{Dir: f.dir, Stores: f.stores}
	u := askUsage(t, req, f.vars)
	wantUsage(t, "first", u, "claude/s1 m1 1 1 2 3 4")

	write(t, s1, jl(f.user(0), f.reply("r1", "m1", 1, 2, 3, 4), next, f.reply("r2", "m1", 10, 25, 30, 40)))
	write(t, s2, jl(f.user(5), f.reply("r2", "m1", 10, 25, 30, 40), f.reply("r3", "m1", 1, 1, 1, 1)))
	want := []string{"claude/s1 m1 2 11 27 33 44", "claude/s2 m1 1 1 1 1 1"}
	req.State = u.State
	u = askUsage(t, req, f.vars)
	wantUsage(t, "read on", u, want...)
	wantUsage(t, "whole", askUsage(t, transcriptproto.Request{Dir: f.dir, Stores: f.stores}, f.vars), want...)

	// It reads on, not over: with the file's old part unreadable as JSON but
	// its head and length kept, the totals stand.
	req.State = u.State
	b, err := os.ReadFile(s2)
	if err != nil {
		t.Fatal(err)
	}
	cut := len(f.user(5)) + 1
	if cut < usageHeadMax {
		cut = min(usageHeadMax, len(b))
	}
	for i := cut; i < len(b); i++ {
		b[i] = ' '
	}
	write(t, s2, string(b)+jl("", f.reply("r4", "m1", 2, 2, 2, 2)))
	if err := os.Remove(s1); err != nil {
		t.Fatal(err)
	}
	wantUsage(t, "gone and grown", askUsage(t, req, f.vars), want[0], "claude/s2 m1 2 3 3 3 3")

	write(t, s2, jl(f.user(6), f.reply("r9", "m1", 7, 7, 7, 7)))
	wantUsage(t, "replaced", askUsage(t, req, f.vars), "claude/s2 m1 1 7 7 7 7")
	req.State = json.RawMessage(`{"v":99,"s":{}}`)
	wantUsage(t, "another helper's state", askUsage(t, req, f.vars), "claude/s2 m1 1 7 7 7 7")
}

func codexCount(sec float64, total, in, cached, out int) string {
	ms := int(sec * 1000)
	return fmt.Sprintf(`{"timestamp":"2026-12-23T01:00:%02d.%03dZ","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1,"total_tokens":%d},"last_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"cache_write_input_tokens":0,"output_tokens":%d,"total_tokens":%d}}}}`,
		ms/1000, ms%1000, total, in, cached, out, in+out)
}

// codex: input leaves out the cached part, a repeated event is not a request,
// a running total that starts over loses nothing, a subagent's session is part
// of its root, a fork's copied events are its parent's.
func TestCodexUsage(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	meta := func(id, extra string) string {
		return `{"timestamp":"2026-12-23T01:00:00Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"` + inJSON(dir) + `"` + extra + `}}`
	}
	model := func(m string) string {
		return `{"timestamp":"2026-12-23T01:00:00Z","type":"turn_context","payload":{"model":"` + m + `"}}`
	}
	put := func(id string, lines ...string) {
		write(t, filepath.Join(home, "sessions", "2026", "rollout-x-"+id+".jsonl"), jl(lines...))
	}
	put("root", meta("root", `,"source":"cli"`), model("g1"),
		codexCount(5, 110, 100, 60, 10), codexCount(6, 110, 100, 60, 10),
		codexCount(7, 55, 50, 0, 5)) // the running total started over
	put("sub", meta("sub", `,"session_id":"root","source":{"subagent":{"other":"guardian"}}`), model("g2"), codexCount(5, 11, 10, 4, 1))
	put("lone", meta("lone", `,"session_id":"elsewhere","source":{"subagent":"review"}`), model("g2"), codexCount(5, 3, 2, 1, 1))
	put("fork", meta("fork", `,"forked_from_id":"root","source":"cli"`), model("g1"),
		codexCount(0.1, 110, 100, 60, 10), codexCount(0.2, 55, 50, 0, 5), codexCount(12, 62, 6, 1, 1))
	// One session codex went on with in a second file.
	write(t, filepath.Join(home, "sessions", "2026", "rollout-y-root.jsonl"),
		jl(meta("root", `,"source":"cli"`), model("g1"), codexCount(9, 200, 3, 2, 1)))
	vars := map[string]string{"CODEX_HOME": home}
	stores := []transcriptproto.Store{{Kind: "codex"}}
	root := []string{"codex/root g1 3 91 16 62 0", "codex/root g2* 1 6 1 4 0"}
	wantUsage(t, "directory", askUsage(t, transcriptproto.Request{Dir: dir, Stores: stores}, vars),
		"codex/fork g1 1 5 1 1 0", "codex/lone g2 1 1 1 1 0", root[0], root[1])
	wantUsage(t, "root alone", askUsage(t, transcriptproto.Request{Dir: dir, Session: "root", Stores: stores}, vars), root...)
	u := askUsage(t, transcriptproto.Request{Dir: dir, Newest: true, Stores: stores}, vars)
	if len(u.Sessions) != 1 {
		t.Errorf("newest: %d sessions, want 1", len(u.Sessions))
	}
}

// Asked for the newest session only, a subagent's session stands for the one
// that started it.
func TestUsageNewestIsNotASubagent(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	put := func(id, extra string) {
		write(t, filepath.Join(home, "sessions", "rollout-"+id+".jsonl"), jl(
			`{"timestamp":"2026-12-23T01:00:00Z","type":"session_meta","payload":{"id":"`+id+`","cwd":"`+inJSON(dir)+`"`+extra+`}}`,
			codexCount(5, 3, 2, 1, 1)))
	}
	put("other", "")
	put("root", "")
	put("sub", `,"session_id":"root","source":{"subagent":"review"}`)
	for i, id := range []string{"other", "root", "sub"} {
		at := time.Unix(int64(2_000_000_000+i), 0)
		if err := os.Chtimes(filepath.Join(home, "sessions", "rollout-"+id+".jsonl"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	wantUsage(t, "newest", askUsage(t, transcriptproto.Request{Dir: dir, Newest: true, Stores: []transcriptproto.Store{{Kind: "codex"}}}, map[string]string{"CODEX_HOME": home}),
		"codex/root  1 1 1 1 0", "codex/root * 1 1 1 1 0")
}

// pi reports a cost per request; a fork's copied entries keep id and time.
func TestPiUsage(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	head := func(id string, sec int) string {
		return fmt.Sprintf(`{"type":"session","id":"%s","cwd":"%s","timestamp":"2026-12-23T00:00:%02dZ"}`, id, inJSON(dir), sec)
	}
	msg := func(id string, sec, n int, cost float64) string {
		return fmt.Sprintf(`{"type":"message","id":"%s","timestamp":"2026-12-23T00:00:%02dZ","message":{"role":"assistant","model":"p","usage":{"input":%d,"output":%d,"cacheRead":%d,"cacheWrite":%d,"cost":{"total":%g}}}}`, id, sec, n, n+1, n+2, n+3, cost)
	}
	write(t, filepath.Join(home, "x", "a.jsonl"), jl(head("a", 0), msg("e1", 1, 1, 0.001), msg("e1", 2, 10, 0.002)))
	write(t, filepath.Join(home, "x", "b.jsonl"), jl(head("b", 9), msg("e1", 1, 1, 0.001), msg("e2", 10, 100, 0)))
	wantUsage(t, "pi", askUsage(t, transcriptproto.Request{Dir: dir, Stores: []transcriptproto.Store{{Kind: "pi"}}}, map[string]string{"PI_CODING_AGENT_SESSION_DIR": home}),
		"pi/a p 2 11 13 15 17", "pi/a cost 3000 partial=false", "pi/b p 1 100 101 102 103", "pi/b cost 0 partial=false")
}

// harness-agent: a line a model call, the cached tokens inside the input, the
// model of the last session line, and a cost that covers a part when one call
// had none reported.
func TestHarnessAgentUsage(t *testing.T) {
	dir := t.TempDir()
	lines := []string{
		haLine(1, "usage", `{"input_tokens":100,"output_tokens":10,"cached_tokens":60,"cache_write_tokens":30,"cost_usd":0.25}`),
		haLine(2, "usage", `{"input_tokens":7,"output_tokens":1,"cost_usd":0}`), // from before the cached counts
		haLine(3, "session", `{"dir":"`+inJSON(dir)+`","model":"m2","resume":true}`),
		haLine(4, "usage", `{"input_tokens":5,"output_tokens":2,"cached_tokens":9,"cost_usd":0.5}`),
	}
	req := transcriptproto.Request{Dir: dir, Stores: []transcriptproto.Store{{Kind: "harness-agent"}}}
	vars := haSession(t, dir, lines)
	u := askUsage(t, req, vars)
	wantUsage(t, "all costed", u, "harness-agent/h1 m 2 17 11 60 30", "harness-agent/h1 m2 1 0 2 5 0", "harness-agent/h1 cost 750000 partial=false")

	// Read on from there, as the runner does at each turn's end.
	path := filepath.Join(vars["XDG_STATE_HOME"], "harness", "harness-agent", "h1.jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, string(b)+jl(haLine(5, "usage", `{"input_tokens":3,"output_tokens":3,"uncosted_tokens":6}`)))
	req.State = u.State
	wantUsage(t, "read on", askUsage(t, req, vars), "harness-agent/h1 m 2 17 11 60 30", "harness-agent/h1 m2 2 3 5 5 0", "harness-agent/h1 cost 750000 partial=true")
}

// An agent that records no counts says so, beside one that does.
func TestUsageUnsupportedIsNotZero(t *testing.T) {
	f := newClaudeUsage(t)
	write(t, filepath.Join(f.projects, "s1.jsonl"), jl(f.user(0), f.reply("r1", "m1", 1, 2, 3, 4)))
	k := storeFixtures["kiro"](t)
	if !k.plant(t, f.dir, "k1") {
		t.Fatal("no kiro session planted")
	}
	vars := map[string]string{"CLAUDE_CONFIG_DIR": f.root}
	for a, b := range k.vars {
		vars[a] = b
	}
	u := askUsage(t, transcriptproto.Request{Dir: f.dir, Stores: []transcriptproto.Store{{Kind: "claude"}, {Kind: "kiro"}}}, vars)
	got := usageText(u)
	if !strings.Contains(got, "claude/s1 m1 1 1 2 3 4\n") || !strings.Contains(got, "kiro/k1 unsupported\n") {
		t.Errorf("got\n%s", got)
	}
}

// Nothing recorded, a session of another directory and a store that cannot be
// read are three answers; with another store read, the last is Incomplete.
func TestUsageWithoutASession(t *testing.T) {
	f := newClaudeUsage(t)
	ask := func(req transcriptproto.Request, vars map[string]string) transcriptproto.Response {
		req.Op, req.Dir = transcriptproto.OpUsage, f.dir
		resp, _ := serve(t, req, vars)
		return resp
	}
	if r := ask(transcriptproto.Request{Stores: f.stores}, f.vars); r.Status != transcriptproto.StatusNoSuchSession || r.Usage != nil {
		t.Errorf("nothing recorded: %+v", r)
	}
	write(t, filepath.Join(f.projects, "s1.jsonl"), jl(f.user(0), f.reply("r1", "m1", 1, 2, 3, 4)))
	if r := ask(transcriptproto.Request{Stores: f.stores, Session: "nope"}, f.vars); r.Status != transcriptproto.StatusNoSuchSession {
		t.Errorf("an unknown session: %+v", r)
	}
	agy := transcriptproto.Store{Kind: "agy"} // no HOME: cannot be built
	if r := ask(transcriptproto.Request{Stores: []transcriptproto.Store{agy}}, f.vars); r.Status != transcriptproto.StatusStoreError {
		t.Errorf("no store readable: %+v", r)
	}
	r := ask(transcriptproto.Request{Stores: append([]transcriptproto.Store{agy}, f.stores...)}, f.vars)
	if r.Status != transcriptproto.StatusOK || !r.Usage.Incomplete || !strings.Contains(r.Message, "agy") || len(r.Usage.Sessions) != 1 {
		t.Errorf("one store of two: %+v", r)
	}
}

func agyGen(id, model string, in, out, cr uint64) []byte {
	use := cat(pbVarintField(2, in), pbVarintField(3, out), pbVarintField(5, cr), pbStr(11, id))
	return pbMsg(1, pbBytes(4, use), pbStr(19, model))
}

// agy: a generation per request, a subagent's conversation in its parent's,
// a step that is a request of its own, a failed request with no tokens.
func TestAgyUsage(t *testing.T) {
	f := newAgyFixture(t)
	sqlExec(t, filepath.Join(f.root, "conversation_summaries.db"),
		`INSERT INTO conversation_summaries (conversation_id, last_modified_time, workspace_uris, last_user_input_time, parent_conversation_id) VALUES ('S', '2026-11-13 08:45:44+00:00', '', '2026-11-13 08:45:41+00:00', 'A')`)
	db := func(id string) string { return filepath.Join(f.root, "conversations", id+".db") }
	schema := "CREATE TABLE gen_metadata (idx integer, data blob, size integer, PRIMARY KEY (idx)); CREATE TABLE steps (idx integer, step_type integer, step_payload blob, PRIMARY KEY (idx));"
	gen := func(idx int, b []byte) string {
		return fmt.Sprintf("INSERT OR REPLACE INTO gen_metadata VALUES (%d, x'%s', 0);", idx, hex.EncodeToString(b))
	}
	for _, p := range []string{db("A"), db("A") + "-wal"} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	step := pbMsg(5, pbBytes(9, cat(pbVarintField(2, 90), pbVarintField(3, 4), pbStr(11, "t1"))))
	sqlExec(t, db("A"), schema+gen(0, agyGen("g0", "gem", 1, 2, 3))+gen(1, agyGen("", "gem", 0, 0, 0))+gen(2, pbMsg(1, pbStr(19, "gem")))+
		gen(3, agyGen("g3", "gem", 10, 20, 30))+
		"INSERT INTO steps VALUES (0, 23, x'"+hex.EncodeToString(step)+"');")
	sqlExec(t, db("S"), schema+gen(0, agyGen("h0", "gem", 5, 5, 5)))
	vars := map[string]string{"HOME": f.home, "USERPROFILE": f.home}
	req := transcriptproto.Request{Dir: f.dir, Stores: []transcriptproto.Store{{Kind: "agy"}}}
	u := askUsage(t, req, vars)
	wantUsage(t, "agy", u, "agy/A gem 2 11 22 33 0", "agy/A  1 90 4 0 0", "agy/A gem* 1 5 5 5 0")
	// Generation 2 gets its usage only now.
	sqlExec(t, db("A"), gen(2, agyGen("g2", "gem", 100, 100, 100))+gen(4, agyGen("g4", "gem", 1000, 0, 0)))
	req.State = u.State
	wantUsage(t, "agy read on", askUsage(t, req, vars), "agy/A gem 4 1111 122 133 0", "agy/A  1 90 4 0 0", "agy/A gem* 1 5 5 5 0")
	// A database from before the table is not measured, not zero.
	sqlExec(t, db("A"), "DROP TABLE gen_metadata;")
	if got := usageText(askUsage(t, transcriptproto.Request{Dir: f.dir, Stores: req.Stores}, vars)); !strings.Contains(got, "agy/A unsupported") {
		t.Errorf("no table: %s", got)
	}
}

// opencode: reasoning is output, a subagent's session is found through the
// call that started it, a fork's copies (new ids, the originals' times) are
// its parent's, and only what changed is exported again.
func TestOpencodeUsage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake")
	}
	dir, d := t.TempDir(), t.TempDir()
	bin := filepath.Join(d, "opencode")
	write(t, bin, "#!/bin/sh\necho \"$*\" >> '"+d+"/calls'\nif [ \"$1 $2\" = 'session list' ]; then cat '"+d+"/list.json'; exit; fi\nfor id; do :; done\ncat '"+d+"'/$id.json\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	list := func(upA, upF int) {
		write(t, filepath.Join(d, "list.json"), fmt.Sprintf(`[{"id":"ses_a","directory":"%s","created":100,"updated":%d},{"id":"ses_f","directory":"%s","created":500,"updated":%d}]`, inJSON(dir), upA, inJSON(dir), upF))
	}
	msg := func(at, n int, extra string) string {
		return fmt.Sprintf(`{"id":"m%d","type":"assistant","time":{"created":%d},"cost":0.25,"model":{"id":"o"},"tokens":{"input":%d,"output":1,"reasoning":2,"cache":{"read":3,"write":4}}%s}`, at, at, n, extra)
	}
	call := `,"content":[{"type":"tool","state":{"metadata":{"sessionID":"ses_c"}}}]`
	export := func(id, info string, msgs ...string) {
		write(t, filepath.Join(d, id+".json"), `{"info":{"id":"`+id+`"`+info+`},"messages":[`+strings.Join(msgs, ",")+`]}`)
	}
	list(200, 600)
	export("ses_a", `,"time":{"created":100}`, msg(110, 10, call))
	export("ses_c", `,"parentID":"ses_a","time":{"created":111}`, msg(112, 7, ""))
	export("ses_f", `,"fork":{"sessionID":"ses_a"},"time":{"created":500}`, msg(110, 10, call), msg(510, 1, ""))
	req := transcriptproto.Request{Dir: dir, Stores: []transcriptproto.Store{{Kind: "opencode", Bins: []string{bin}}}}
	u := askUsage(t, req, nil)
	fork := []string{"opencode/ses_f o 1 1 3 3 4", "opencode/ses_f cost 250000 partial=false"}
	wantUsage(t, "opencode", u, append([]string{"opencode/ses_a o 1 10 3 3 4", "opencode/ses_a o* 1 7 3 3 4", "opencode/ses_a cost 500000 partial=false"}, fork...)...)

	exports := func() (n int) {
		b, _ := os.ReadFile(filepath.Join(d, "calls"))
		return strings.Count(string(b), "session export")
	}
	was := exports()
	req.State = u.State
	u = askUsage(t, req, nil)
	if n := exports() - was; n != 0 {
		t.Errorf("nothing changed, %d exports", n)
	}
	// The subagent went on and its parent was told.
	export("ses_c", `,"time":{"created":111}`, msg(112, 7, ""), msg(120, 1, ""))
	export("ses_a", `,"time":{"created":100}`, msg(110, 10, call), `{"type":"synthetic","text":"<background-result ses_c>","time":{"created":130}}`)
	list(300, 600)
	was, req.State = exports(), u.State
	wantUsage(t, "opencode read on", askUsage(t, req, nil), append([]string{"opencode/ses_a o 1 10 3 3 4", "opencode/ses_a o* 2 8 6 6 8", "opencode/ses_a cost 750000 partial=false"}, fork...)...)
	if n := exports() - was; n != 2 {
		t.Errorf("%d exports, want ses_a and ses_c", n)
	}
	// The subagent's export fails: the parent's own stand, and it is said.
	if err := os.Remove(filepath.Join(d, "ses_c.json")); err != nil {
		t.Fatal(err)
	}
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpUsage, Dir: dir, Stores: req.Stores}, nil)
	if resp.Status != transcriptproto.StatusOK || !resp.Usage.Incomplete || !strings.HasPrefix(usageText(resp.Usage), "opencode/ses_a o 1 10 3 3 4\n") {
		t.Errorf("a subagent that does not export: %s %q %+v", resp.Status, resp.Message, resp.Usage)
	}
}
