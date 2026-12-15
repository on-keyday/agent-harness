//go:build !js

package cli_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
)

// The archive through the real client against an in-process server
// (docs/superpowers/specs/2026-12-16-issue-archive-design.md): archive, ls
// --archived, show of an archived issue, a key that still answers exists, and
// unarchive.
func TestIssueArchiveRoundTrip(t *testing.T) {
	_, cid := startCredentialServer(t, "op-secret")
	c, ctx := issueClient(t, cid)

	id, _, err := c.IssueNew(ctx, cli.IssueOpts{Title: "flaky TestY", Body: "b", Key: "k-arch", Repo: "/r", Agent: "claude", Proposals: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.IssueArchive(ctx, id); err == nil || !strings.Contains(err.Error(), "not_closed") {
		t.Fatalf("archive of an open issue: %v, want not_closed", err)
	}
	if err := c.IssueClose(ctx, id); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cli.IssueIDWith(ctx, c, verb.IssueIDAction{Sub: verb.SubArchive, ID: id}, &out); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if !strings.Contains(out.String(), "issue archive "+id+": archived") {
		t.Errorf("archive output %q", out.String())
	}

	live, err := c.IssueList(ctx)
	if err != nil || len(live) != 0 {
		t.Fatalf("live ls after archive: %d rows err %v, want none", len(live), err)
	}
	arch, err := c.IssueListArchived(ctx)
	if err != nil || len(arch) != 1 || string(arch[0].Title) != "flaky TestY" {
		t.Fatalf("ls --archived: %d rows err %v", len(arch), err)
	}
	out.Reset()
	if err := cli.IssueLsWith(ctx, c, verb.IssueLsAction{Archived: true}, &out); err != nil || !strings.Contains(out.String(), id) {
		t.Errorf("ls --archived text %q err %v, want the id", out.String(), err)
	}
	out.Reset()
	if err := cli.IssueLsWith(ctx, c, verb.IssueLsAction{}, &out); err != nil || strings.Contains(out.String(), id) {
		t.Errorf("ls text %q err %v, want the live list without the archived issue", out.String(), err)
	}

	d, err := c.IssueShow(ctx, id)
	if err != nil || !d.Archived() || string(d.Body) != "b" {
		t.Fatalf("show of an archived issue: archived=%v err %v", d.Archived(), err)
	}
	out.Reset()
	if err := cli.IssueShowWith(ctx, c, id, false, &out); err != nil || !strings.Contains(out.String(), "(archived: `issue unarchive` brings it back)") {
		t.Errorf("show text %q err %v, want the archived marker", out.String(), err)
	}
	out.Reset()
	if err := cli.IssueShowWith(ctx, c, id, true, &out); err != nil || !strings.Contains(out.String(), `"archived":true`) {
		t.Errorf("show --json %q err %v, want archived true", out.String(), err)
	}

	// the key still answers exists, with the id
	again, existed, err := c.IssueNew(ctx, cli.IssueOpts{Title: "again", Body: "b", Key: "k-arch", Repo: "/r"})
	if err != nil || !existed || again != id {
		t.Errorf("new with an archived key: id %q existed %v err %v, want exists naming %s", again, existed, err, id)
	}

	// acting verbs do not reach it; unarchive brings it back
	if err := c.IssueReopen(ctx, id); err == nil || !strings.Contains(err.Error(), "no_such_issue") {
		t.Errorf("reopen of an archived issue: %v, want no_such_issue", err)
	}
	if err := c.IssueUnarchive(ctx, id); err != nil {
		t.Fatalf("unarchive: %v", err)
	}
	if err := c.IssueUnarchive(ctx, id); err == nil || !strings.Contains(err.Error(), "no_such_issue") {
		t.Errorf("unarchive twice: %v, want no_such_issue", err)
	}
	d, err = c.IssueShow(ctx, id)
	if err != nil || d.Archived() {
		t.Errorf("show after unarchive: archived=%v err %v", d.Archived(), err)
	}
	if err := c.IssueReopen(ctx, id); err != nil {
		t.Errorf("reopen after unarchive: %v", err)
	}
}
