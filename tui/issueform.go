package tui

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/google/shlex"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// issueFormPurpose is what the issue form submits.
type issueFormPurpose int

const (
	issueFormNew     issueFormPurpose = iota // issue new
	issueFormEdit                            // issue edit
	issueFormPropose                         // issue propose
	issueFormDecide                          // issue decide
)

type issueRowKind int

const (
	issueRowText         issueRowKind = iota
	issueRowProposal                  // ←/→ picks one of the issue's proposals, or none
	issueRowAuthority                 // enter opens the authority picker
	issueRowMode                      // ←/→ / space: start a task, or drop the issue with no task
	issueRowConversation              // ←/→ / space: with a task named, resume the agent's conversation too
	issueRowDeliver                   // ←/→ picks what the task leaves behind: commit, land or none
	issueRowSubmit
)

// Row labels: the form's values are read back by label, so a row cannot be
// read under a name it was not built with.
const (
	issueLblTitle     = "title"
	issueLblBody      = "body"
	issueLblKey       = "key"
	issueLblRepo      = "repo"
	issueLblAgent     = "agent"
	issueLblText      = "text"
	issueLblDeadline  = "deadline"
	issueLblProposal  = "proposal"
	issueLblAuth      = "authority"
	issueLblMode      = "action"
	issueLblTask      = "task"
	issueLblConv      = "conv"
	issueLblDeliver   = "deliver"
	issueLblArgs      = "args"
	issueNewProposals = 3 // proposal rows of the new-issue form; more through `issue propose`
	// The decision form's run rows: the rest of `session new`'s run options
	// (issue-tracker spec Amendment 14), read through the verb (runOpts).
	issueLblKind     = "kind"
	issueLblTurnEnd  = "turn end"
	issueLblQuiet    = "quiet"
	issueLblBlocked  = "blocked"
	issueLblQueue    = "queue"
	issueLblPty      = "pty"
	issueLblRecord   = "record"
	issueLblWorktree = "worktree"
	issueLblInject   = "inject"
)

// issueRunRows are the decision form's run rows, in the order they show, with
// their placeholders: empty is the default, and nothing is sent for it.
var issueRunRows = []struct{ label, placeholder string }{
	{issueLblKind, "interactive (or oneshot / stream)"},
	{issueLblTurnEnd, "any (off|quiet|lifecycle|program|any)"},
	{issueLblQuiet, "5m"},
	{issueLblBlocked, "5m"},
	{issueLblQueue, "1h (0 = none)"},
	{issueLblPty, "default (on|off): the kind's"},
	{issueLblRecord, "default (on|off): the server's"},
	{issueLblWorktree, "default (on|off): the root's"},
	{issueLblInject, "default (on|off): the root's"},
}

type issueFormRow struct {
	kind  issueRowKind
	label string
	input textinput.Model
}

// IssueFormModel is the issue forms: the new-issue form, the edit form (filled
// with what the issue holds, only what changed is sent), the propose form and
// the decision form. The decision form picks one of the issue's proposals
// and/or takes free text, a deadline and the started task's authority, whose
// default is the new-session default (D23): what `session new` would grant.
type IssueFormModel struct {
	open    bool
	purpose issueFormPurpose
	id      string // edit / propose / decide: the issue, 32 hex
	rows    []issueFormRow
	cur     int
	// was is the edit form as opened, by label: only a row that differs is sent.
	was map[string]string
	// editProposals is how many proposal rows the edit form holds.
	editProposals int
	// proposals are the decision form's choices; pick is the chosen one, -1 none.
	proposals []string
	pick      int
	// drop answers "do not do this": no task, the issue closes as dropped and the
	// text is the reason. Then the proposal, deadline and authority are not sent.
	drop bool
	// deliver is what the started task leaves behind (--deliver); commit unless
	// the decider moves it.
	deliver protocol.IssueDeliver
	auth    Authority
	// seen is the decide form's issue as it was read (edited_at, unix ns); the
	// decision names it so an edit made since refuses it.
	seen uint64
	// ended are the tasks the decision form's task row may name (an id or a
	// prefix of one): the ended tasks the task list held when it opened, newest
	// first. conv resumes the agent's conversation with the named task.
	ended []protocol.TaskInfo
	conv  bool
	err   string
	w, h  int
}

