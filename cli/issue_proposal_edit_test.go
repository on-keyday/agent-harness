//go:build !js

package cli_test

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// issue edit --proposal N --text T rewrites proposal N in place
// (docs/superpowers/specs/2026-12-09-issue-tracker-design.md, Amendment 11).

func TestIssueEditProposalGrammar(t *testing.T) {
	id := strings.Repeat("ab", 16)
	parse := func(args ...string) (verb.IssueEditAction, error) {
		return verb.ParseCmdIssueEdit(verb.CLI, append([]string{id}, args...), nil)
	}
	a, err := parse("--proposal", "0", "--text", "fixed")
	if err != nil {
		t.Fatalf("--proposal 0 --text: %v", err)
	}
	r := cli.IssueEditRequestForTest(protocol.IssueID{}, cli.IssueOptsFromEdit(a)).IssueEdit()
	if !r.ProposalPresent() || r.Proposal() == nil || *r.Proposal() != 0 {
		t.Errorf("--proposal 0: present %v value %v, want present 0 (zero is a number, not absence)", r.ProposalPresent(), r.Proposal())
	}
	if a, _ := parse("--title", "t"); cli.IssueEditRequestForTest(protocol.IssueID{}, cli.IssueOptsFromEdit(a)).IssueEdit().ProposalPresent() {
		t.Error("an edit naming no --proposal sent one")
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--proposal", "1"}, "--text"},
		{[]string{"--text", "x"}, "--proposal"},
		{[]string{"--proposal", "1", "--text", ""}, "cannot be emptied"},
		{[]string{"--proposal", strconv.Itoa(protocol.IssueProposalsMax), "--text", "x"}, "at most"},
		{[]string{"--proposal", "0", "--text", strings.Repeat("x", protocol.IssueTextMax+1)}, "--text is"},
	} {
		if _, err := parse(c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: err %v, want one naming %q", c.args, err, c.want)
		}
	}
}

func TestIssueEditProposalRewritesInPlace(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)
	var out bytes.Buffer
	a, err := verb.ParseCmdIssueNew(verb.CLI, []string{"--title", "t", "--repo", "/r", "--proposal", "retry it", "--proposal", "pin the seed to 7", "--proposal", "skip it"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.IssueNewWith(ctx, c, a, &out); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSuffix(strings.Fields(out.String())[2], ":")
	show := func() protocol.IssueDetail {
		t.Helper()
		d, err := c.IssueShow(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := show()
	time.Sleep(2 * time.Millisecond) // edited_at must move past the read below

	edit := func(args ...string) (string, error) {
		t.Helper()
		e, err := verb.ParseCmdIssueEdit(verb.CLI, append([]string{id}, args...), nil)
		if err != nil {
			t.Fatalf("parse %q: %v", args, err)
		}
		var o bytes.Buffer
		err = cli.IssueEditWith(ctx, c, e, &o)
		return o.String(), err
	}
	line, err := edit("--proposal", "1", "--text", "pin the seed to 42")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, "issue edit "+id+": changed proposal [1]") {
		t.Errorf("result line %q does not name the issue and the proposal", line)
	}
	d := show()
	var texts []string
	for _, p := range d.Proposals {
		texts = append(texts, string(p.Text))
	}
	if want := []string{"retry it", "pin the seed to 42", "skip it"}; strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("proposals = %q, want %q (same numbers, the others untouched)", texts, want)
	}
	if d.Row.EditedAt <= before.Row.EditedAt {
		t.Errorf("edited_at %d did not advance past %d", d.Row.EditedAt, before.Row.EditedAt)
	}
	text := cli.IssueDetailText(d, time.Now())
	if !strings.Contains(text, "[1] pin the seed to 42") {
		t.Errorf("issue show does not print the rewritten proposal under its number:\n%s", text)
	}
	hist := cli.IssueHistoryLines(d, time.Now())
	if last := hist[len(hist)-1]; !strings.Contains(last, "edited") || !strings.Contains(last, "proposal [1] rewritten") {
		t.Errorf("last history entry %q, want an edited entry naming the proposal", last)
	}

	// A decision made on the read from before the rewrite is refused.
	if _, err := c.IssueDecide(ctx, id, cli.IssueOpts{Proposal: 1, ProposalPresent: true, SeenEditedAt: before.Row.EditedAt}); err == nil ||
		!strings.Contains(err.Error(), "changed") {
		t.Errorf("decide on the stale read: %v, want changed", err)
	}

	// A number the issue does not hold, an empty text: refused, nothing changed.
	if _, err := edit("--proposal", "3", "--text", "x"); err == nil || !strings.Contains(err.Error(), "no proposal 3") {
		t.Errorf("--proposal 3 of 3: %v, want bad_body naming it", err)
	}
	if err := c.IssueEdit(ctx, id, cli.IssueOpts{Proposal: 0, ProposalPresent: true}); err == nil {
		t.Error("an empty rewrite was sent")
	}
	if got := len(show().Proposals); got != 3 {
		t.Errorf("proposals = %d after refused edits, want 3", got)
	}

	// Only an open issue is edited.
	if err := c.IssueClose(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := edit("--proposal", "0", "--text", "late"); err == nil || !strings.Contains(err.Error(), "not_open") {
		t.Errorf("rewrite on a closed issue: %v, want not_open", err)
	}
}
