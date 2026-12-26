package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func testIssue(title, key string) Issue {
	return Issue{Title: title, Body: "body of " + title, Key: key, Repo: "/r", Agent: "claude",
		CreatedAt: time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)}
}

// issueAllows is the one rule for which verb applies to which state (D5): edit,
// propose, decide and close need open; reopen and rm need closed; a running
// issue allows nothing (stopping it is cancelling its task, which closes it).
func TestIssueAllowsTable(t *testing.T) {
	type row struct {
		state protocol.IssueState
		allow map[IssueVerb]bool
	}
	rows := []row{
		{protocol.IssueState_Open, map[IssueVerb]bool{issueVerbEdit: true, issueVerbPropose: true, issueVerbDecide: true, issueVerbClose: true}},
		{protocol.IssueState_Running, map[IssueVerb]bool{}},
		{protocol.IssueState_Closed, map[IssueVerb]bool{issueVerbReopen: true, issueVerbRm: true}},
	}
	verbs := []IssueVerb{issueVerbEdit, issueVerbPropose, issueVerbDecide, issueVerbClose, issueVerbReopen, issueVerbRm}
	for _, r := range rows {
		for _, v := range verbs {
			if got := issueAllows(r.state, v); got != r.allow[v] {
				t.Errorf("issueAllows(%v, verb %d) = %v, want %v", r.state, v, got, r.allow[v])
			}
		}
	}
}

func TestIssueStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "issues.json")
	st, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	i := testIssue("flaky test", "https://example.invalid/1")
	i.Filer = strings.Repeat("ab", 16)
	i.Proposals = []IssueProposal{{Text: "retry", ByCaller: protocol.CallerOf(protocol.CallerKind_Agent), By: i.Filer}}
	i.Decision = &IssueDecision{Proposal: 0, Text: "go", ByCaller: protocol.OperatorOn(protocol.ClientSurface_Webui), At: i.CreatedAt.Add(time.Hour)}
	i.State, i.CloseReason = protocol.IssueState_Closed, protocol.IssueCloseReason_TaskFailed
	i.TaskIDs = []string{strings.Repeat("cd", 16)}
	i.History = []IssueHistoryEntry{{Kind: protocol.IssueHistoryKind_Decided, At: i.CreatedAt, ByCaller: protocol.OperatorOn(protocol.ClientSurface_Webui), Message: "m"}}
	added, err := st.Add(i)
	if err != nil {
		t.Fatal(err)
	}
	if len(added.ID) != 32 {
		t.Fatalf("id = %q, want 32 hex", added.ID)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// States and reasons are stored by NAME, so renumbering an enum cannot
	// change what an old file means (as schedules store their kind).
	for _, want := range []string{`"version": 1`, `"state": "closed"`, `"close_reason": "task_failed"`, `"kind": "decided"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("issues.json lacks %s:\n%s", want, raw)
		}
	}
	// No grant, caps or scope is ever persisted (D20).
	for _, bad := range []string{"grant", "caps", "scope"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("issues.json holds %q:\n%s", bad, raw)
		}
	}

	st2, err := LoadIssueStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := st2.Get(added.ID)
	if !ok {
		t.Fatal("issue lost on reload")
	}
	if got.Title != i.Title || got.Key != i.Key || got.Filer != i.Filer || got.State != protocol.IssueState_Closed ||
		got.CloseReason != protocol.IssueCloseReason_TaskFailed || len(got.Proposals) != 1 || got.Proposals[0].Text != "retry" ||
		got.Decision == nil || got.Decision.Text != "go" || len(got.TaskIDs) != 1 || len(got.History) != 1 ||
		!got.CreatedAt.Equal(i.CreatedAt) {
		t.Errorf("reloaded issue = %+v", got)
	}
}

func TestIssueStoreBadFileRefuses(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"garbled":       "{not json",
		"other version": `{"version": 2, "issues": []}`,
		"unknown state": `{"version": 1, "issues": [{"id": "` + strings.Repeat("a", 32) + `", "state": "sleeping"}]}`,
		"no id":         `{"version": 1, "issues": [{"state": "open"}]}`,
	} {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadIssueStore(p); err == nil {
			t.Errorf("%s: a file the server cannot read must refuse to start, not load empty", name)
		}
	}
	if st, err := LoadIssueStore(filepath.Join(dir, "absent.json")); err != nil || len(st.List()) != 0 {
		t.Errorf("an absent file is an empty store, got %v, %v", st, err)
	}
}

// A watcher that fires twice must file one issue (D9): 32 concurrent filings of
// one key produce exactly one.
func TestIssueStoreAddKeyRace(t *testing.T) {
	st, _ := LoadIssueStore("")
	var wg sync.WaitGroup
	var mu sync.Mutex
	var created, existed int
	var existingID string
	for n := 0; n < 32; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.Add(testIssue("t", "k"))
			mu.Lock()
			defer mu.Unlock()
			var ke *ErrIssueKeyExists
			switch {
			case err == nil:
				created++
			case errors.As(err, &ke):
				existed++
				existingID = ke.ID
			default:
				t.Errorf("Add: %v", err)
			}
		}()
	}
	wg.Wait()
	if created != 1 || existed != 31 {
		t.Fatalf("created %d, existed %d; want 1 and 31", created, existed)
	}
	if only := st.List(); len(only) != 1 || only[0].ID != existingID {
		t.Errorf("the error must carry the id of the one issue: list %v, error id %q", only, existingID)
	}
	if byKey, ok := st.ByKey("k"); !ok || byKey.ID != existingID {
		t.Errorf("ByKey = %v, %v", byKey, ok)
	}
}

func TestIssueStoreFullAtTheCap(t *testing.T) {
	st, _ := LoadIssueStore("")
	for n := 0; n < issueMax; n++ {
		if _, err := st.Add(testIssue(fmt.Sprint("t", n), "")); err != nil {
			t.Fatalf("issue %d: %v", n, err)
		}
	}
	if _, err := st.Add(testIssue("one too many", "")); !errors.Is(err, ErrIssueFull) {
		t.Fatalf("issue %d: %v, want ErrIssueFull", issueMax+1, err)
	}
	first := st.List()[0]
	if err := st.Remove(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add(testIssue("fits again", "")); err != nil {
		t.Errorf("after a removal there is room: %v", err)
	}
}

func TestIssueHistoryCap50(t *testing.T) {
	var i Issue
	for n := 0; n < issueHistoryMax+7; n++ {
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Edited, Message: fmt.Sprint(n)})
	}
	if len(i.History) != issueHistoryMax {
		t.Fatalf("history has %d entries, want %d", len(i.History), issueHistoryMax)
	}
	if i.History[0].Message != "7" || i.History[len(i.History)-1].Message != fmt.Sprint(issueHistoryMax+6) {
		t.Errorf("the oldest entries must be the ones evicted: first %q last %q", i.History[0].Message, i.History[len(i.History)-1].Message)
	}
}

func TestIssueStoreUpdateRollsBackOnSaveFailure(t *testing.T) {
	st, _ := LoadIssueStore(filepath.Join(t.TempDir(), "issues.json"))
	added, err := st.Add(testIssue("before", "k"))
	if err != nil {
		t.Fatal(err)
	}
	st.writeFn = func(string, []byte) error { return errors.New("disk full") }
	err = st.Update(added.ID, func(i *Issue) error { i.Title = "after"; return nil })
	if err == nil {
		t.Fatal("a failed save must be reported")
	}
	if got, _ := st.Get(added.ID); got.Title != "before" {
		t.Errorf("memory kept the unsaved change: %q", got.Title)
	}
	// f's own error also leaves the issue as it was, and the id and key are not f's to change.
	if err := st.Update(added.ID, func(i *Issue) error { i.ID = "x"; return nil }); err == nil {
		t.Error("an update must not change the id")
	}
	if err := st.Update(added.ID, func(i *Issue) error { i.Key = "other"; return nil }); err == nil {
		t.Error("an update must not change the key: uniqueness is the store's")
	}
	if err := st.Update(strings.Repeat("0", 32), func(*Issue) error { return nil }); !errors.Is(err, ErrIssueNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

// Get hands out a copy: a caller editing it must not edit the store's issue.
func TestIssueStoreGetIsACopy(t *testing.T) {
	st, _ := LoadIssueStore("")
	i := testIssue("t", "")
	i.Proposals = []IssueProposal{{Text: "a"}}
	i.TaskIDs = []string{"x"}
	i.Decision = &IssueDecision{Text: "d"}
	added, _ := st.Add(i)
	got, _ := st.Get(added.ID)
	got.Proposals[0].Text = "mutated"
	got.TaskIDs[0] = "mutated"
	got.Decision.Text = "mutated"
	again, _ := st.Get(added.ID)
	if again.Proposals[0].Text != "a" || again.TaskIDs[0] != "x" || again.Decision.Text != "d" {
		t.Errorf("the store's issue shares memory with a caller's copy: %+v", again)
	}
}

func TestIssueStoreListIsOldestFirst(t *testing.T) {
	st, _ := LoadIssueStore("")
	base := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	for n, title := range []string{"third", "first", "second"} {
		i := testIssue(title, "")
		i.CreatedAt = base.Add(time.Duration([]int{3, 1, 2}[n]) * time.Hour)
		if _, err := st.Add(i); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, i := range st.List() {
		got = append(got, i.Title)
	}
	if strings.Join(got, ",") != "first,second,third" {
		t.Errorf("list order = %v", got)
	}
}

// Each edit moves edited_at, also when the clock has not advanced since the
// last one or was set back: a decision names the edited_at it read, and two
// edits that share one let it act on a text it never saw.
func TestIssueEditedAlwaysMoves(t *testing.T) {
	now := time.Now()
	i := &Issue{EditedAt: now}
	for _, at := range []time.Time{now, now, now.Add(-time.Hour), now.Add(time.Hour)} {
		last := i.EditedAt.UnixNano()
		if i.edited(at); i.EditedAt.UnixNano() <= last {
			t.Fatalf("an edit at %v left edited_at at %d, after %d", at, i.EditedAt.UnixNano(), last)
		}
	}
	if !i.EditedAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("edited_at %v, want the clock's own time once it is later", i.EditedAt)
	}
}