func NewIssueForm() IssueFormModel { return IssueFormModel{pick: -1} }

func (m *IssueFormModel) IsOpen() bool { return m.open }
func (m *IssueFormModel) Close()       { m.open = false }

// Hide and Show let the authority picker take the screen and give it back
// with the form's values kept.
func (m *IssueFormModel) Hide()                { m.open = false }
func (m *IssueFormModel) Show()                { m.open = true }
func (m *IssueFormModel) SetSize(w, h int)     { m.w, m.h = w, h }
func (m *IssueFormModel) Authority() Authority { return m.auth }

// SetAuthority replaces the decision's authority (the picker's answer).
func (m *IssueFormModel) SetAuthority(au Authority) { m.auth = au }

// AuthorityFocused reports whether the cursor is on the authority row.
func (m *IssueFormModel) AuthorityFocused() bool {
	return m.open && m.cur < len(m.rows) && m.rows[m.cur].kind == issueRowAuthority
}

func newIssueInput(placeholder string, limit int) textinput.Model {
	in := textinput.New()
	in.Width = 56
	in.CharLimit = limit
	in.Placeholder = placeholder
	return in
}

func (m *IssueFormModel) reset(p issueFormPurpose, id string) {
	*m = IssueFormModel{open: true, purpose: p, id: id, pick: -1, deliver: protocol.IssueDeliver_Commit, w: m.w, h: m.h}
}

func (m *IssueFormModel) text(label, placeholder string, limit int, value string) {
	in := newIssueInput(placeholder, limit)
	in.SetValue(value)
	m.rows = append(m.rows, issueFormRow{kind: issueRowText, label: label, input: in})
}

func (m *IssueFormModel) finish() {
	m.rows = append(m.rows, issueFormRow{kind: issueRowSubmit, label: "submit"})
	m.cur = 0
	m.focusCur()
}

func (m *IssueFormModel) focusCur() {
	for i := range m.rows {
		if m.rows[i].kind == issueRowText {
			m.rows[i].input.Blur()
		}
	}
	if m.cur < len(m.rows) && m.rows[m.cur].kind == issueRowText {
		m.rows[m.cur].input.Focus()
		m.rows[m.cur].input.CursorEnd()
	}
}

// OpenIssueNew opens the new-issue form: a title and body, an optional key
// (an issue filed under a key already held is not filed twice), the repo and
// agent the decision will start its task with, and up to three proposals.
func (m *IssueFormModel) OpenIssueNew(repo string) {
	m.reset(issueFormNew, "")
	m.text(issueLblTitle, "what is wrong (required)", 4096, "")
	m.text(issueLblBody, "details", 0, "")
	m.text(issueLblKey, "dedup key (optional)", 4096, "")
	m.text(issueLblRepo, "repo the task will work in", 4096, repo)
	m.text(issueLblAgent, "agent (default: the server's)", 64, "")
	m.text(issueLblArgs, "the agent's args, shell-quoted (kept with the issue)", 0, "")
	for i := 1; i <= issueNewProposals; i++ {
		m.text(fmt.Sprintf("%s %d", issueLblProposal, i), "a way to fix it (optional)", 0, "")
	}
	m.finish()
}

// issueEditProposalLabel is the edit form's row for proposal n, numbered from
// 0 as `issue show` and `issue edit --proposal` number it.
func issueEditProposalLabel(n int) string { return fmt.Sprintf("%s [%d]", issueLblProposal, n) }

// OpenIssueEdit opens the edit form filled with the issue's stored values, a
// row per proposal among them: a changed proposal row is rewritten in place
// (`issue edit --proposal N --text T`).
func (m *IssueFormModel) OpenIssueEdit(d protocol.IssueDetail) {
	m.reset(issueFormEdit, issueHexOf(d.Row.Id))
	m.text(issueLblTitle, "", 4096, string(d.Row.Title))
	m.text(issueLblBody, "", 0, string(d.Body))
	m.text(issueLblRepo, "", 4096, string(d.Row.Repo))
	m.text(issueLblAgent, "", 64, string(d.Agent))
	m.text(issueLblArgs, "the agent's args, shell-quoted (empty clears them)", 0, cli.ShellQuoteArgs(d.AgentArgs.AsStrings()))
	for n, p := range d.Proposals {
		m.text(issueEditProposalLabel(n), "a proposal cannot be emptied", 0, string(p.Text))
	}
	m.editProposals = len(d.Proposals)
	// was is each row as it SHOWS the stored value, not the value itself: a
	// row holds one line, so a body or proposal with a newline would otherwise
	// read as changed untouched, and be sent back flattened.
	m.was = map[string]string{}
	for _, r := range m.rows {
		if r.kind == issueRowText {
			m.was[r.label] = r.input.Value()
		}
	}
	m.finish()
}

