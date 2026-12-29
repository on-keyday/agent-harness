package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func issueFixRow(b byte, title string, st protocol.IssueState, why protocol.IssueCloseReason) protocol.IssueRow {
	r := protocol.IssueRow{Id: protocol.IssueID{Id: [16]byte{b, b, b, b}}, IssueState: st, CloseReason: why}
	r.SetTitle([]byte(title))
	r.SetRepo([]byte("/r"))
	return r
}

func issueFixDetail(b byte, proposals ...string) protocol.IssueDetail {
	d := protocol.IssueDetail{Row: issueFixRow(b, "flaky TestX", protocol.IssueState_Open, protocol.IssueCloseReason_None)}
	for _, p := range proposals {
		d.Proposals = append(d.Proposals, protocol.IssueProposal{TextLen: uint16(len(p)), Text: []byte(p)})
	}
	d.ProposalsLen = uint8(len(proposals))
	return d
}

func issuesApp(t *testing.T, rows ...protocol.IssueRow) *App {
	t.Helper()
	a := oneTableApp(160, 40)
	a.Update(IssueListMsg{Rows: rows})
	a = press(t, a, runes("Y"))
	if !a.issues.IsOpen() {
		t.Fatal("Y did not open the issue list")
	}
	return a
}

// The modal names every state in the words `issue ls` uses; a closed issue
// carries its reason, and a count of zero is printed as 0, not left blank.
func TestIssuesTableRendersStates(t *testing.T) {
	a := issuesApp(t,
		issueFixRow(1, "open one", protocol.IssueState_Open, protocol.IssueCloseReason_None),
		issueFixRow(2, "running one", protocol.IssueState_Running, protocol.IssueCloseReason_None),
		issueFixRow(3, "done one", protocol.IssueState_Closed, protocol.IssueCloseReason_TaskSucceeded),
		issueFixRow(4, "dropped one", protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped),
	)
	v := a.issues.ModalView("")
	for _, want := range []string{
		cli.IssueStateWord(protocol.IssueState_Open, protocol.IssueCloseReason_None),
		cli.IssueStateWord(protocol.IssueState_Running, protocol.IssueCloseReason_None),
		cli.IssueStateWord(protocol.IssueState_Closed, protocol.IssueCloseReason_TaskSucceeded),
		cli.IssueStateWord(protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped),
		"open one", "dropped one", "01010101",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("issue list lacks %q:\n%s", want, v)
		}
	}
	if !strings.Contains(a.View(), "Issues") {
		t.Error("the modal is not what the screen shows")
	}
	// Esc closes it, and the tab bar never gained a fifth name.
	a = press(t, a, tea.KeyMsg{Type: tea.KeyEsc})
	if a.issues.IsOpen() {
		t.Error("esc left the issue list open")
	}
	if strings.Contains(tableStrip(focusTasks, focusTasks, nil, false, false), "Issues") {
		t.Error("the tab bar names Issues: it must stay four tables in 80 cells")
	}
}

// s steps the state filter all → open → running → closed → all; the heading
// names the filter and how many of the list it shows, and the keys act on the
// shown rows.
func TestIssuesStateFilterCycles(t *testing.T) {
	a := issuesApp(t,
		issueFixRow(1, "open one", protocol.IssueState_Open, protocol.IssueCloseReason_None),
		issueFixRow(2, "running one", protocol.IssueState_Running, protocol.IssueCloseReason_None),
		issueFixRow(3, "done one", protocol.IssueState_Closed, protocol.IssueCloseReason_TaskSucceeded),
		issueFixRow(4, "dropped one", protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped),
	)
	steps := []struct {
		head   string
		shown  []string
		hidden []string
		first  byte
	}{
		{"state: open · repo: all · 1 of 4", []string{"open one"}, []string{"running one", "done one"}, 1},
		{"state: running · repo: all · 1 of 4", []string{"running one"}, []string{"open one", "dropped one"}, 2},
		{"state: closed · repo: all · 2 of 4", []string{"done one", "dropped one"}, []string{"open one", "running one"}, 3},
		{"state: all · repo: all · 4 of 4", []string{"open one", "running one", "done one", "dropped one"}, nil, 1},
	}
	for _, st := range steps {
		a = press(t, a, runes("s"))
		v := a.issues.ModalView("")
		if !strings.Contains(v, st.head) {
			t.Errorf("heading lacks %q:\n%s", st.head, v)
		}
		for _, w := range st.shown {
			if !strings.Contains(v, w) {
				t.Errorf("%s: %q not shown", st.head, w)
			}
		}
		for _, w := range st.hidden {
			if strings.Contains(v, w) {
				t.Errorf("%s: %q shown", st.head, w)
			}
		}
		if r := a.issues.SelectedRow(); r == nil || r.Id.Id[0] != st.first {
			t.Errorf("%s: the cursor is on %v, want the first shown row", st.head, r)
		}
	}
	// A fresh list keeps the filter; a filter that admits nothing says so.
	a = press(t, a, runes("s")) // open
	a.Update(IssueListMsg{Rows: []protocol.IssueRow{issueFixRow(5, "only closed", protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped)}})
	if v := a.issues.ModalView(""); !strings.Contains(v, "state: open · repo: all · 0 of 1") || !strings.Contains(v, "none match state: open") {
		t.Errorf("an empty filter result:\n%s", v)
	}
	if a.issues.SelectedID() != "" {
		t.Error("a key would act on a row the filter hides")
	}
}

