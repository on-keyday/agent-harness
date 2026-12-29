package cli

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

const startCaps = protocol.Capability_Spawn | protocol.Capability_Resume | protocol.Capability_ResumeExact

// spawnOnlyBound is a grant whose spawn is held to bash and whose resume bits
// are not: conditioning spawn alone bounds nothing.
func spawnOnlyBound(t *testing.T) ([]protocol.ScopeOverride, []protocol.GrantCondition) {
	t.Helper()
	g, err := verb.ParseGrantCondition("spawn=agents:bash")
	if err != nil {
		t.Fatal(err)
	}
	_, ov, err := verb.ParseScopeFor("spawn=none")
	if err != nil {
		t.Fatal(err)
	}
	marked, err := verb.MarkGrantConditions([]protocol.ScopeOverride{ov}, []protocol.GrantCondition{g})
	if err != nil {
		t.Fatal(err)
	}
	return marked, []protocol.GrantCondition{g}
}

const unboundWarn = "warn=agents_unbound:resume,resume_exact"

// Every place a grant is shown says it, and none says it of the same grant
// without the open bits (agents-condition spec A8).
func TestAgentsUnboundIsShownWhereAGrantIs(t *testing.T) {
	ovs, conds := spawnOnlyBound(t)
	for _, open := range []bool{true, false} {
		caps := startCaps
		if !open {
			caps = protocol.Capability_Spawn
		}
		info := protocol.TaskInfo{Capabilities: caps, Overrides: ovs, GrantConditions: conds}
		who := protocol.WhoAmIResponse{Capabilities: caps, Overrides: ovs}
		d := schedDetail()
		d.Caps, d.Overrides, d.GrantConditions = caps, ovs, conds
		var whoText, whoJSON, schedJSON bytes.Buffer
		if err := WriteWhoAmIWith(&whoText, who, conds, false); err != nil {
			t.Fatal(err)
		}
		if err := WriteWhoAmIWith(&whoJSON, who, conds, true); err != nil {
			t.Fatal(err)
		}
		if err := ScheduleDetailJSON(&schedJSON, d, schedNow, nil); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{"ls": taskLine(info, nil, 0, nil, nil), "whoami": whoText.String(), "schedule show": ScheduleDetailText(d, schedNow, nil)} {
			if strings.Contains(text, unboundWarn) != open {
				t.Errorf("%s, open=%v:\n%s", name, open, text)
			}
			if !strings.Contains(text, "spawn:agents:bash") {
				t.Errorf("%s does not show the condition:\n%s", name, text)
			}
		}
		want, wantJSON := []string{}, `"agents_unbound":[]`
		if open {
			want, wantJSON = []string{"resume", "resume_exact"}, `"agents_unbound":["resume","resume_exact"]`
		}
		if got := newTaskJSON(&info, nil).AgentsUnbound; !reflect.DeepEqual(got, want) {
			t.Errorf("ls --json, open=%v: %#v", open, got)
		}
		for name, text := range map[string]string{"whoami --json": whoJSON.String(), "schedule show --json": schedJSON.String()} {
			if !strings.Contains(text, wantJSON) {
				t.Errorf("%s, open=%v: %s", name, open, text)
			}
		}
	}
}

type rowFake struct {
	row    protocol.TaskInfo
	listed bool
	err    error
	asked  int
}

func (f *rowFake) SnapshotTask(context.Context, protocol.TaskID) (protocol.TaskInfo, bool, error) {
	f.asked++
	return f.row, f.listed, f.err
}