// changedProposals are the numbers of the edit form's proposal rows that
// differ from what the form opened with, in order.
func (m *IssueFormModel) changedProposals() []int {
	ch := m.changed()
	var out []int
	for n := 0; n < m.editProposals; n++ {
		if _, ok := ch[issueEditProposalLabel(n)]; ok {
			out = append(out, n)
		}
	}
	return out
}

// OpenIssuePropose opens the propose form on issue id.
func (m *IssueFormModel) OpenIssuePropose(id string) {
	m.reset(issueFormPropose, id)
	m.text(issueLblText, "a way to fix it", 0, "")
	m.finish()
}

// OpenIssueDecide opens the decision form on d: its proposals to pick from,
// free text, the deadline, the started task's authority, starting from au
// (the caller passes the new-session default), and the task row: empty starts
// a new task, an id or prefix of one of tasks' ended tasks resumes it.
func (m *IssueFormModel) OpenIssueDecide(d protocol.IssueDetail, au Authority, tasks []protocol.TaskInfo) {
	m.reset(issueFormDecide, issueHexOf(d.Row.Id))
	for _, p := range d.Proposals {
		m.proposals = append(m.proposals, string(p.Text))
	}
	m.auth = au
	m.seen = d.Row.EditedAt
	m.ended = endedTasks(tasks)
	if len(m.proposals) > 0 {
		m.rows = append(m.rows, issueFormRow{kind: issueRowProposal, label: issueLblProposal})
	}
	m.text(issueLblText, "free text for the task, or the reason when dropping", 0, "")
	m.text(issueLblDeadline, "1h", 32, "1h")
	m.text(issueLblTask, "empty: a new task; an ended task's id (or prefix): resume it", 32, "")
	m.rows = append(m.rows, issueFormRow{kind: issueRowConversation, label: issueLblConv})
	// The run's agent and its args, for this decision only: `--agent` and
	// `--agent-arg`. Empty agent keeps the issue's (with a task named and no
	// issue agent, the task's recorded one).
	issueAgent := string(d.Agent)
	if issueAgent == "" {
		issueAgent = "none: a resumed task's own"
	}
	m.text(issueLblAgent, "empty: the issue's agent ("+issueAgent+")", 64, "")
	argsHint := "agent args for this run, shell-quoted (e.g. --model o3)"
	if ia := d.AgentArgs.AsStrings(); len(ia) != 0 {
		argsHint = "empty: the issue's (" + cli.ShellQuoteArgs(ia) + ") with its agent; \"\" = none"
	}
	m.text(issueLblArgs, argsHint, 0, "")
	for _, r := range issueRunRows {
		m.text(r.label, r.placeholder, 64, "")
	}
	m.rows = append(m.rows, issueFormRow{kind: issueRowDeliver, label: issueLblDeliver})
	m.rows = append(m.rows, issueFormRow{kind: issueRowAuthority, label: issueLblAuth})
	m.rows = append(m.rows, issueFormRow{kind: issueRowMode, label: issueLblMode})
	m.finish()
}

// endedTasks are the tasks a decision may resume: ended (succeeded, failed,
// cancelled) and not a credential task, newest ended first. The server checks
// again; this is what the form offers.
func endedTasks(rows []protocol.TaskInfo) []protocol.TaskInfo {
	var out []protocol.TaskInfo
	for _, r := range rows {
		switch r.Status {
		case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
			if r.Kind != protocol.TaskKind_Credential {
				out = append(out, r)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].EndedAt > out[j].EndedAt })
	return out
}

