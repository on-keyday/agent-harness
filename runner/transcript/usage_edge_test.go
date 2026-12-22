package transcript

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// A chain of forks: each counts only what is its own, whatever the file
// names' order and whether it is asked for alone. What a fork cost is partial
// when its parent went on after the fork, and whole when it did not.
func TestClaudeUsageForkOfAFork(t *testing.T) {
	f := newClaudeUsage(t)
	put := func(id string, lines ...string) { write(t, filepath.Join(f.projects, id+".jsonl"), jl(lines...)) }
	a := []string{f.user(0), f.reply("r1", "m", 1, 1, 0, 0), f.reply("r1", "m", 1, 1, 0, 0)}
	k := append(append([]string{}, a...), derivedFrom("a", "resume"), f.reply("r2", "m", 10, 10, 0, 0))
	c := append(append([]string{}, k...), derivedFrom("a", "resume", "k", "resume"), f.reply("r3", "m", 100, 100, 0, 0))
	put("a", append(append([]string{}, a...), costState(1, 1))...)
	put("k", append(append([]string{}, k...), costState(3, 11), f.reply("r4", "m", 1000, 1000, 0, 0), costState(50, 1011))...)
	put("c", append(append([]string{}, c...), costState(60, 1111))...)
	req := transcriptproto.Request{Dir: f.dir, Stores: f.stores}
	wantUsage(t, "chain", askUsage(t, req, f.vars), "claude/a m 1 1 1 0 0", "claude/a cost 1000000 partial=false",
		"claude/k m 2 1010 1010 0 0", "claude/k cost 49000000 partial=false",
		"claude/c m 1 100 100 0 0", "claude/c cost 10000000 partial=true")
	req.Session = "c"
	wantUsage(t, "alone", askUsage(t, req, f.vars), "claude/c m 1 100 100 0 0", "claude/c cost 10000000 partial=true")
}

// A session that cannot be read is missing and said to be, not 0; a record
// whose usage does not read makes the answer incomplete, and what is not a
// usage record does not.
func TestUsageUnreadableIsNotZero(t *testing.T) {
	f := newClaudeUsage(t)
	bad := strings.Replace(f.reply("r2", "m", 7, 7, 7, 7), `"input_tokens":7`, `"input_tokens":-7`, 1)
	write(t, filepath.Join(f.projects, "s1.jsonl"), jl(f.user(0), f.reply("r1", "m", 1, 1, 1, 1), `{"type":"note","message":"about \"usage\""}`))
	ask := func(req transcriptproto.Request, vars map[string]string) transcriptproto.Response {
		req.Op, req.Dir = transcriptproto.OpUsage, f.dir
		resp, _ := serve(t, req, vars)
		return resp
	}
	if r := ask(transcriptproto.Request{Stores: f.stores}, f.vars); r.Status != transcriptproto.StatusOK || r.Usage.Incomplete {
		t.Fatalf("a record that is no usage: %+v", r)
	}
	write(t, filepath.Join(f.projects, "s1.jsonl"), jl(f.user(0), f.reply("r1", "m", 1, 1, 1, 1), bad))
	r := ask(transcriptproto.Request{Stores: f.stores}, f.vars)
	if r.Status != transcriptproto.StatusOK || !r.Usage.Incomplete || !strings.Contains(r.Message, "claude/s1") {
		t.Fatalf("a usage that does not read: %+v", r)
	}
	wantUsage(t, "the rest of it", r.Usage, "claude/s1 m 1 1 1 1 1")

	a := newAgyFixture(t) // its conversations have no database that reads
	f.dir = a.dir
	vars := map[string]string{"HOME": a.home, "USERPROFILE": a.home}
	write(t, filepath.Join(a.root, "conversations", "A.db"), "not a database")
	if r := ask(transcriptproto.Request{Stores: []transcriptproto.Store{{Kind: "agy"}}}, vars); r.Status != transcriptproto.StatusStoreError || r.Usage != nil {
		t.Fatalf("no session readable: %+v", r)
	}
}

// Subagents of subagents are told in the session at the top; sessions that
// name each other are each told alone. None is left out.
func TestUsageNestedSubagents(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	put := func(id, root string) {
		extra := ""
		if root != "" {
			extra = `,"session_id":"` + root + `","source":{"subagent":"x"}`
		}
		write(t, filepath.Join(home, "sessions", "rollout-"+id+".jsonl"), jl(
			`{"timestamp":"2026-12-23T01:00:00Z","type":"session_meta","payload":{"id":"`+id+`","cwd":"`+inJSON(dir)+`"`+extra+`}}`, codexCount(5, 3, 2, 1, 1)))
	}
	put("a", "")
	put("b", "a")
	put("c", "b")
	put("p", "q")
	put("q", "p")
	req := transcriptproto.Request{Dir: dir, Stores: []transcriptproto.Store{{Kind: "codex"}}}
	vars := map[string]string{"CODEX_HOME": home}
	wantUsage(t, "directory", askUsage(t, req, vars), "codex/a  1 1 1 1 0", "codex/a * 2 2 2 2 0", "codex/p  1 1 1 1 0", "codex/q  1 1 1 1 0")
	req.Session = "b"
	wantUsage(t, "a subagent alone", askUsage(t, req, vars), "codex/b  1 1 1 1 0", "codex/b * 1 1 1 1 0")
}

// A cost that is no amount is no cost, and does not end the answer.
func TestUsageCostThatIsNone(t *testing.T) {
	u := newUsageState(nil)
	for _, usd := range []float64{math.NaN(), math.Inf(1), -1, usageCostMax} {
		if c, _ := u.cost("pi", &usageSessionState{Cost: usageCost{Seen: true, USD: usd}}); c != nil {
			t.Errorf("%v reads as %d", usd, *c)
		}
	}
	dir, home := t.TempDir(), t.TempDir()
	lines := []string{fmt.Sprintf(`{"type":"session","id":"a","cwd":"%s","timestamp":"2026-12-23T00:00:00Z"}`, inJSON(dir))}
	for i := range 2 {
		lines = append(lines, fmt.Sprintf(`{"type":"message","id":"e%d","timestamp":"t","message":{"role":"assistant","model":"p","usage":{"input":1,"cost":{"total":1.7e308}}}}`, i))
	}
	write(t, filepath.Join(home, "x", "a.jsonl"), jl(lines...))
	wantUsage(t, "pi", askUsage(t, transcriptproto.Request{Dir: dir, Stores: []transcriptproto.Store{{Kind: "pi"}}}, map[string]string{"PI_CODING_AGENT_SESSION_DIR": home}), "pi/a p 2 2 0 0 0")
}