func issueRepoRow(b byte, title, repo string) protocol.IssueRow {
	r := issueFixRow(b, title, protocol.IssueState_Open, protocol.IssueCloseReason_None)
	r.SetRepo([]byte(repo))
	return r
}

// R steps the repo filter all → each repo listed (byte order, - last) → all;
// g puts a heading above each repo's rows, then above each key prefix's, and the cursor, moved by the arrow
// keys, never rests on a heading: the keys act on an issue.
func TestIssuesRepoFilterAndGrouping(t *testing.T) {
	keyed := issueRepoRow(3, "a one", "/src/a")
	keyed.SetKey([]byte("ux:x"))
	a := issuesApp(t,
		issueRepoRow(1, "b one", "/src/b"),
		issueRepoRow(2, "no repo", ""),
		keyed,
		issueRepoRow(4, "b two", "/src/b"),
	)
	steps := []struct {
		head  string
		shown []string
	}{
		{"repo: /src/a · 1 of 4", []string{"a one"}},
		{"repo: /src/b · 2 of 4", []string{"b one", "b two"}},
		{"repo: - · 1 of 4", []string{"no repo"}},
		{"repo: all · 4 of 4", []string{"a one", "b one", "b two", "no repo"}},
	}
	all := []string{"a one", "b one", "b two", "no repo"}
	for _, st := range steps {
		a = press(t, a, runes("R"))
		v := a.issues.ModalView("")
		if !strings.Contains(v, st.head) {
			t.Errorf("heading lacks %q:\n%s", st.head, v)
		}
		for _, w := range all {
			want := false
			for _, s := range st.shown {
				want = want || s == w
			}
			if strings.Contains(v, w) != want {
				t.Errorf("%s: %q shown=%v, want %v", st.head, w, !want, want)
			}
		}
	}

	a = press(t, a, runes("g"))
	v := a.issues.ModalView("")
	order := []string{"== /src/a (1) ==", "a one", "== /src/b (2) ==", "b one", "b two", "== - (1) ==", "no repo"}
	at := -1
	for _, w := range order {
		i := strings.Index(v, w)
		if i < 0 || i < at {
			t.Fatalf("grouped view lacks %q after the previous line:\n%s", w, v)
		}
		at = i
	}
	if !strings.Contains(v, "g group by key") {
		t.Errorf("the heading does not say what g does next:\n%s", v)
	}
	// g keeps the cursor on the issue it was on (b one, the first row before
	// grouping); every up / down lands on an issue, the top heading included.
	sel := func(step string, id byte) {
		t.Helper()
		if r := a.issues.SelectedRow(); r == nil || r.Id.Id[0] != id {
			t.Fatalf("%s: cursor on %v, want issue %d", step, r, id)
		}
	}
	up, down := tea.KeyMsg{Type: tea.KeyUp}, tea.KeyMsg{Type: tea.KeyDown}
	sel("after g", 1)
	a = press(t, a, up)
	sel("up over the /src/b heading", 3)
	a = press(t, a, up)
	sel("up onto the top heading", 3)
	a = press(t, a, down)
	sel("down over the /src/b heading", 1)
	a = press(t, a, down)
	sel("down", 4)
	a = press(t, a, down)
	sel("down over the - heading", 2)
	// Ungrouping keeps the cursor on the issue it was on; the filters and the
	// grouping combine (R in grouped mode shows that repo's heading only).
	a = press(t, a, runes("g"))
	sel("grouped by key", 2)
	if v := a.issues.ModalView(""); !strings.Contains(v, "== ux: (1) ==") || !strings.Contains(v, "== - (3) ==") || strings.Contains(v, "== /src/a") || !strings.Contains(v, "g ungroup") {
		t.Errorf("grouped by key prefix:\n%s", v)
	}
	a = press(t, a, runes("g"))
	sel("after ungroup", 2)
	if v := a.issues.ModalView(""); strings.Contains(v, "== ") {
		t.Errorf("ungrouped, a heading is left:\n%s", v)
	}
	a = press(t, a, runes("g"))
	a = press(t, a, runes("R"))
	v = a.issues.ModalView("")
	if !strings.Contains(v, "== /src/a (1) ==") || strings.Contains(v, "== /src/b") {
		t.Errorf("grouped + repo /src/a:\n%s", v)
	}
	if r := a.issues.SelectedRow(); r == nil || r.Id.Id[0] != 3 {
		t.Errorf("grouped + repo: cursor on %v, want issue 3", r)
	}
}

