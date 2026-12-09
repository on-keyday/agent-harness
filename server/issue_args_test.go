package server

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// An issue's own agent args (issue new / edit --agent-arg): stored with the
// issue, and taken by a decision that names none and runs the issue's agent.

func TestIssueAgentArgsPersistAndAnOldFileReadsNone(t *testing.T) {
	dir := t.TempDir()
	s := newIssueServer(t, dir)
	id := putIssue(t, s, Issue{AgentArgs: []string{"--model", "o3"}})
	if got := getIssue(t, newIssueServer(t, dir), id).AgentArgs; !reflect.DeepEqual(got, []string{"--model", "o3"}) {
		t.Errorf("reloaded agent args = %q", got)
	}

	// A file written before issues had agent args: the field is absent.
	path := filepath.Join(t.TempDir(), "issues.json")
	file := `{"version":1,"issues":[{"id":"` + strings.Repeat("ab", 16) + `","title":"t","repo":"/repo","agent":"claude",` +
		`"state":"open","close_reason":"none","task_ids":[]}]}`
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	i, ok := st.Get(strings.Repeat("ab", 16))
	if !ok || i.AgentArgs != nil {
		t.Errorf("old record: found %v, agent args %q; want none", ok, i.AgentArgs)
	}
	// Saving it again does not invent the field.
	if err := st.Update(i.ID, func(i *Issue) error { i.Title = "t2"; return nil }); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "agent_args") {
		t.Errorf("a record with no args wrote agent_args: %s", raw)
	}
}

// The decide precedence (operator, 2026-12-10): the decision's --agent-arg when
// given; else the issue's args, but only when the run uses the issue's agent.
func TestDecideIssueArgsPrecedence(t *testing.T) {
	issueArgs := []string{"--model", "o3"}
	for _, c := range []struct {
		name      string
		agent     string // the decision's --agent
		args      []string
		argsGiven bool
		want      []string
		wantAgent string
	}{
		{name: "nothing named: the issue's args", want: issueArgs, wantAgent: "claude"},
		{name: "the issue's agent named again: the issue's args", agent: "claude", want: issueArgs, wantAgent: "claude"},
		{name: "another agent: none", agent: "codex", want: nil, wantAgent: "codex"},
		{name: "own args: those", args: []string{"-x"}, argsGiven: true, want: []string{"-x"}, wantAgent: "claude"},
		{name: "own empty list: none", args: nil, argsGiven: true, want: nil, wantAgent: "claude"},
		{name: "another agent with own args: those", agent: "codex", args: []string{"-y"}, argsGiven: true, want: []string{"-y"}, wantAgent: "codex"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newIssueServer(t, t.TempDir())
			id := putIssue(t, s, Issue{AgentArgs: issueArgs}) // agent claude
			in := decideInput(t, s, -1, "go")
			in.Agent, in.AgentArgs, in.AgentArgsPresent = c.agent, c.args, c.argsGiven
			taskHex, st, msg := s.decideIssue(id, in)
			if st != protocol.IssueStatus_Ok {
				t.Fatalf("decide = %v %q", st, msg)
			}
			task, _ := s.tasks.Get(taskHex)
			if task.AgentProfile != c.wantAgent || !reflect.DeepEqual(task.ExtraArgs, c.want) {
				t.Errorf("task agent %q args %q, want %q %q", task.AgentProfile, task.ExtraArgs, c.wantAgent, c.want)
			}
			i := getIssue(t, s, id)
			wantRun(t, i, c.wantAgent, c.want)
			if !reflect.DeepEqual(i.AgentArgs, issueArgs) {
				t.Errorf("the issue's own args became %q", i.AgentArgs)
			}
		})
	}
}

// A resume of a task when the issue names no agent runs the task's recorded
// agent, which is not the issue's: the issue's args stay out.
func TestDecideTaskWithoutIssueAgentTakesNoIssueArgs(t *testing.T) {
	s := newIssueServer(t, t.TempDir())
	task := terminalTask(t, s) // recorded agent claude
	id := putIssue(t, s, Issue{AgentArgs: []string{"-x"}})
	if err := s.cfg.Issues.Update(id, func(i *Issue) error { i.Agent = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, st, msg := s.decideIssue(id, resumeDecideInput(t, s, task, "again")); st != protocol.IssueStatus_Ok {
		t.Fatalf("decide --task = %v %q", st, msg)
	}
	if e, _ := s.tasks.Get(task); e.AgentProfile != "claude" || len(e.ExtraArgs) != 0 {
		t.Errorf("resumed with agent %q args %q, want claude and none", e.AgentProfile, e.ExtraArgs)
	}
}

func TestIssueNewAndEditAgentArgs(t *testing.T) {
	e := newIssueEnv(t)
	op := e.operator()
	newReq := protocol.IssueNewRequest{BodyStreamId: issueBodyID}
	newReq.SetAgentArgsPresent(true)
	newReq.SetAgentArgs(protocol.AgentArgsFromStrings([]string{"--model", "o3"}))
	r := issueResp(t, e.send(t, op, protocol.TaskControlKind_IssueNew, func(q *protocol.TaskControlRequest) { q.SetIssueNew(newReq) },
		issueBody("t", "", "", "")))
	if r.Status != protocol.IssueStatus_Ok {
		t.Fatalf("new = %v %q", r.Status, r.Message)
	}
	id := issueHexOfID(r.Id)
	args := func() []string { i, _ := e.store.Get(id); return i.AgentArgs }
	if got := args(); !reflect.DeepEqual(got, []string{"--model", "o3"}) {
		t.Fatalf("filed args = %q", got)
	}

	edit := func(fill func(*protocol.IssueEditRequest)) {
		t.Helper()
		req := protocol.IssueEditRequest{Id: issueIDOf(t, id), BodyStreamId: issueBodyID}
		fill(&req)
		r := issueResp(t, e.send(t, op, protocol.TaskControlKind_IssueEdit, func(q *protocol.TaskControlRequest) { q.SetIssueEdit(req) },
			issueBody("t2", "", "", "")))
		if r.Status != protocol.IssueStatus_Ok {
			t.Fatalf("edit = %v %q", r.Status, r.Message)
		}
	}
	edit(func(*protocol.IssueEditRequest) {}) // names no args: kept
	if got := args(); !reflect.DeepEqual(got, []string{"--model", "o3"}) {
		t.Errorf("an edit naming no args changed them: %q", got)
	}
	edit(func(q *protocol.IssueEditRequest) { // replaces the whole list
		q.SetAgentArgsPresent(true)
		q.SetAgentArgs(protocol.AgentArgsFromStrings([]string{"-x"}))
	})
	if got := args(); !reflect.DeepEqual(got, []string{"-x"}) {
		t.Errorf("replaced args = %q", got)
	}
	d, refusal := e.h.issueDetail(callerFor(e.h, op.ConnectionID()), issueIDOf(t, id))
	if refusal != nil || !reflect.DeepEqual(d.AgentArgs.AsStrings(), []string{"-x"}) {
		t.Errorf("issue show agent args = %v (refusal %v)", d.AgentArgs.AsStrings(), refusal)
	}
	edit(func(q *protocol.IssueEditRequest) { // an empty list clears
		q.SetAgentArgsPresent(true)
		q.SetAgentArgs(protocol.AgentArgs{})
	})
	if got := args(); got != nil {
		t.Errorf("cleared args = %q", got)
	}
}

func issueHexOfID(id protocol.IssueID) string { return hex.EncodeToString(id.Id[:]) }