// taskMatch resolves the task row: ok false with no error for an empty row (a
// new task), the one ended task whose id starts with what was typed, or why not.
func (m *IssueFormModel) taskMatch() (protocol.TaskInfo, bool, error) {
	typed := strings.ToLower(strings.TrimSpace(m.value(issueLblTask)))
	if typed == "" {
		return protocol.TaskInfo{}, false, nil
	}
	var hits []protocol.TaskInfo
	for _, t := range m.ended {
		if strings.HasPrefix(fmt.Sprintf("%x", t.Id.Id[:]), typed) {
			hits = append(hits, t)
		}
	}
	switch len(hits) {
	case 0:
		return protocol.TaskInfo{}, false, fmt.Errorf("task %q: no ended task in the list starts with it", typed)
	case 1:
		return hits[0], true, nil
	}
	return protocol.TaskInfo{}, false, fmt.Errorf("task %q: %d ended tasks start with it: type more", typed, len(hits))
}

func issueHexOf(id protocol.IssueID) string { return fmt.Sprintf("%x", id.Id[:]) }

func (m *IssueFormModel) value(label string) string {
	for _, r := range m.rows {
		if r.label == label {
			return r.input.Value()
		}
	}
	return ""
}

// Update applies one key; true means "submit" with a form that passed Check.
// Enter on the authority row is the caller's (it opens the picker).
func (m *IssueFormModel) Update(msg tea.KeyMsg) bool {
	if len(m.rows) == 0 {
		return false
	}
	step := func(d int) {
		m.cur = (m.cur + d + len(m.rows)) % len(m.rows)
		m.focusCur()
	}
	switch msg.String() {
	case "tab", "down":
		step(+1)
		return false
	case "shift+tab", "up":
		step(-1)
		return false
	}
	m.err = ""
	row := &m.rows[m.cur]
	switch row.kind {
	case issueRowSubmit:
		if msg.Type == tea.KeyEnter {
			if err := m.Check(); err != nil {
				m.err = err.Error()
				return false
			}
			return true
		}
	case issueRowProposal:
		n := len(m.proposals)
		switch msg.String() {
		case "right":
			m.pick++
			if m.pick >= n {
				m.pick = -1
			}
		case "left":
			m.pick--
			if m.pick < -1 {
				m.pick = n - 1
			}
		}
	case issueRowMode:
		switch msg.String() {
		case "left", "right", " ":
			m.drop = !m.drop
		}
	case issueRowConversation:
		switch msg.String() {
		case "left", "right", " ":
			m.conv = !m.conv
		}
	case issueRowDeliver:
		n := protocol.IssueDeliver(len(verb.IssueDeliverNames))
		switch msg.String() {
		case "right", " ":
			m.deliver = (m.deliver + 1) % n
		case "left":
			m.deliver = (m.deliver + n - 1) % n
		}
	case issueRowAuthority:
		// enter is handled by inIssueForm.
	default:
		if msg.Type == tea.KeyEnter {
			step(+1)
			return false
		}
		row.input, _ = row.input.Update(msg)
	}
	return false
}

