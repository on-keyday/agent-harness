//go:build !js

package cli_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// An issue's own agent args: issue new / edit --agent-arg, shown by issue show,
// and taken by a decision that names none and runs the issue's agent.

func TestIssueEditAgentArgGrammar(t *testing.T) {
	id := strings.Repeat("ab", 16)
	edit := func(args ...string) *protocol.IssueEditRequest {
		t.Helper()
		a, err := verb.ParseCmdIssueEdit(verb.CLI, append([]string{id}, args...), nil)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return cli.IssueEditRequestForTest(protocol.IssueID{}, cli.IssueOptsFromEdit(a)).IssueEdit()
	}
	if r := edit("--agent-arg", "--model", "--agent-arg", "o3"); !r.AgentArgsPresent() ||
		!reflect.DeepEqual(r.AgentArgs().AsStrings(), []string{"--model", "o3"}) {
		t.Errorf("replace: present %v args %v", r.AgentArgsPresent(), r.AgentArgs())
	}
	if r := edit("--agent-arg", ""); !r.AgentArgsPresent() || len(r.AgentArgs().AsStrings()) != 0 {
		t.Errorf(`--agent-arg "": present %v args %v, want present and empty (clear)`, r.AgentArgsPresent(), r.AgentArgs())
	}
	if r := edit("--title", "t"); r.AgentArgsPresent() {
		t.Error("an edit naming no --agent-arg sent the list (it must keep it)")
	}
	// An edit naming only --agent-arg is an edit.
	if _, err := verb.ParseCmdIssueEdit(verb.CLI, []string{id, "--agent-arg", "-x"}, nil); err != nil {
		t.Errorf("edit with only --agent-arg: %v", err)
	}

	// decide: a lone "" names an empty list (none), not the issue's.
	a, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go", "--agent-arg", ""}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o, _ := cli.IssueOptsFromDecide(a)
	if d := cli.IssueDecideRequestForTest(protocol.IssueID{}, o).IssueDecide(); !d.AgentArgsPresent() || len(d.AgentArgs().AsStrings()) != 0 {
		t.Errorf(`decide --agent-arg "": present %v args %v`, d.AgentArgsPresent(), d.AgentArgs())
	}
}

func TestIssueAgentArgsFiledShownEditedAndInherited(t *testing.T) {
	s, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	run := func(parse func() error) {
		t.Helper()
		if err := parse(); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	var id string
	run(func() error {
		a, err := verb.ParseCmdIssueNew(verb.CLI, []string{"--title", "t", "--repo", "/r", "--agent", "claude", "--agent-arg", "--model", "--agent-arg", "o 3"}, nil)
		if err != nil {
			return err
		}
		return cli.IssueNewWith(ctx, c, a, &out)
	})
	id = strings.TrimSuffix(strings.Fields(out.String())[2], ":")
	show := func() protocol.IssueDetail {
		t.Helper()
		d, err := c.IssueShow(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := show()
	if !reflect.DeepEqual(d.AgentArgs.AsStrings(), []string{"--model", "o 3"}) {
		t.Fatalf("filed args = %q", d.AgentArgs.AsStrings())
	}
	if text := cli.IssueDetailText(d, time.Now()); !strings.Contains(text, `agent: claude  agent-args: "--model" "o 3"`) {
		t.Errorf("issue show does not print the args:\n%s", text)
	}
	var js bytes.Buffer
	if err := cli.IssueDetailJSON(&js, d, time.Now()); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		AgentArgs []string `json:"agent_args"`
	}
	if err := json.Unmarshal(js.Bytes(), &doc); err != nil || !reflect.DeepEqual(doc.AgentArgs, []string{"--model", "o 3"}) {
		t.Errorf("--json agent_args = %q (%v)", doc.AgentArgs, err)
	}

	// A decision that names no args and keeps the issue's agent takes them.
	task, err := c.IssueDecide(ctx, id, cli.IssueOpts{Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Tasks().Get(task); !reflect.DeepEqual(e.ExtraArgs, []string{"--model", "o 3"}) {
		t.Errorf("the decision's run args = %q, want the issue's", e.ExtraArgs)
	}

	// edit replaces, then clears.
	edit := func(args ...string) {
		t.Helper()
		a, err := verb.ParseCmdIssueEdit(verb.CLI, append([]string{id}, args...), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.IssueEdit(ctx, id, cli.IssueOptsFromEdit(a)); err != nil {
			t.Fatalf("edit %v: %v", args, err)
		}
	}
	// The decided issue is running (only an open one is edited): a fresh one.
	out.Reset()
	run(func() error {
		a, _ := verb.ParseCmdIssueNew(verb.CLI, []string{"--title", "t2", "--repo", "/r", "--agent", "claude", "--agent-arg", "-a"}, nil)
		return cli.IssueNewWith(ctx, c, a, &out)
	})
	id = strings.TrimSuffix(strings.Fields(out.String())[2], ":")
	edit("--agent-arg", "-b", "--agent-arg", "-c")
	if got := show().AgentArgs.AsStrings(); !reflect.DeepEqual(got, []string{"-b", "-c"}) {
		t.Errorf("after replace: %q", got)
	}
	edit("--title", "t3")
	if got := show().AgentArgs.AsStrings(); !reflect.DeepEqual(got, []string{"-b", "-c"}) {
		t.Errorf("an edit naming no args changed them: %q", got)
	}
	edit("--agent-arg", "")
	if got := show().AgentArgs.AsStrings(); len(got) != 0 {
		t.Errorf(`after --agent-arg "": %q`, got)
	}
	if text := cli.IssueDetailText(show(), time.Now()); !strings.Contains(text, "agent-args: none") {
		t.Errorf("issue show hides an empty list instead of saying none:\n%s", text)
	}

	// A decision naming another agent does not inherit the issue's args.
	out.Reset()
	run(func() error {
		a, _ := verb.ParseCmdIssueNew(verb.CLI, []string{"--title", "t4", "--repo", "/r", "--agent", "claude", "--agent-arg", "-z"}, nil)
		return cli.IssueNewWith(ctx, c, a, &out)
	})
	id = strings.TrimSuffix(strings.Fields(out.String())[2], ":")
	task, err = c.IssueDecide(ctx, id, cli.IssueOpts{Text: "go", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Tasks().Get(task); len(e.ExtraArgs) != 0 || e.AgentProfile != "codex" {
		t.Errorf("another agent's run = %q %q, want codex with none", e.AgentProfile, e.ExtraArgs)
	}
}