func decideForm(au Authority, proposals ...string) IssueFormModel {
	f := NewIssueForm()
	f.OpenIssueDecide(issueFixDetail(9, proposals...), au, nil)
	return f
}

func typeIntoIssueForm(f *IssueFormModel, s string) {
	for _, r := range s {
		f.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

// Pick proposal 1 with →, add text, leave the deadline, and submit: the
// options carry the proposal (present, as number 1), the text, the deadline and
// the authority the form showed.
func TestIssueDecideFormSubmitsProposalAndText(t *testing.T) {
	au := Authority{Caps: protocol.Capability_Spawn, Scope: protocol.TaskScope{Base: protocol.ScopeBase_Subtree}}
	f := decideForm(au, "retry it", "pin the seed")
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // 0
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // 1
	f.Update(tea.KeyMsg{Type: tea.KeyTab})   // text
	typeIntoIssueForm(&f, "and add a test")
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // deadline (default 1h)
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // task (empty: a new task)
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // conv
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // agent (empty: the issue's)
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // args (empty: none)
	for range issueRunRows {
		f.Update(tea.KeyMsg{Type: tea.KeyTab}) // kind … inject (empty: the defaults)
	}
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // deliver (default commit)
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // authority
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // action (start a task)
	f.Update(tea.KeyMsg{Type: tea.KeyTab}) // submit
	if !f.Update(tea.KeyMsg{Type: tea.KeyEnter}) {
		t.Fatalf("enter on [ submit ] did not submit; err=%q", f.err)
	}
	o := f.DecideOpts()
	if o.Deliver == nil || *o.Deliver != protocol.IssueDeliver_Commit {
		t.Errorf("deliver = %v, want commit (the default the form shows)", o.Deliver)
	}
	if !o.ProposalPresent || o.Proposal != 1 {
		t.Errorf("proposal = %d present=%v, want 1 present", o.Proposal, o.ProposalPresent)
	}
	if o.Text != "and add a test" {
		t.Errorf("text = %q", o.Text)
	}
	if o.Deadline == nil || *o.Deadline != time.Hour {
		t.Errorf("deadline = %v, want 1h", o.Deadline)
	}
	if o.Caps == nil || *o.Caps != protocol.Capability_Spawn {
		t.Errorf("caps = %v, want the form's authority", o.Caps)
	}
}

// A decision that names nothing starts nothing: the form refuses it, and
// proposal 0 is a choice that must not be confused with "none".
func TestIssueDecideFormRefusesNothingAndKeepsProposalZero(t *testing.T) {
	f := decideForm(Authority{}, "retry it")
	if err := f.Check(); err == nil {
		t.Error("a decision naming no proposal and no text passed Check")
	}
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // proposal 0
	if err := f.Check(); err != nil {
		t.Errorf("proposal 0 alone was refused: %v", err)
	}
	if o := f.DecideOpts(); !o.ProposalPresent || o.Proposal != 0 {
		t.Errorf("proposal 0 became %d present=%v", o.Proposal, o.ProposalPresent)
	}
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // wraps to none
	if o := f.DecideOpts(); o.ProposalPresent {
		t.Error("→ past the last proposal did not return to none")
	}
}

// D23: the form starts from the authority `session new` would grant — whatever
// the picker's session default is now — not from a hidden second default.
func TestIssueDecideFormDefaultAuthorityEqualsNewSessionDefault(t *testing.T) {
	a := issuesApp(t, issueFixRow(1, "x", protocol.IssueState_Open, protocol.IssueCloseReason_None))
	a.sessionCaps = protocol.Capability_Spawn | protocol.Capability_FileRead
	a.sessionScope = protocol.TaskScope{Base: protocol.ScopeBase_Subtree}
	want := a.authority()
	m, _ := a.Update(IssueShowMsg{ID: "01010101", Purpose: issueFormDecide, Detail: issueFixDetail(1, "retry it")})
	a = m.(*App)
	if !a.issueForm.IsOpen() {
		t.Fatal("the decision form did not open")
	}
	got := a.issueForm.Authority()
	if got.Caps != want.Caps || got.Scope.Base != want.Scope.Base ||
		got.DelegateCaps != want.DelegateCaps {
		t.Errorf("decision form authority = %+v, want the session default %+v", got, want)
	}
	if o := a.issueForm.DecideOpts(); o.Caps == nil || *o.Caps != want.Caps {
		t.Errorf("the request would carry caps %v, want %v", o.Caps, want.Caps)
	}
}

// Submitting through the App reaches issue decide's own cli function; with no
// client it says so rather than doing nothing.
func TestIssueDecideSubmitGoesThroughTheVerb(t *testing.T) {
	a := issuesApp(t, issueFixRow(1, "x", protocol.IssueState_Open, protocol.IssueCloseReason_None))
	m, _ := a.Update(IssueShowMsg{ID: "01010101", Purpose: issueFormDecide, Detail: issueFixDetail(1, "retry it")})
	a = m.(*App)
	// proposal → text → deadline → task → conv → agent → args → the run rows → deliver → authority → action → submit
	keys := []tea.KeyMsg{{Type: tea.KeyRight}}
	for range 10 + len(issueRunRows) {
		keys = append(keys, tea.KeyMsg{Type: tea.KeyTab})
	}
	a = press(t, a, append(keys, enter)...)
	if a.issueForm.IsOpen() {
		t.Fatalf("the form stayed open after submit: %s", a.issueForm.err)
	}
	if got := strings.Join(a.cmdresult.lines, "\n"); !strings.Contains(got, "issue decide: not connected") {
		t.Errorf("no verb result line; cmdresult:\n%s", got)
	}
}

// issues.status events and issue verbs re-read the list, one in flight at a
// time; a burst costs one more list, whose answer is the later one.
func TestIssuesRefreshOnIssueChangedEvent(t *testing.T) {
	a := oneTableApp(160, 40)
	a.client = &cli.Client{}
	_, cmd := a.Update(IssueEventMsg{Event: protocol.IssueStatusEvent{Kind: protocol.StatusEventKind_IssueChanged}})
	if cmd == nil || !a.issueListInFlight {
		t.Fatal("an issue event requested no list")
	}
	_, cmd = a.Update(IssueEventMsg{Event: protocol.IssueStatusEvent{Kind: protocol.StatusEventKind_IssueChanged}})
	if cmd != nil || !a.issueListPending {
		t.Fatalf("a second event while one list is out: cmd=%v pending=%v, want a follow-up marked", cmd != nil, a.issueListPending)
	}
	_, cmd = a.Update(IssueListMsg{Rows: []protocol.IssueRow{issueFixRow(5, "later", protocol.IssueState_Open, protocol.IssueCloseReason_None)}})
	if cmd == nil || a.issueListPending {
		t.Fatal("the answer did not start the follow-up list")
	}
	if got := a.issues.SelectedID(); !strings.HasPrefix(got, "05050505") {
		t.Errorf("the table did not take the answer: selected %q", got)
	}
	a.Update(IssueListMsg{})
	if a.issueListInFlight {
		t.Error("a list is still marked in flight after its answer")
	}
}

// x only ASKS; any other key — q included — keeps the issue, y deletes.
func TestIssueRmAsksConfirmation(t *testing.T) {
	a := issuesApp(t, issueFixRow(1, "x", protocol.IssueState_Open, protocol.IssueCloseReason_None))
	a.client = &cli.Client{}
	a = press(t, a, runes("x"))
	if a.issueRmID == "" || !strings.Contains(a.issues.ModalView(a.issueRmID), "delete it?") {
		t.Fatalf("x did not ask: id=%q", a.issueRmID)
	}
	a = press(t, a, runes("q"))
	if a.issueRmID != "" || !a.issues.IsOpen() {
		t.Fatalf("q after the question: id=%q open=%v, want the issue kept and the modal still open", a.issueRmID, a.issues.IsOpen())
	}
	a = press(t, a, runes("x"))
	m, cmd := a.Update(runes("y"))
	a = m.(*App)
	if a.issueRmID != "" || cmd == nil {
		t.Fatalf("y after the question: id=%q cmd=%v, want the delete sent", a.issueRmID, cmd != nil)
	}
}

// The task's d popup names the issue that started it (and an unbound task
// names none), as it names its schedule.
func TestTaskRowNamesItsIssue(t *testing.T) {
	tk := liveTask(7, 0, 0)
	if strings.Contains(formatTaskDetail(tk, nil, nil, nil), "issue:") {
		t.Fatal("a task no issue started must not name one")
	}
	id := protocol.IssueID{Id: [16]byte{0xab, 0xcd}}
	tk.SetIssuePresent(true)
	tk.SetIssueId(id)
	if got := formatTaskDetail(tk, nil, nil, nil); !strings.Contains(got, "issue:         abcd") {
		t.Errorf("task detail lacks its issue:\n%s", got)
	}
}

// The decision names the issue as the form read it: the edited_at of the detail
// it was opened on, so an edit made after the operator read it refuses the decision.
func TestIssueDecideFormSendsTheEditedAtItRead(t *testing.T) {
	d := issueFixDetail(9, "a", "b")
	d.Row.EditedAt = 1765274400123456789
	f := NewIssueForm()
	f.OpenIssueDecide(d, Authority{}, nil)
	if got := f.DecideOpts().SeenEditedAt; got != 1765274400123456789 {
		t.Errorf("SeenEditedAt = %d, want the detail's edited_at", got)
	}
}

// The decision form shows the chosen proposal whole (wrapped), not clipped: the
// operator approves what they read.
func TestIssueDecideFormShowsTheChosenProposalWhole(t *testing.T) {
	long := strings.Repeat("word ", 40) + "ENDMARK"
	f := decideForm(Authority{}, long)
	f.SetSize(120, 40)
	f.Update(tea.KeyMsg{Type: tea.KeyRight})
	if v := f.View(); !strings.Contains(v, "ENDMARK") {
		t.Errorf("the form clipped the chosen proposal:\n%s", v)
	}
}

// The deliver row cycles commit → land → none with ←/→, shows the word, and a
// drop sends none of it.
func TestIssueDecideFormDeliverRow(t *testing.T) {
	f := decideForm(Authority{})
	for f.rows[f.cur].label != issueLblDeliver {
		f.Update(tea.KeyMsg{Type: tea.KeyTab})
	}
	if !strings.Contains(f.View(), "◂ commit ▸") {
		t.Errorf("the row does not show commit:\n%s", f.View())
	}
	f.Update(tea.KeyMsg{Type: tea.KeyRight})
	if o := f.DecideOpts(); o.Deliver == nil || *o.Deliver != protocol.IssueDeliver_Land {
		t.Errorf("→ once: %v, want land", o.Deliver)
	}
	f.Update(tea.KeyMsg{Type: tea.KeyRight})
	f.Update(tea.KeyMsg{Type: tea.KeyRight})
	f.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if o := f.DecideOpts(); o.Deliver == nil || *o.Deliver != protocol.IssueDeliver_None {
		t.Errorf("→→ ← after land: %v, want none", o.Deliver)
	}
	f.drop = true
	if o := f.DecideOpts(); o.Deliver != nil {
		t.Errorf("a drop sent deliver %v", *o.Deliver)
	}
}

// The rest of session new's run options (issue-tracker spec Amendment 14): the
// decision form's run rows are read through issue decide's own grammar, so the
// options reach the request, a word the grammar refuses is refused by Check,
// and a drop refuses a filled row.
func TestIssueDecideFormRunRows(t *testing.T) {
	f := decideForm(Authority{}, "retry it")
	f.Update(tea.KeyMsg{Type: tea.KeyRight}) // proposal 0
	set := func(label, v string) {
		for i := range f.rows {
			if f.rows[i].label == label {
				f.rows[i].input.SetValue(v)
				return
			}
		}
		t.Fatalf("no %s row", label)
	}
	set(issueLblKind, "stream")
	set(issueLblTurnEnd, "off")
	set(issueLblBlocked, "20m")
	set(issueLblQueue, "0")
	set(issueLblRecord, "off")
	set(issueLblWorktree, "on")
	if err := f.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	o := f.DecideOpts()
	switch {
	case o.Kind == nil || *o.Kind != protocol.TaskKind_Stream:
		t.Errorf("kind = %v, want stream", o.Kind)
	case o.TurnEnd == nil || *o.TurnEnd != protocol.TurnEndSignal_Off:
		t.Errorf("turn end = %v, want off", o.TurnEnd)
	case o.Blocked == nil || *o.Blocked != 20*time.Minute:
		t.Errorf("blocked = %v, want 20m", o.Blocked)
	case o.QueueTimeout == nil || *o.QueueTimeout != 0:
		t.Errorf("queue timeout = %v, want a named 0", o.QueueTimeout)
	case o.Quiet != nil:
		t.Errorf("quiet = %v, want not named", o.Quiet)
	case o.Record == nil || *o.Record:
		t.Errorf("record = %v, want off", o.Record)
	case o.Worktree == nil || !*o.Worktree || o.Inject != nil || o.Pty != nil:
		t.Errorf("worktree / inject / pty = %v / %v / %v", o.Worktree, o.Inject, o.Pty)
	case !o.SizeSet || o.Rows != 40 || o.Cols != 120:
		t.Errorf("size = %v %dx%d, want the 40x120 default", o.SizeSet, o.Rows, o.Cols)
	}
	set(issueLblPty, "on") // a PTY on a stream session: session new's own rule
	if err := f.Check(); err == nil {
		t.Error("Check passed --pty with --stream")
	}
	set(issueLblPty, "")
	set(issueLblTurnEnd, "sometimes")
	if err := f.Check(); err == nil {
		t.Error("Check passed an unknown turn end")
	}
	set(issueLblTurnEnd, "")
	f.Update(tea.KeyMsg{Type: tea.KeyLeft}) // back to no proposal
	f.drop = true
	set(issueLblText, "no")
	if err := f.Check(); err == nil || !strings.Contains(err.Error(), "drop") {
		t.Errorf("a drop with run rows filled passed Check: %v", err)
	}
}

// The decision form outgrew 24 lines with the run rows: it scrolls so the row
// under the cursor shows, and fits the terminal.
func TestIssueDecideFormFitsTheTerminal(t *testing.T) {
	f := decideForm(Authority{}, "retry it", "pin the seed")
	f.SetSize(80, 24)
	for n := 0; n < len(f.rows); n++ {
		v := f.View()
		if h := lipgloss.Height(v); h > 23 {
			t.Fatalf("at row %d the form is %d lines, over the 23 an 80x24 overlay has:\n%s", n, h, v)
		}
		if !strings.Contains(v, "▸ ") {
			t.Fatalf("at row %d (%s) the cursor's row is not shown:\n%s", n, f.rows[f.cur].label, v)
		}
		f.Update(tea.KeyMsg{Type: tea.KeyTab})
	}
}

// The key is a column where there is room for it; narrower, the title keeps
// the space, and the rows still fit the column set.
func TestIssuesTableKeyColumn(t *testing.T) {
	r := issueFixRow(1, "open one", protocol.IssueState_Open, protocol.IssueCloseReason_None)
	r.SetKey([]byte("ux:some-thing"))
	a := issuesApp(t, r)
	if v := a.issues.ModalView(""); !strings.Contains(v, "Key") || !strings.Contains(v, "ux:some-thing") {
		t.Errorf("a wide list lacks the key:\n%s", v)
	}
	if w := fitIssueColumns(issueColsFor(issueKeyMinWidth), issueKeyMinWidth)[2].Width; w < 40 {
		t.Errorf("the title has %d cells beside the key, want 40 or more", w)
	}
	a.issues.SetSize(issueKeyMinWidth-1, 20)
	if v := a.issues.ModalView(""); strings.Contains(v, "ux:some-thing") || !strings.Contains(v, "open one") {
		t.Errorf("a narrower list:\n%s", v)
	}
}