// The warning is of the grant the server stored, not of the one asked for: a
// condition the request leaves out may have been inherited from the granter.
func TestSetCapsWarning(t *testing.T) {
	ovs, _ := spawnOnlyBound(t)
	sub := protocol.TaskScope{Base: protocol.ScopeBase_Subtree}
	all := startCaps
	id := strings.Repeat("ab", 16)
	stored := protocol.TaskInfo{Capabilities: startCaps, Scope: sub, Overrides: ovs}
	bound := stored
	bound.Capabilities = protocol.Capability_Spawn
	both := SetCapsOpts{TaskID: id, GrantOpts: GrantOpts{Caps: &all, Scope: &sub}}
	for _, c := range []struct {
		name string
		opts SetCapsOpts
		fake rowFake
		want string
	}{
		{"inherited, so stored though not asked for", both, rowFake{row: stored, listed: true}, unboundWarn},
		{"stored bound, whatever was asked for", both, rowFake{row: bound, listed: true}, ""},
		{"caps alone", SetCapsOpts{TaskID: id, GrantOpts: GrantOpts{Caps: &all}}, rowFake{row: stored, listed: true}, unboundWarn},
		{"scope alone", SetCapsOpts{TaskID: id, GrantOpts: GrantOpts{Scope: &sub}}, rowFake{row: stored, listed: true}, unboundWarn},
		{"the read fails", both, rowFake{err: errors.New("gone")}, "could not read the task back to check its grant: gone"},
		{"no row comes back", both, rowFake{}, "could not read the task back to check its grant: it is not listed to you"},
	} {
		if got := SetCapsWarning(context.Background(), &c.fake, c.opts, SetCapsResult{}); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// The server's own warning comes first, and alone when the row warns of nothing.
	served := SetCapsResult{Warning: "warning: w"}
	if got := SetCapsWarning(context.Background(), &rowFake{row: stored, listed: true}, both, served); got != "warning: w  "+unboundWarn {
		t.Errorf("both warnings: %q", got)
	}
	if got := SetCapsWarning(context.Background(), &rowFake{row: bound, listed: true}, both, served); got != "warning: w" {
		t.Errorf("the server's alone: %q", got)
	}
	f := rowFake{row: stored, listed: true}
	if got := SetCapsWarning(context.Background(), &f, SetCapsOpts{TaskID: id}, SetCapsResult{}); got != "" || f.asked != 0 {
		t.Errorf("neither half written: %q after %d reads", got, f.asked)
	}
}

// caps what-if takes the condition, names it in the grant and the command it
// prints, and warns as ls would.
func TestWhatIfTakesAGrantCondition(t *testing.T) {
	report := func(line string) string {
		t.Helper()
		act, _, err := verb.ParseCLICommand(strings.Fields(line), nil)
		if err != nil {
			t.Fatal(err)
		}
		ch, err := WhatIfChange(act.(verb.CapsWhatIfAction))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(whatIfText(t, ch), "\n")
	}
	base := "caps what-if " + reachHex(0xaf) + " --caps spawn,resume --scope subtree --scope-for spawn=none --grant-condition spawn=agents:bash"
	open := report(base)
	for _, want := range []string{"spawn:agents:bash", "warn=agents_unbound:resume"} {
		if !strings.Contains(open, want) {
			t.Errorf("lacks %q:\n%s", want, open)
		}
	}
	// The command it prints parses back to the same change.
	_, printed, ok := strings.Cut(open, "command: harness-cli caps set ")
	if !ok {
		t.Fatalf("no command:\n%s", open)
	}
	printed, _, _ = strings.Cut(printed, "\n")
	act, _, err := verb.ParseCLICommand(strings.Fields("caps set "+printed), nil)
	if err != nil {
		t.Fatalf("%q: %v", printed, err)
	}
	set := act.(verb.SetCapsAction)
	if len(set.GrantConditions) != 1 || verb.ConditionSpec(protocol.Capability_Spawn, set.GrantConditions) != "agents:bash" ||
		len(set.Overrides) != 1 || set.Overrides[0].Caps != protocol.Capability_Spawn {
		t.Errorf("%q parses to %+v", printed, set)
	}
	if both := report(base + " --scope-for resume=subtree --grant-condition resume=agents:bash"); strings.Contains(both, "agents_unbound") {
		t.Errorf("both conditioned, yet a warning:\n%s", both)
	}
	r, err := BuildWhatIf(whatIfListing(), authority.Regrant{Target: reachHex(0xaf), Caps: capsP(startCaps)})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := WriteWhatIf(&b, r, true); err != nil || !strings.Contains(b.String(), `"agents_unbound"`) {
		t.Errorf("json: %v %s", err, b.String())
	}
}

// The status alone reads as a refusal of the agent, not as an unknown code.
func TestAgentNotPermittedIsExplained(t *testing.T) {
	if err := runModeStatusError(protocol.OpenInteractiveStatus_AgentNotPermitted); err == nil || !strings.Contains(err.Error(), "agents: condition") {
		t.Errorf("open: %v", err)
	}
}