// Check is what the form refuses before anything is sent; the server's own
// bounds (lengths, UTF-8) are answered by the request itself.
func (m *IssueFormModel) Check() error {
	switch m.purpose {
	case issueFormNew:
		if strings.TrimSpace(m.value(issueLblTitle)) == "" {
			return errors.New("a title is required")
		}
		if _, err := m.agentArgs(); err != nil {
			return err
		}
	case issueFormEdit:
		if len(m.changed()) == 0 {
			return errors.New("nothing changed")
		}
		if _, err := m.agentArgs(); err != nil {
			return err
		}
		if _, ok := m.changed()[issueLblTitle]; ok && strings.TrimSpace(m.value(issueLblTitle)) == "" {
			return errors.New("the title cannot be emptied")
		}
		// One edit rewrites one proposal (the wire names one), and never empties
		// one: there is no removing a proposal.
		props := m.changedProposals()
		if len(props) > 1 {
			return fmt.Errorf("proposals %v changed: an edit rewrites one proposal; submit one, then edit again", props)
		}
		if len(props) == 1 && strings.TrimSpace(m.value(issueEditProposalLabel(props[0]))) == "" {
			return fmt.Errorf("proposal [%d] cannot be emptied: there is no removing a proposal", props[0])
		}
	case issueFormPropose:
		if strings.TrimSpace(m.value(issueLblText)) == "" {
			return errors.New("the proposal text is empty")
		}
	case issueFormDecide:
		if m.drop {
			if strings.TrimSpace(m.value(issueLblText)) == "" {
				return errors.New("type the reason: a dropped issue keeps it as the decision")
			}
			if strings.TrimSpace(m.value(issueLblTask)) != "" || m.conv {
				return errors.New("a drop starts no task: empty the task row and turn conv off")
			}
			if strings.TrimSpace(m.value(issueLblAgent)) != "" || strings.TrimSpace(m.value(issueLblArgs)) != "" {
				return errors.New("a drop starts no task: empty the agent and args rows")
			}
			for _, r := range issueRunRows {
				if strings.TrimSpace(m.value(r.label)) != "" {
					return fmt.Errorf("a drop starts no task: empty the %s row", r.label)
				}
			}
			return nil
		}
		if _, err := m.agentArgs(); err != nil {
			return err
		}
		if _, err := m.runOpts(); err != nil {
			return err
		}
		if m.pick < 0 && strings.TrimSpace(m.value(issueLblText)) == "" {
			return errors.New("pick a proposal or type text: a decision that names nothing starts nothing")
		}
		if _, err := m.deadline(); err != nil {
			return err
		}
		_, named, err := m.taskMatch()
		if err != nil {
			return err
		}
		if m.conv && !named {
			return errors.New("conv resumes a task's conversation: name the task to resume")
		}
	}
	return nil
}

// changed is the edit form's rows that differ from what it opened with.
func (m *IssueFormModel) changed() map[string]string {
	out := map[string]string{}
	for l, was := range m.was {
		if now := m.value(l); now != was {
			out[l] = now
		}
	}
	return out
}

// deadline reads the deadline row: empty leaves the server's default (1h).
func (m *IssueFormModel) deadline() (time.Duration, error) {
	s := strings.TrimSpace(m.value(issueLblDeadline))
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("deadline %q: %v", s, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("deadline %s: a duration cannot be negative", s)
	}
	return d, nil
}

// agentArgs reads the decision form's args row, split as the TUI's command line
// and its session forms split (shlex); nil when empty.
func (m *IssueFormModel) agentArgs() ([]string, error) {
	raw := strings.TrimSpace(m.value(issueLblArgs))
	if raw == "" {
		return nil, nil
	}
	args, err := shlex.Split(raw)
	if err != nil {
		return nil, fmt.Errorf("args: %v", err)
	}
	return args, nil
}

// runArgs is the decision form's run rows as `issue decide`'s flags.
func (m *IssueFormModel) runArgs() ([]string, error) {
	val := func(l string) string { return strings.TrimSpace(m.value(l)) }
	var args []string
	switch v := val(issueLblKind); v {
	case "", "interactive":
	case "oneshot", "stream":
		args = append(args, "--"+v)
	default:
		return nil, fmt.Errorf("kind: %q: want interactive, oneshot or stream", v)
	}
	for _, d := range []struct{ label, flag string }{{issueLblTurnEnd, "--turn-end"}, {issueLblQuiet, "--quiet"},
		{issueLblBlocked, "--blocked"}, {issueLblQueue, "--queue-timeout"}} {
		if v := val(d.label); v != "" {
			args = append(args, d.flag, v)
		}
	}
	for _, p := range []struct{ label, flag string }{{issueLblPty, "pty"}, {issueLblRecord, "record"},
		{issueLblWorktree, "worktree"}, {issueLblInject, "inject"}} {
		switch v := val(p.label); v {
		case "", "default":
		case "on":
			args = append(args, "--"+p.flag)
		case "off":
			args = append(args, "--no-"+p.flag)
		default:
			return nil, fmt.Errorf("%s: %q: want default, on or off", p.label, v)
		}
	}
	return args, nil
}

// runOpts reads the run rows through `issue decide`'s own grammar and builder
// (session new's pair rules, --turn-end's words, cli.IssueOptsFromDecide), so
// the form adds no second reader of them.
func (m *IssueFormModel) runOpts() (cli.IssueOpts, error) {
	args, err := m.runArgs()
	if err != nil {
		return cli.IssueOpts{}, err
	}
	a, err := verb.ParseCmdIssueDecide(verb.TUI, append(args, "--text", "x", m.id), nil)
	if err != nil {
		return cli.IssueOpts{}, err
	}
	return cli.IssueOptsFromDecide(a)
}

