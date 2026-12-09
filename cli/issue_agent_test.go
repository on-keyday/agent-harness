//go:build !js

package cli_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// issue decide --agent / --agent-arg, from the argument line the help prints
// through the server and back out of `issue show`.

func TestIssueDecideAgentGrammar(t *testing.T) {
	id := strings.Repeat("ab", 16)
	a, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go", "--agent", "codex", "--agent-arg", "--model", "--agent-arg", "o3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o, err := cli.IssueOptsFromDecide(a)
	if err != nil {
		t.Fatal(err)
	}
	d := cli.IssueDecideRequestForTest(protocol.IssueID{}, o).IssueDecide()
	if !d.AgentPresent() || d.AgentProfile() == nil || string(*d.AgentProfile()) != "codex" {
		t.Errorf("agent = %v %v, want codex", d.AgentPresent(), d.AgentProfile())
	}
	if !d.AgentArgsPresent() || d.AgentArgs() == nil || !reflect.DeepEqual(d.AgentArgs().AsStrings(), []string{"--model", "o3"}) {
		t.Errorf("agent args = %v %v, want [--model o3]", d.AgentArgsPresent(), d.AgentArgs())
	}

	// Naming neither sends neither: the issue's agent, no args.
	a, err = verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o, _ = cli.IssueOptsFromDecide(a)
	if d := cli.IssueDecideRequestForTest(protocol.IssueID{}, o).IssueDecide(); d.AgentPresent() || d.AgentArgsPresent() {
		t.Errorf("no --agent / --agent-arg: present bits %v %v", d.AgentPresent(), d.AgentArgsPresent())
	}

	for name, args := range map[string][]string{
		"drop with an agent": {id, "--drop", "--text", "no", "--agent", "codex"},
		"drop with an arg":   {id, "--drop", "--text", "no", "--agent-arg", "-x"},
	} {
		if _, err := verb.ParseCmdIssueDecide(verb.CLI, args, nil); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestIssueDecideAgentReachesTheTaskAndTheRecord(t *testing.T) {
	s, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	id, _, err := c.IssueNew(ctx, cli.IssueOpts{Title: "t", Body: "b", Repo: "/r", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := verb.ParseCmdIssueDecide(verb.CLI, []string{id, "--text", "go", "--agent", "codex", "--agent-arg", "--model", "--agent-arg", "o3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cli.IssueDecideWith(ctx, c, a, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "agent codex") {
		t.Errorf("result line %q does not name the agent", out.String())
	}
	d, err := c.IssueShow(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	task, ok := s.Tasks().Get(hex.EncodeToString(d.TaskIds[0].Id[:]))
	if !ok || task.AgentProfile != "codex" || !reflect.DeepEqual(task.ExtraArgs, []string{"--model", "o3"}) {
		t.Fatalf("task = %v agent %q args %q, want codex [--model o3]", ok, task.AgentProfile, task.ExtraArgs)
	}
	if string(d.Agent) != "claude" {
		t.Errorf("the issue's agent became %q", d.Agent)
	}

	now := task.CreatedAt
	if line := cli.IssueDecisionLine(d, now); !strings.Contains(line, `agent=codex extra-args="--model" "o3"`) {
		t.Errorf("decision line lacks the run's agent: %s", line)
	}
	var decided string
	for _, l := range cli.IssueHistoryLines(d, now) {
		if strings.Contains(l, "decided") {
			decided = l
		}
	}
	if !strings.Contains(decided, `agent=codex extra-args="--model" "o3"`) {
		t.Errorf("decided history line %q lacks the run's agent", decided)
	}

	var js bytes.Buffer
	if err := cli.IssueDetailJSON(&js, d, now); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Decision struct {
			Agent     string   `json:"agent"`
			AgentArgs []string `json:"agent_args"`
		} `json:"decision"`
		History []struct {
			Kind      string   `json:"kind"`
			AgentArgs []string `json:"agent_args"`
		} `json:"history"`
	}
	if err := json.Unmarshal(js.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Decision.Agent != "codex" || !reflect.DeepEqual(doc.Decision.AgentArgs, []string{"--model", "o3"}) {
		t.Errorf("json decision = %+v", doc.Decision)
	}
	for _, h := range doc.History {
		if h.AgentArgs == nil {
			t.Errorf("history %s: agent_args is null, want a list", h.Kind)
		}
	}
}
