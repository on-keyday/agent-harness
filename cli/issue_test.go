//go:build !js

package cli_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// issueClient dials the in-process server as the operator.
func issueClient(t *testing.T, cid objproto.ConnectionID) (*cli.Client, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c, ctx
}

func TestIssueNewShowLs(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)

	id, existed, err := c.IssueNew(ctx, cli.IssueOpts{Title: "flaky TestX", Body: "fails 1 in 6", Key: "k-1", Repo: "/r", Agent: "claude",
		Proposals: []string{"retry it", "pin the seed"}})
	if err != nil || existed || len(id) != 32 {
		t.Fatalf("new: id %q existed %v err %v", id, existed, err)
	}

	rows, err := c.IssueList(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ls: %v rows, err %v", len(rows), err)
	}
	if hex.EncodeToString(rows[0].Id.Id[:]) != id || string(rows[0].Title) != "flaky TestX" || rows[0].IssueState != protocol.IssueState_Open || rows[0].ProposalCount != 2 {
		t.Errorf("row = %+v", rows[0])
	}

	d, err := c.IssueShow(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if string(d.Body) != "fails 1 in 6" || string(d.Agent) != "claude" || len(d.Proposals) != 2 || string(d.Proposals[1].Text) != "pin the seed" {
		t.Errorf("detail = %+v", d)
	}

	// The text renderers print the id in full (it is the argument of every other verb) and name the state.
	var out bytes.Buffer
	if err := cli.IssueLsWith(ctx, c, verb.IssueLsAction{}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{id, "open", "flaky TestX", "repo=/r", "proposals=2"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("ls text %q lacks %q", out.String(), want)
		}
	}
	out.Reset()
	if err := cli.IssueShowWith(ctx, c, id, false, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"fails 1 in 6", "[1] pin the seed", "written by the filer"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show text %q lacks %q", out.String(), want)
		}
	}
	out.Reset()
	if err := cli.IssueShowWith(ctx, c, id, true, &out); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc["id"] != id || doc["state"] != "open" {
		t.Errorf("show --json = %s (%v)", out.String(), err)
	}

	// A refusal is an error carrying the status word, and a non-zero exit.
	if err := c.IssueRm(ctx, id); err == nil || !strings.Contains(err.Error(), "not_closed") {
		t.Errorf("rm of an open issue: %v, want not_closed", err)
	}
	if err := c.IssueClose(ctx, id); err != nil {
		t.Fatal(err)
	}
	// --state: the closed issue is listed under its close reason, and a filter
	// that admits nothing says so with the count it hid; --json is filtered too.
	lsState := func(state string, asJSON bool) string {
		t.Helper()
		f, err := verb.ParseIssueStateFilter(state)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := cli.IssueLsWith(ctx, c, verb.IssueLsAction{State: f, JSON: asJSON}, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := lsState("closed:dropped", false); !strings.Contains(got, id) || !strings.Contains(got, "closed:dropped") {
		t.Errorf("ls --state closed:dropped = %q, want the issue", got)
	}
	if got := lsState("open,running", false); got != "no issues match --state open,running (1 in all)\n" {
		t.Errorf("ls --state open,running = %q", got)
	}
	if got := lsState("open", true); got != "{\"issues\":[]}\n" {
		t.Errorf("ls --state open --json = %q", got)
	}
	if err := c.IssueReopen(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := c.IssueClose(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := c.IssueRm(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := c.IssueRm(ctx, id); err == nil || !strings.Contains(err.Error(), "no_such_issue") {
		t.Errorf("rm twice: %v, want no_such_issue", err)
	}
}

func TestIssueDecideReturnsTaskID(t *testing.T) {
	s, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	id, _, err := c.IssueNew(ctx, cli.IssueOpts{Title: "t", Body: "b", Repo: "/r", Agent: "claude", Proposals: []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	taskHex, err := c.IssueDecide(ctx, id, cli.IssueOpts{Proposal: 1, ProposalPresent: true, RunOpts: cli.RunOpts{Deadline: new(30 * time.Minute)}})
	if err != nil || len(taskHex) != 32 {
		t.Fatalf("decide: task %q err %v", taskHex, err)
	}
	if _, ok := s.Tasks().Get(taskHex); !ok {
		t.Errorf("the server holds no task %s", taskHex)
	}
	d, err := c.IssueShow(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if d.Row.IssueState != protocol.IssueState_Running || len(d.TaskIds) != 1 || hex.EncodeToString(d.TaskIds[0].Id[:]) != taskHex {
		t.Errorf("after decide: state %v tasks %v", d.Row.IssueState, d.TaskIds)
	}
	// The same decision again is refused: the issue is running.
	if _, err := c.IssueDecide(ctx, id, cli.IssueOpts{Proposal: 0, ProposalPresent: true}); err == nil || !strings.Contains(err.Error(), "not_open") {
		t.Errorf("a second decide: %v, want not_open", err)
	}
	// A decision with neither a proposal nor text is refused before anything is sent.
	if _, err := c.IssueDecide(ctx, id, cli.IssueOpts{}); err == nil || !strings.Contains(err.Error(), "--proposal") {
		t.Errorf("decide naming nothing: %v, want a message naming --proposal / --text", err)
	}
}

// decide --task resumes the ended task the operator names: the same id comes
// back, the issue runs it, and a live task is refused as task_running.
func TestIssueDecideTaskResumesTheNamedTask(t *testing.T) {
	s, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	newIssue := func() string {
		id, _, err := c.IssueNew(ctx, cli.IssueOpts{Title: "t", Body: "b", Repo: "/r", Agent: "claude", Proposals: []string{"a"}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, err := c.IssueDecide(ctx, newIssue(), cli.IssueOpts{Proposal: 0, ProposalPresent: true})
	if err != nil {
		t.Fatal(err)
	}
	id := newIssue()
	if _, err := c.IssueDecide(ctx, id, cli.IssueOpts{Text: "go", Task: first}); err == nil || !strings.Contains(err.Error(), "task_running") {
		t.Fatalf("decide --task on a queued task: %v, want task_running", err)
	}
	s.Tasks().Finish(first, 0, nil)
	got, err := c.IssueDecide(ctx, id, cli.IssueOpts{Text: "go", Task: first, ResumeConversation: true})
	if err != nil || got != first {
		t.Fatalf("decide --task: task %q err %v, want %s", got, err, first)
	}
	e, _ := s.Tasks().Get(first)
	if e.Run != 2 || e.Status != protocol.TaskStatus_Queued || !e.ResumeConversation {
		t.Errorf("task = run %d status %v conversation %v, want run 2, queued, conversation", e.Run, e.Status, e.ResumeConversation)
	}
	d, err := c.IssueShow(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if d.Row.IssueState != protocol.IssueState_Running || len(d.TaskIds) != 1 || hex.EncodeToString(d.TaskIds[0].Id[:]) != first {
		t.Errorf("after decide --task: state %v tasks %v", d.Row.IssueState, d.TaskIds)
	}
	// Caught before anything is sent.
	if _, err := c.IssueDecide(ctx, newIssue(), cli.IssueOpts{Text: "go", ResumeConversation: true}); err == nil || !strings.Contains(err.Error(), "--task") {
		t.Errorf("--resume-conversation alone: %v", err)
	}
}

// The grammar: --task takes 32 hex, --resume-conversation needs it, a drop
// takes neither, and both reach the request.
func TestIssueDecideTaskGrammar(t *testing.T) {
	id, task := strings.Repeat("ab", 16), strings.Repeat("cd", 16)
	a, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--proposal", "0", "--task", task, "--resume-conversation"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o, err := cli.IssueOptsFromDecide(a)
	if err != nil {
		t.Fatal(err)
	}
	d := cli.IssueDecideRequestForTest(protocol.IssueID{}, o).IssueDecide()
	if d == nil || !d.TaskPresent() || d.TaskId() == nil || hex.EncodeToString(d.TaskId().Id[:]) != task || !d.ResumeConversation() {
		t.Fatalf("request = %+v, want the task and resume_conversation", d)
	}
	for name, args := range map[string][]string{
		"short task":                  {id, "--text", "go", "--task", "abcd"},
		"conversation without a task": {id, "--text", "go", "--resume-conversation"},
		"drop with a task":            {id, "--drop", "--text", "no", "--task", task},
	} {
		if _, err := verb.ParseCmdIssueDecide(verb.CLI, args, nil); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestIssueNewKeyExistsPrintsID(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	first, _, err := c.IssueNew(ctx, cli.IssueOpts{Title: "a", Key: "same", Repo: "/r"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a, err := verb.ParseCmdIssueNew(verb.CLI, []string{"--title", "b", "--key", "same", "--repo", "/r"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.IssueNewWith(ctx, c, a, &out); err != nil {
		t.Fatalf("a duplicate key is a status, not a failure: %v", err)
	}
	if !strings.Contains(out.String(), first) || !strings.Contains(out.String(), "exists") {
		t.Errorf("output %q must say exists and print the id %s", out.String(), first)
	}
	if rows, _ := c.IssueList(ctx); len(rows) != 1 {
		t.Errorf("%d issues, want 1", len(rows))
	}
}

// Flags may follow the positionals (ParsePermuted), as on every verb.
func TestIssueFlagsAfterPositionals(t *testing.T) {
	id := strings.Repeat("ab", 16)
	show, err := verb.ParseCmdIssueShow(verb.CLI, []string{id, "--json"}, nil)
	if err != nil || show.ID != id || !show.JSON {
		t.Fatalf("issue show <id> --json: %+v, %v", show, err)
	}
	dec, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--proposal", "1", "--deadline", "30m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dec.ID != id || !dec.ProposalPresent || dec.Proposal != 1 || dec.Deadline != 30*time.Minute {
		t.Errorf("issue decide <id> --proposal 1 --deadline 30m: %+v", dec)
	}
	// The authority block is the one `session new` spells.
	dec, err = verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go", "--caps", "file_read", "--scope", "subtree"}, nil)
	if err != nil || dec.Caps == nil || *dec.Caps != protocol.Capability_FileRead || !dec.ScopePresent || dec.Text != "go" {
		t.Errorf("decide with authority: %+v, %v", dec, err)
	}
	// Neither a proposal nor text is refused at the flag layer, on every surface.
	if _, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id}, nil); err == nil {
		t.Error("issue decide with neither --proposal nor --text parsed")
	}
	if _, err := verb.ParseCmdIssueNew(verb.CLI, []string{"--repo", "/r"}, nil); err == nil {
		t.Error("issue new without --title parsed")
	}
}

// The help the table prints names what the verb needs and what it does.
func TestIssueHelpMatchesTable(t *testing.T) {
	block := func(path ...string) string {
		sp, ok := verb.Lookup(path...)
		if !ok {
			t.Fatalf("%v is not in the verb table", path)
		}
		return strings.Join(sp.For(verb.CLI).HelpBlock(0), "\n")
	}
	for _, v := range []string{"new", "edit", "propose", "close", "reopen", "rm"} {
		if b := block("issue", v); !strings.Contains(b, "issue_edit") {
			t.Errorf("issue %s help does not name issue_edit:\n%s", v, b)
		}
	}
	if b := block("issue", "new"); !strings.Contains(b, "1000") {
		t.Errorf("issue new help does not name the 1000-issue cap:\n%s", b)
	}
	dec := block("issue", "decide")
	for _, want := range []string{"issue_decide", "spawn", "starts a task", "--proposal", "--text", "--deadline", "--caps"} {
		if !strings.Contains(dec, want) {
			t.Errorf("issue decide help lacks %q:\n%s", want, dec)
		}
	}
	for _, v := range []string{"ls", "show"} {
		if b := block("issue", v); !strings.Contains(b, "issue_edit") || !strings.Contains(b, "issue_decide") {
			t.Errorf("issue %s help does not name the bits that open it:\n%s", v, b)
		}
	}
	// Each verb sends the one kind it is named for.
	for v, kind := range map[string]protocol.TaskControlKind{
		"new": protocol.TaskControlKind_IssueNew, "edit": protocol.TaskControlKind_IssueEdit, "propose": protocol.TaskControlKind_IssuePropose,
		"decide": protocol.TaskControlKind_IssueDecide, "close": protocol.TaskControlKind_IssueClose, "reopen": protocol.TaskControlKind_IssueReopen,
		"rm": protocol.TaskControlKind_IssueRm, "ls": protocol.TaskControlKind_IssueList, "show": protocol.TaskControlKind_IssueShow,
	} {
		sp, ok := verb.Lookup("issue", v)
		if !ok || len(sp.Sends) != 1 || sp.Sends[0] != kind {
			t.Errorf("issue %s sends %v, want [%v]", v, sp.Sends, kind)
		}
	}
}

// AgeStr already ends in "ago"; a renderer that adds its own printed "ago ago".
func TestIssueRendersSayAgoOnce(t *testing.T) {
	now := time.Now()
	r := protocol.IssueRow{CreatedAt: uint64(now.Add(-3 * time.Second).UnixNano()), EditedAt: uint64(now.UnixNano())}
	d := protocol.IssueDetail{Row: r}
	for name, s := range map[string]string{"row": cli.IssueRowLine(r, now), "detail": cli.IssueDetailText(d, now)} {
		if strings.Contains(s, "ago ago") {
			t.Errorf("%s says ago twice: %q", name, s)
		}
	}
}

// The filer's words reach the operator's terminal: control characters (an ESC
// sequence that hides the tail of a proposal, an OSC title) must not survive
// any renderer. A newline in the body is text and stays; ESC does not.
func TestIssueRendersStripControlCharacters(t *testing.T) {
	now := time.Now()
	evil := "ok\x1b[8mhidden\x1b]0;pwned\x07\x9b2J"
	var id protocol.IssueID
	r := protocol.IssueRow{Id: id, Title: []byte(evil), Repo: []byte("/r" + evil), Key: []byte(evil)}
	d := protocol.IssueDetail{Row: r, Agent: []byte(evil), Body: []byte("line1\n" + evil)}
	d.Proposals = []protocol.IssueProposal{{Text: []byte(evil)}}
	d.History = []protocol.IssueHistoryEntry{{Message: []byte(evil)}}
	for name, s := range map[string]string{"row": cli.IssueRowLine(r, now), "detail": cli.IssueDetailText(d, now), "oneline": cli.IssueOneLine(evil)} {
		for _, c := range s {
			if c != '\n' && c != '\t' && (c < 0x20 || (c >= 0x7f && c <= 0x9f)) {
				t.Errorf("%s keeps control character %U: %q", name, c, s)
				break
			}
		}
	}
	if s := cli.IssueDetailText(d, now); !strings.Contains(s, "line1\n") {
		t.Errorf("a newline in the body was stripped: %q", s)
	}
}

// --deadline 500us is not "no deadline": rounding it to 0 ms made the server
// read the default hour.
func TestIssueDecideRequestKeepsASubMillisecondDeadline(t *testing.T) {
	req := cli.IssueDecideRequestForTest(protocol.IssueID{}, cli.IssueOpts{Text: "x", RunOpts: cli.RunOpts{Deadline: new(500 * time.Microsecond)}})
	d := req.IssueDecide()
	if d == nil || !d.Run.DeadlinePresent() || *d.Run.DeadlineMs() < 1 {
		t.Fatalf("deadline on the wire = %+v, want at least 1 ms", d)
	}
}

// An edit sends only what was named: HARNESS_REPO_PATH, the workspace's repo
// and the surface's context fill `issue new`'s --repo, and none of them may
// fill an edit's, or editing the body moves the issue to the editor's repo and
// its decision starts the task there. --agent has no default on either verb.
func TestIssueEditSendsOnlyNamedRepoAndAgent(t *testing.T) {
	env, ws := verb.EnvLookup, verb.WorkspaceLookup
	t.Cleanup(func() { verb.EnvLookup, verb.WorkspaceLookup = env, ws })
	verb.EnvLookup = func(k string) string {
		if k == "HARNESS_REPO_PATH" {
			return "/from/env"
		}
		return ""
	}
	verb.WorkspaceLookup = func(k string) string {
		if k == "repo" {
			return "/from/workspace"
		}
		return ""
	}
	surface := map[string]string{"repo": "/from/surface", "agent": "from-surface"}
	id := strings.Repeat("ab", 16)

	str := func(b *[]uint8) string {
		if b == nil {
			return ""
		}
		return string(*b)
	}
	edit := func(args ...string) *protocol.IssueEditRequest {
		t.Helper()
		a, err := verb.ParseCmdIssueEdit(verb.CLI, append(args, id), surface)
		if err != nil {
			t.Fatalf("parse %v: %v", args, err)
		}
		e := cli.IssueEditRequestForTest(protocol.IssueID{}, cli.IssueOptsFromEdit(a)).IssueEdit()
		if e == nil {
			t.Fatalf("%v: not an edit request", args)
		}
		return e
	}

	if e := edit("--body", "typo fixed"); e.RepoPresent() || e.AgentPresent() {
		t.Errorf("--body alone: RepoPresent %v (%q) AgentPresent %v (%q), want neither", e.RepoPresent(), str(e.RepoPath()), e.AgentPresent(), str(e.AgentProfile()))
	}
	if e := edit("--repo", "/named"); !e.RepoPresent() || str(e.RepoPath()) != "/named" || e.AgentPresent() {
		t.Errorf("--repo /named: RepoPresent %v %q AgentPresent %v", e.RepoPresent(), str(e.RepoPath()), e.AgentPresent())
	}
	if e := edit("--agent", "codex"); !e.AgentPresent() || str(e.AgentProfile()) != "codex" || e.RepoPresent() {
		t.Errorf("--agent codex: AgentPresent %v %q RepoPresent %v", e.AgentPresent(), str(e.AgentProfile()), e.RepoPresent())
	}

	// `issue new` keeps its default: filing lands in the filer's own repo.
	n, err := verb.ParseCmdIssueNew(verb.CLI, []string{"--title", "t"}, surface)
	if err != nil {
		t.Fatal(err)
	}
	if n.Repo != "/from/env" || n.Agent != "" {
		t.Errorf("issue new: Repo %q Agent %q, want /from/env and no agent", n.Repo, n.Agent)
	}
}

// --deliver is one of three words, carried typed to the wire; unnamed sends
// nothing (the server decides commit); a drop refuses it.
func TestIssueDecideDeliver(t *testing.T) {
	id := strings.Repeat("ab", 16)
	for word, want := range map[string]protocol.IssueDeliver{
		"none": protocol.IssueDeliver_None, "commit": protocol.IssueDeliver_Commit, "land": protocol.IssueDeliver_Land,
	} {
		a, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go", "--deliver", word}, nil)
		if err != nil || a.Deliver == nil || *a.Deliver != want {
			t.Fatalf("--deliver %s: %+v, %v", word, a.Deliver, err)
		}
		o, err := cli.IssueOptsFromDecide(a)
		if err != nil {
			t.Fatal(err)
		}
		d := cli.IssueDecideRequestForTest(protocol.IssueID{}, o).IssueDecide()
		if !d.DeliverPresent() || d.Deliver() == nil || *d.Deliver() != want {
			t.Errorf("--deliver %s on the wire: %+v", word, d)
		}
	}
	a, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go"}, nil)
	if err != nil || a.Deliver != nil {
		t.Fatalf("no --deliver: %+v, %v", a.Deliver, err)
	}
	o, _ := cli.IssueOptsFromDecide(a)
	if d := cli.IssueDecideRequestForTest(protocol.IssueID{}, o).IssueDecide(); d.DeliverPresent() {
		t.Error("an unnamed deliver was sent")
	}
	if _, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go", "--deliver", "ship"}, nil); err == nil {
		t.Error("--deliver ship parsed")
	}
	if _, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--drop", "--text", "no", "--deliver", "none"}, nil); err == nil {
		t.Error("--drop --deliver parsed")
	}
}

// issue ls --repo / --group repo render the list answer without a server: the
// filter and the grouping are the client's (verb.IssueLsAction).
func TestIssueLsRenderRepoAndGroup(t *testing.T) {
	row := func(id byte, repo, title string) protocol.IssueRow {
		var r protocol.IssueRow
		r.Id.Id[0] = id
		r.SetRepo([]byte(repo))
		r.SetTitle([]byte(title))
		return r
	}
	rows := []protocol.IssueRow{row(1, "/r/b", "one"), row(2, "", "two"), row(3, "/r/a", "three"), row(4, "/r/b", "four")}
	now := time.Unix(0, 0)
	render := func(a verb.IssueLsAction) string {
		t.Helper()
		var out bytes.Buffer
		if err := cli.IssueLsRender(&out, rows, a, now); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	titles := func(s string) []string {
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
			if strings.HasPrefix(l, "==") || l == "" {
				out = append(out, l)
				continue
			}
			out = append(out, strings.Split(l, `"`)[1])
		}
		return out
	}
	got := titles(render(verb.IssueLsAction{Group: verb.IssueGroupRepo}))
	want := []string{"== /r/a (1) ==", "three", "", "== /r/b (2) ==", "one", "four", "", "== - (1) ==", "two"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("--group repo = %q, want %q", got, want)
	}
	if got := titles(render(verb.IssueLsAction{Repos: []string{"/r/b", "-"}})); strings.Join(got, "|") != "one|two|four" {
		t.Errorf("--repo /r/b --repo - = %q", got)
	}
	if got := render(verb.IssueLsAction{Repos: []string{"/r"}, Group: verb.IssueGroupRepo}); got != "no issues match --repo /r (4 in all)\n" {
		t.Errorf("--repo /r (no exact match) = %q", got)
	}
	var doc struct {
		Groups []struct {
			Repo   string `json:"repo"`
			Issues []struct {
				Title string `json:"title"`
				Repo  string `json:"repo"`
			} `json:"issues"`
		} `json:"groups"`
	}
	js := render(verb.IssueLsAction{JSON: true, Group: verb.IssueGroupRepo, Repos: []string{"/r/b", "-"}})
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Groups) != 2 || doc.Groups[0].Repo != "/r/b" || len(doc.Groups[0].Issues) != 2 || doc.Groups[1].Repo != "" || doc.Groups[1].Issues[0].Title != "two" {
		t.Errorf("--group repo --json = %s", js)
	}
	if got := render(verb.IssueLsAction{JSON: true, Group: verb.IssueGroupRepo, Repos: []string{"/nowhere"}}); got != "{\"groups\":[]}\n" {
		t.Errorf("empty grouped json = %q", got)
	}
}

// The search box finds an issue by its key: the kind a filer puts there
// ("ux:", "ipa:") is what groups the rows.
func TestIssueRowMatchesKey(t *testing.T) {
	var r protocol.IssueRow
	r.SetTitle([]byte("a title"))
	r.SetRepo([]byte("/r/a"))
	r.SetKey([]byte("ux:Some-Thing"))
	for q, want := range map[string]bool{"": true, "ux:": true, "some-thing title": true, "ipa:": false, "ux: absent": false} {
		if got := cli.IssueRowMatches(r, q); got != want {
			t.Errorf("IssueRowMatches(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestIssueLsRenderGroupKeyPrefix(t *testing.T) {
	var rows []protocol.IssueRow
	for _, k := range []string{"ux:a", "", "bug:b"} {
		var r protocol.IssueRow
		r.SetKey([]byte(k))
		rows = append(rows, r)
	}
	render := func(a verb.IssueLsAction) string {
		var out bytes.Buffer
		if err := cli.IssueLsRender(&out, rows, a, time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	var heads []string
	for _, l := range strings.Split(render(verb.IssueLsAction{Group: verb.IssueGroupKeyPrefix}), "\n") {
		if strings.HasPrefix(l, "==") {
			heads = append(heads, l)
		}
	}
	if got, want := strings.Join(heads, "|"), "== bug: (1) ==|== ux: (1) ==|== - (1) =="; got != want {
		t.Errorf("headings = %q, want %q", got, want)
	}
	var doc struct {
		Groups []map[string]json.RawMessage `json:"groups"`
	}
	js := render(verb.IssueLsAction{JSON: true, Group: verb.IssueGroupKeyPrefix})
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{`"bug:"`, `"ux:"`, `""`} {
		if len(doc.Groups) != 3 || string(doc.Groups[i]["key_prefix"]) != want || doc.Groups[i]["repo"] != nil {
			t.Fatalf("group %d: want key_prefix %s and no repo: %s", i, want, js)
		}
	}
}