// NewAction is the new-issue form as the verb `issue new` parses it.
func (m *IssueFormModel) NewAction() verb.IssueNewAction {
	a := verb.IssueNewAction{
		Title: m.value(issueLblTitle), Key: m.value(issueLblKey),
		Repo: m.value(issueLblRepo), Agent: m.value(issueLblAgent),
	}
	if b := m.value(issueLblBody); b != "" {
		a.Body, a.BodyPresent = b, true
	}
	a.ExtraArgs, _ = m.agentArgs()
	for i := 1; i <= issueNewProposals; i++ {
		if p := strings.TrimSpace(m.value(fmt.Sprintf("%s %d", issueLblProposal, i))); p != "" {
			a.Proposals = append(a.Proposals, p)
		}
	}
	return a
}

// EditAction is the edit form as `issue edit` parses it: only what changed. A
// body emptied on purpose is sent as present-and-empty.
func (m *IssueFormModel) EditAction() verb.IssueEditAction {
	ch := m.changed()
	a := verb.IssueEditAction{ID: m.id, Title: ch[issueLblTitle], Repo: ch[issueLblRepo], Agent: ch[issueLblAgent]}
	if b, ok := ch[issueLblBody]; ok {
		a.Body, a.BodyPresent = b, true
	}
	if _, ok := ch[issueLblArgs]; ok {
		// The row replaces the whole list; emptied, it clears it (`--agent-arg ""`).
		a.ExtraArgs, _ = m.agentArgs()
		if len(a.ExtraArgs) == 0 {
			a.ExtraArgs = []string{""}
		}
	}
	if props := m.changedProposals(); len(props) == 1 {
		a.Proposal, a.ProposalPresent = uint(props[0]), true
		a.Text = strings.TrimSpace(m.value(issueEditProposalLabel(props[0])))
	}
	return a
}

// ProposeAction is the propose form as `issue propose` parses it.
func (m *IssueFormModel) ProposeAction() verb.IssueProposeAction {
	return verb.IssueProposeAction{ID: m.id, Text: strings.TrimSpace(m.value(issueLblText))}
}

// DecideOpts is the decision form as cli.IssueDecide takes it. The authority
// is always sent, whole: the form shows it, so what it shows is what is granted.
func (m *IssueFormModel) DecideOpts() cli.IssueOpts {
	if m.drop {
		// A drop starts no task: the reason and the staleness check, nothing the
		// task would hold.
		return cli.IssueOpts{Drop: true, Text: strings.TrimSpace(m.value(issueLblText)), SeenEditedAt: m.seen}
	}
	au := m.auth
	o := cli.IssueOpts{
		Text:            strings.TrimSpace(m.value(issueLblText)),
		SeenEditedAt:    m.seen,
		Caps:            &au.Caps,
		ScopePresent:    true,
		Scope:           au.Scope,
		Overrides:       au.Overrides,
		GrantConditions: au.GrantConditions,
		DelegateCaps:    &au.DelegateCaps,
		DelegateScope:   &au.DelegateScope,
		SpawnDepth:      &au.SpawnDepth,
		MaxDescendants:  &au.MaxDescendants,
	}
	deliver := m.deliver
	o.Deliver = &deliver
	o.Agent = strings.TrimSpace(m.value(issueLblAgent))
	o.AgentArgs, _ = m.agentArgs()
	if m.pick >= 0 {
		o.Proposal, o.ProposalPresent = m.pick, true
	}
	o.Deadline, _ = m.deadline()
	if t, ok, _ := m.taskMatch(); ok {
		o.Task, o.ResumeConversation = fmt.Sprintf("%x", t.Id.Id[:]), m.conv
	}
	run, _ := m.runOpts() // Check refused an unreadable row
	return o.WithRunOf(run)
}

var issueFormTitles = map[issueFormPurpose]string{
	issueFormNew: "issue new", issueFormEdit: "issue edit", issueFormPropose: "issue propose", issueFormDecide: "issue decide",
}

func (m *IssueFormModel) View() string {
	var b strings.Builder
	title := issueFormTitles[m.purpose]
	if m.id != "" {
		title += " " + schedShort(m.id)
	}
	b.WriteString(FocusedStyle.Render(title) + "\n\n")
	if m.purpose == issueFormDecide {
		_, named, _ := m.taskMatch()
		switch {
		case m.drop:
			b.WriteString(MutedStyle.Render("closes the issue as dropped, no task: needs issue_decide") + "\n")
		case named:
			b.WriteString(MutedStyle.Render("resumes the named ended task now: needs issue_decide and resume") + "\n")
		default:
			b.WriteString(MutedStyle.Render("starts a task now: needs issue_decide and spawn") + "\n")
		}
	}
	mark := func(i int) string {
		if i == m.cur {
			return "▸ "
		}
		return "  "
	}
	head := b.String()
	b.Reset()
	chunks := make([]string, len(m.rows))
	for i, r := range m.rows {
		b.Reset()
		switch r.kind {
		case issueRowText:
			b.WriteString(fmt.Sprintf("%s%-9s %s\n", mark(i), r.label, r.input.View()))
			if r.label == issueLblTask && m.purpose == issueFormDecide {
				b.WriteString(MutedStyle.Render(m.taskLine()) + "\n")
			}
		case issueRowProposal:
			v := "(none)"
			if m.pick >= 0 {
				v = fmt.Sprintf("%d: %s", m.pick, oneLineClip(m.proposals[m.pick], 40))
			}
			b.WriteString(fmt.Sprintf("%s%-9s ◂ %s ▸\n", mark(i), r.label, v))
			if m.pick >= 0 {
				// The row above is a handle; what will be started is this, whole.
				b.WriteString(MutedStyle.Render(lipgloss.NewStyle().Width(m.innerWidth()-2).Render(cli.IssueOneLine(m.proposals[m.pick]))) + "\n")
			}
		case issueRowAuthority:
			b.WriteString(fmt.Sprintf("%s%-9s %s %s  %s\n", mark(i), r.label, cli.CapsLabel(m.auth.Caps), cli.ScopeLabel(m.auth.Scope),
				MutedStyle.Render("(enter: edit)")))
		case issueRowMode:
			v := "start a task"
			if m.drop {
				v = "drop: no task, the text is the reason"
			}
			b.WriteString(fmt.Sprintf("%s%-9s ◂ %s ▸\n", mark(i), r.label, v))
		case issueRowConversation:
			v := "off: the agent starts fresh in the task's worktree"
			if m.conv {
				v = "on: resume the agent's own conversation too"
			}
			b.WriteString(fmt.Sprintf("%s%-9s ◂ %s ▸\n", mark(i), r.label, v))
		case issueRowDeliver:
			if m.drop {
				b.WriteString(MutedStyle.Render(fmt.Sprintf("%s%-9s (a drop starts no task)", mark(i), r.label)) + "\n")
				break
			}
			b.WriteString(fmt.Sprintf("%s%-9s ◂ %s ▸  %s\n", mark(i), r.label, verb.IssueDeliverName(m.deliver),
				MutedStyle.Render(issueDeliverHint[m.deliver])))
		case issueRowSubmit:
			b.WriteString(mark(i) + "[ submit ]\n")
		}
		chunks[i] = b.String()
	}
	b.Reset()
	if m.err != "" {
		b.WriteString(ErrorStyle.Render(m.err) + "\n")
	}
	b.WriteString(MutedStyle.Render("↑/↓ tab move · ←/→ choose a proposal, conv, the delivery or the action · enter on [ submit ] sends · esc close"))
	foot := b.String()
	body := issueFormWindow(chunks, m.cur, m.rowBudget(head, foot))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).Width(m.boxWidth()).Render(head + body + foot)
}

// rowBudget is how many lines the rows may take: the terminal's height less
// the border, the head and the foot as they wrap at the form's width; 0 = no
// height known, so no limit.
func (m *IssueFormModel) rowBudget(head, foot string) int {
	if m.h <= 0 {
		return 0
	}
	lines := func(s string) int {
		return lipgloss.Height(lipgloss.NewStyle().Width(m.innerWidth()).Render(strings.TrimSuffix(s, "\n")))
	}
	n := m.h - 1 - 2 - lines(head) - lines(foot) // the overlay is a line short of the terminal; the border is two
	if n < 3 {
		n = 3
	}
	return n
}

// issueFormWindow is the rows that fit budget lines, scrolled so the cursor's
// row shows, with a line saying how many rows are above and below. budget 0,
// or rows that fit, show whole.
func issueFormWindow(chunks []string, cur, budget int) string {
	height := func(c string) int { return strings.Count(c, "\n") }
	total := 0
	for _, c := range chunks {
		total += height(c)
	}
	if budget <= 0 || total <= budget {
		return strings.Join(chunks, "")
	}
	room := budget - 2 // the two "more" lines
	start, end, used := cur, cur+1, height(chunks[cur])
	for {
		grew := false
		if end < len(chunks) && used+height(chunks[end]) <= room {
			used += height(chunks[end])
			end++
			grew = true
		}
		if start > 0 && used+height(chunks[start-1]) <= room {
			start--
			used += height(chunks[start])
			grew = true
		}
		if !grew {
			break
		}
	}
	var b strings.Builder
	if start > 0 {
		b.WriteString(MutedStyle.Render(fmt.Sprintf("  ↑ %d more", start)) + "\n")
	} else {
		b.WriteString("\n")
	}
	b.WriteString(strings.Join(chunks[start:end], ""))
	if end < len(chunks) {
		b.WriteString(MutedStyle.Render(fmt.Sprintf("  ↓ %d more", len(chunks)-end)) + "\n")
	} else {
		b.WriteString("\n")
	}
	return b.String()
}

// taskLine is what the task row resolves to, shown under it.
func (m *IssueFormModel) taskLine() string {
	t, ok, err := m.taskMatch()
	switch {
	case err != nil:
		return "  " + err.Error()
	case !ok:
		return fmt.Sprintf("  a new task (%d ended tasks can be named)", len(m.ended))
	}
	return fmt.Sprintf("  resume %s  %v  %s  %s", schedShort(fmt.Sprintf("%x", t.Id.Id[:])), t.Status,
		oneLineClip(string(t.RepoPath), 30), oneLineClip(string(t.Prompt), 30))
}

// boxWidth is the form's width: the terminal less its margin, between 40 and 100.
func (m *IssueFormModel) boxWidth() int {
	w := m.w - 4
	if w > 100 {
		w = 100
	}
	if w < 40 {
		w = 40
	}
	return w
}

// innerWidth is the width of the text inside the border and padding.
func (m *IssueFormModel) innerWidth() int { return m.boxWidth() - 2 }

// issueDeliverHint is the delivery row's gloss: what the task is told, and that
// commit and land are checked when it ends.
var issueDeliverHint = map[protocol.IssueDeliver]string{
	protocol.IssueDeliver_None:   "investigation: leaves nothing",
	protocol.IssueDeliver_Commit: "commit on its branch, not landed (checked)",
	protocol.IssueDeliver_Land:   "commit and land per the repo's rules (checked)",
}

func oneLineClip(s string, n int) string {
	s = cli.IssueOneLine(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// inIssueForm owns every key while the issue form is open. Enter on the
// authority row opens the picker; enter on [ submit ] sends through the same
// tuiVerbs / cli functions the typed verbs reach.
func (a *App) inIssueForm(msg tea.KeyMsg) tea.Cmd {
	if msg.Type == tea.KeyEnter && a.issueForm.AuthorityFocused() {
		a.issueForm.Hide()
		a.authorityPicker.SetSize(a.width, a.overlayHeight())
		a.authorityPicker.OpenIssue(a.issueForm.Authority(), a.tasks.Rows())
		if a.client != nil {
			return DoActionViews(a.client, "picker")
		}
		return nil
	}
	if msg.Type == tea.KeyEsc {
		a.issueForm.Close()
		return nil
	}
	if !a.issueForm.Update(msg) {
		return nil
	}
	f := &a.issueForm
	h := tuiVerbs{a}
	var cmd tea.Cmd
	switch f.purpose {
	case issueFormNew:
		cmd = h.IssueNew(f.NewAction())
	case issueFormEdit:
		cmd = h.IssueEdit(f.EditAction())
	case issueFormPropose:
		cmd = h.IssuePropose(f.ProposeAction())
	case issueFormDecide:
		cmd = h.issueDecideOpts(f.id, f.DecideOpts())
	}
	f.Close()
	return cmd
}
