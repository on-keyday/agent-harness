package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The server-kept issue list (docs/superpowers/specs/2026-12-09-issue-tracker-design.md):
// the client methods the CLI, the TUI and the wasm bridge share, the builders
// from the parsed flags, and the text and JSON the rows and the detail render
// as. A text field rides a payload stream beside its request, as a schedule's
// prompt does, so a request of any text size fits one datagram.

// --- the request: IssueOpts and its builders ---

// IssueOpts is what an issue verb names. A zero value means "not named", which
// on an edit leaves the stored value alone; the *Present fields exist where
// the zero value is itself an answer (--body "", --proposal 0).
type IssueOpts struct {
	// Agent: on new / edit the issue's agent; on decide the agent the run uses
	// instead of the issue's, for that decision only ("" = the issue's).
	Title, Body, Key, Repo, Agent string
	BodyPresent                   bool // --body was typed, "" included: an edit empties the body
	Proposals                     []string

	// decide: the proposal chosen and the free text. edit: the proposal
	// rewritten in place (ProposalPresent) and its new text.
	Text            string
	Proposal        int
	ProposalPresent bool
	// Drop is "do not do this": no task, the issue closes as dropped, Text is the
	// reason. It carries no proposal, deadline, runner or authority.
	Drop         bool
	Deadline     time.Duration // 0 = the server's default (1h)
	SeenEditedAt uint64        // 0 = not stated (no staleness check)
	// Deliver is what the task leaves behind; nil = the server's default (commit).
	Deliver  *protocol.IssueDeliver
	Selector *protocol.RunnerSelector
	// Task is the ended task (32 hex) a decision resumes instead of creating
	// one, "" = create. ResumeConversation also resumes the agent's own
	// conversation; it needs Task.
	Task               string
	ResumeConversation bool
	// AgentArgs are the --agent-arg values as typed: on new / edit the issue's
	// own list, on decide the run's. Empty = not named (new: none; edit: keep;
	// decide: the issue's when the run uses its agent). A lone "" names an
	// empty list (issueAgentArgs).
	AgentArgs []string

	// The started task's authority block, as ScheduleSpecOpts': absent halves
	// are the least authority, bounded by the decider on the server.
	Caps            *protocol.Capability
	ScopePresent    bool
	Scope           protocol.TaskScope
	Overrides       []protocol.ScopeOverride
	GrantConditions []protocol.GrantCondition
	DelegateCaps    *protocol.Capability
	DelegateScope   *protocol.TaskScope
	SpawnDepth      *protocol.SpawnLimit
	MaxDescendants  *protocol.SpawnLimit
	// grantConditionsStream is the stream issueDecideBodies named for the
	// conditions; the request builder writes it onto the request.
	grantConditionsStream uint64

	// The rest of `session new`'s background options (issue tracker spec,
	// Amendment 14), each sent only when named. Quiet / Blocked / TurnEnd nil
	// = a background open's defaults; QueueTimeout nil = the decision's 1h (a
	// named 0 = none); Kind nil = interactive; SizeSet false = no size;
	// Record / Pty nil = the server's / the kind's default; Worktree / Inject
	// nil = the root's (or the resumed task's) choice.
	Quiet, Blocked, QueueTimeout *time.Duration
	TurnEnd                      *protocol.TurnEndSignal
	Kind                         *protocol.TaskKind
	SizeSet                      bool
	Rows, Cols                   uint16
	Record, Pty                  *bool
	Worktree, Inject             *bool
}

// WithRunOf is o with r's `session new` run options (the fields runOptsNamed
// reads), for a form that builds the rest of a decision itself and reads its
// run rows through IssueOptsFromDecide.
func (o IssueOpts) WithRunOf(r IssueOpts) IssueOpts {
	o.Quiet, o.Blocked, o.QueueTimeout, o.TurnEnd, o.Kind = r.Quiet, r.Blocked, r.QueueTimeout, r.TurnEnd, r.Kind
	o.SizeSet, o.Rows, o.Cols = r.SizeSet, r.Rows, r.Cols
	o.Record, o.Pty, o.Worktree, o.Inject = r.Record, r.Pty, r.Worktree, r.Inject
	return o
}

// runOptsNamed reports whether o names any of `session new`'s run options
// beyond the deadline, runner and authority (what a drop refuses).
func (o IssueOpts) runOptsNamed() bool {
	return o.Quiet != nil || o.Blocked != nil || o.QueueTimeout != nil || o.TurnEnd != nil || o.Kind != nil ||
		o.SizeSet || o.Record != nil || o.Pty != nil || o.Worktree != nil || o.Inject != nil
}

// IssueOptsFromNew, IssueOptsFromEdit and IssueOptsFromDecide are the one place
// each verb's parsed flags become IssueOpts. The CLI, the TUI and the wasm
// bridge all call them.
func IssueOptsFromNew(a verb.IssueNewAction) IssueOpts {
	return IssueOpts{Title: a.Title, Body: a.Body, BodyPresent: a.BodyPresent, Key: a.Key, Repo: a.Repo, Agent: a.Agent,
		AgentArgs: a.ExtraArgs, Proposals: nonEmpty(a.Proposals)}
}

func IssueOptsFromEdit(a verb.IssueEditAction) IssueOpts {
	return IssueOpts{Title: a.Title, Body: a.Body, BodyPresent: a.BodyPresent, Repo: a.Repo, Agent: a.Agent, AgentArgs: a.ExtraArgs,
		Proposal: int(a.Proposal), ProposalPresent: a.ProposalPresent, Text: a.Text}
}

// issueAgentArgs is a typed --agent-arg list as the wire carries it: named is
// false when none was typed; a lone "" names an empty list (none, or on edit
// "clear"). new, edit and decide all read it here, so the rule is one rule.
func issueAgentArgs(typed []string) (args []string, named bool) {
	switch {
	case len(typed) == 0:
		return nil, false
	case len(typed) == 1 && typed[0] == "":
		return nil, true
	}
	return typed, true
}

func IssueOptsFromDecide(a verb.IssueDecideAction) (IssueOpts, error) {
	o := IssueOpts{
		Text: a.Text, Deadline: a.Deadline, Caps: a.Caps, DelegateCaps: a.DelegateCaps, DelegateScope: a.DelegateScope,
		SpawnDepth: a.SpawnDepth, MaxDescendants: a.MaxDescendants, GrantConditions: a.GrantConditions,
		Proposal: int(a.Proposal), ProposalPresent: a.ProposalPresent, SeenEditedAt: a.SeenEditedAt, Drop: a.Drop,
		Task: a.Task, ResumeConversation: a.ResumeConversation, Deliver: a.Deliver, Agent: a.Agent, AgentArgs: a.ExtraArgs,
	}
	if a.Deadline < 0 {
		return IssueOpts{}, fmt.Errorf("--deadline %s: a duration cannot be negative", a.Deadline)
	}
	if a.Runner != "" || a.Host != "" || a.IP != "" {
		sel, err := BuildSelector(SelectorOpts{Runner: a.Runner, Host: a.Host, IP: a.IP})
		if err != nil {
			return IssueOpts{}, err
		}
		o.Selector = &sel
	}
	if a.ScopePresent {
		o.ScopePresent = true
		if a.Scope != nil {
			o.Scope = *a.Scope
		}
		o.Overrides = a.Overrides
	}
	for _, nd := range []struct {
		flag string
		d    time.Duration
	}{{"--quiet", a.QuietFor}, {"--blocked", a.BlockedFor}, {"--queue-timeout", a.QueueTimeout}} {
		if nd.d < 0 {
			return IssueOpts{}, fmt.Errorf("%s %s: a duration cannot be negative", nd.flag, nd.d)
		}
	}
	// --quiet / --blocked 0 is the default, as on `session new`: sent only when
	// they say something else.
	if a.QuietFor > 0 {
		d := a.QuietFor
		o.Quiet = &d
	}
	if a.BlockedFor > 0 {
		d := a.BlockedFor
		o.Blocked = &d
	}
	if a.QueueTimeoutPresent {
		d := a.QueueTimeout
		o.QueueTimeout = &d
	}
	if a.TurnEnd != "" {
		te, err := verb.ParseTurnEnd(a.TurnEnd)
		if err != nil {
			return IssueOpts{}, err
		}
		o.TurnEnd = &te
	}
	switch {
	case a.Stream:
		k := protocol.TaskKind_Stream
		o.Kind = &k
	case a.Oneshot:
		k := protocol.TaskKind_Oneshot
		o.Kind = &k
	}
	// The size has a default (40x120, as a background open sends), so it is
	// sent unless --rows 0 --cols 0 says "no size", and never on a drop, which
	// carries nothing of the run.
	if !a.Drop && (a.Rows != 0 || a.Cols != 0) {
		if a.Rows > 0xffff || a.Cols > 0xffff {
			return IssueOpts{}, fmt.Errorf("--rows / --cols: at most 65535")
		}
		o.SizeSet, o.Rows, o.Cols = true, uint16(a.Rows), uint16(a.Cols)
	}
	o.Record = boolPair(a.Record, a.NoRecord)
	o.Pty = boolPair(a.Pty, a.NoPty)
	o.Worktree = boolPair(a.Worktree, a.NoWorktree)
	o.Inject = boolPair(a.Inject, a.NoInject)
	return o, nil
}

// boolPair is a --x / --no-x pair as one answer: true, false, or nil when
// neither was given (the verb refuses both).
func boolPair(on, off bool) *bool {
	switch {
	case on:
		v := true
		return &v
	case off:
		v := false
		return &v
	}
	return nil
}

// issueBodyOf is an IssueBody holding the text fields o names.
func issueBodyOf(o IssueOpts, withText bool) protocol.IssueBody {
	var b protocol.IssueBody
	if o.Title != "" {
		b.SetTitlePresent(true)
		b.SetTitle([]byte(o.Title))
	}
	if o.Body != "" || o.BodyPresent {
		b.SetBodyPresent(true)
		b.SetBody([]byte(o.Body))
	}
	if o.Key != "" {
		b.SetKeyPresent(true)
		b.SetKey([]byte(o.Key))
	}
	if withText && o.Text != "" {
		b.SetTextPresent(true)
		b.SetText([]byte(o.Text))
	}
	props := make([]protocol.IssueText, len(o.Proposals))
	for i, p := range o.Proposals {
		props[i].SetText([]byte(p))
	}
	b.SetProposals(props)
	return b
}

// checkIssueBody refuses text the server would refuse, before anything is
// sent: over a limit, or a proposal that is empty. The words are the server's.
func checkIssueBody(o IssueOpts) error {
	for _, c := range []struct {
		name string
		s    string
		max  int
	}{{"title", o.Title, protocol.IssueTitleMax}, {"body", o.Body, protocol.IssueBodyMax}, {"text", o.Text, protocol.IssueTextMax}} {
		if n := utf8.RuneCountInString(c.s); n > c.max {
			return fmt.Errorf("%s is %d characters, at most %d", c.name, n, c.max)
		}
	}
	if len(o.Key) > protocol.IssueKeyMax {
		return fmt.Errorf("key is %d bytes, at most %d", len(o.Key), protocol.IssueKeyMax)
	}
	if len(o.Proposals) > protocol.IssueProposalsMax {
		return fmt.Errorf("proposals is %d, at most %d", len(o.Proposals), protocol.IssueProposalsMax)
	}
	for i, p := range o.Proposals {
		if p == "" {
			return fmt.Errorf("proposal #%d is empty", i)
		}
		if n := utf8.RuneCountInString(p); n > protocol.IssueTextMax {
			return fmt.Errorf("proposal #%d is %d characters, at most %d", i, n, protocol.IssueTextMax)
		}
	}
	return nil
}

func encodeIssueBody(b protocol.IssueBody) ([]byte, error) {
	enc, err := b.EncodeCopy(nil)
	if err != nil {
		return nil, fmt.Errorf("encode issue body: %w", err)
	}
	return enc, nil
}

// --- statuses ---

// issueStatusGloss is what each status means to the person who typed the verb,
// used when the server sent no message of its own. Every status a server sends
// has one; self_refused is retired (no server sends it) and has none.
var issueStatusGloss = map[protocol.IssueStatus]string{
	protocol.IssueStatus_NoSuchIssue:        "no such issue, or it is outside your reach",
	protocol.IssueStatus_Exists:             "an issue with that key exists",
	protocol.IssueStatus_TooLong:            "a text is over its limit",
	protocol.IssueStatus_BadBody:            "the text is missing or not valid (a title is required; a decision needs --proposal or --text)",
	protocol.IssueStatus_Full:               "the list is full (the server holds 1000 live issues, 5000 archived): `issue archive` or `issue rm` a closed one; `issue rm` an archived one when the archive is full",
	protocol.IssueStatus_RepoRequired:       "the issue has no repo: `issue edit <id> --repo <path>` first",
	protocol.IssueStatus_NotOpen:            "the issue is not open",
	protocol.IssueStatus_NotClosed:          "only a closed issue can be reopened, archived or removed (`issue close` it first)",
	protocol.IssueStatus_SpawnLimit:         "your spawn limits do not allow another task",
	protocol.IssueStatus_NoCandidate:        "no connected runner serves that repo and runner selector right now",
	protocol.IssueStatus_ScopeNotPermitted:  "the scope or delegation asked for is outside your reach or your delegation bound",
	protocol.IssueStatus_BadGrantConditions: "the server refused the --grant-condition body",
	protocol.IssueStatus_NotReady:           "the server is still starting its issues; try again in a moment",
	protocol.IssueStatus_InternalError:      "the server failed; see its log",
	protocol.IssueStatus_Changed:            "the issue was edited after you read it: read it again, then decide",
	protocol.IssueStatus_TaskRunning:        "the --task named is queued, running or detached: only an ended task is resumed",
	protocol.IssueStatus_NoSuchTask:         "no such task, or it is outside your resume scope",
	protocol.IssueStatus_AgentNotPermitted:  "the agent, one of its args or the prompt is outside your agents: condition (`whoami` shows it)",
	protocol.IssueStatus_ProfileUnavailable: "no runner serving the repo advertises that agent profile (`ls` lists each runner's agents)",
	protocol.IssueStatus_RunnerDraining:     "the runner named is draining: name another, or none, and the run waits (runner drain --off takes tasks again)",
}

// issueStatusError is the error for an issue answer: nil for ok, otherwise
// `issue <verb>: <status>: <the server's message, or the gloss>`. Every status
// but ok is an error and so a non-zero exit code.
func issueStatusError(verbName string, st protocol.IssueStatus, msg []byte) error {
	if st == protocol.IssueStatus_Ok {
		return nil
	}
	what := EnumWireName(st.String())
	switch {
	case len(msg) > 0:
		what += ": " + string(msg)
	case issueStatusGloss[st] != "":
		what += ": " + issueStatusGloss[st]
	}
	return fmt.Errorf("issue %s: %s", verbName, what)
}

// --- client methods ---

func issueResponseOf(resp *protocol.TaskControlResponse) *protocol.IssueResponse {
	switch resp.Kind {
	case protocol.TaskControlKind_IssueNew:
		return resp.IssueNew()
	case protocol.TaskControlKind_IssueEdit:
		return resp.IssueEdit()
	case protocol.TaskControlKind_IssuePropose:
		return resp.IssuePropose()
	case protocol.TaskControlKind_IssueDecide:
		return resp.IssueDecide()
	case protocol.TaskControlKind_IssueClose:
		return resp.IssueClose()
	case protocol.TaskControlKind_IssueReopen:
		return resp.IssueReopen()
	case protocol.TaskControlKind_IssueRm:
		return resp.IssueRm()
	case protocol.TaskControlKind_IssueArchive:
		return resp.IssueArchive()
	case protocol.TaskControlKind_IssueUnarchive:
		return resp.IssueUnarchive()
	case protocol.TaskControlKind_IssueList:
		return resp.IssueList()
	case protocol.TaskControlKind_IssueShow:
		return resp.IssueShow()
	}
	return nil
}

func issueAnswer(verbName string, req *protocol.TaskControlRequest, resp *protocol.TaskControlResponse) (*protocol.IssueResponse, error) {
	if resp.Kind != req.Header.Kind {
		return nil, fmt.Errorf("issue %s: unexpected response kind %v", verbName, resp.Kind)
	}
	r := issueResponseOf(resp)
	if r == nil {
		return nil, fmt.Errorf("issue %s: empty response", verbName)
	}
	return r, nil
}

// issueRoundTrip sends one issue request and returns the server's answer.
func (c *Client) issueRoundTrip(ctx context.Context, verbName string, req *protocol.TaskControlRequest) (*protocol.IssueResponse, error) {
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	return issueAnswer(verbName, req, resp)
}

// issueWithPayloads sends a request whose bodies ride payload streams: bodies
// in order, then build names the stream ids.
func (c *Client) issueWithPayloads(ctx context.Context, verbName string, payloads [][]byte, build func(ids []uint64) *protocol.TaskControlRequest) (*protocol.IssueResponse, error) {
	if len(payloads) == 0 {
		return c.issueRoundTrip(ctx, verbName, build(nil))
	}
	var sent *protocol.TaskControlRequest
	res, err := c.TaskControlWithPayloads(ctx, func(ids []uint64) (*protocol.TaskControlRequest, error) {
		sent = build(ids)
		return sent, nil
	}, payloads)
	if err != nil {
		return nil, err
	}
	if res.Err != nil {
		return nil, res.Err
	}
	return issueAnswer(verbName, sent, res.Resp)
}

func parseIssueID(s string) (protocol.IssueID, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return protocol.IssueID{}, fmt.Errorf("issue id: %w", err)
	}
	if len(raw) != 16 {
		return protocol.IssueID{}, fmt.Errorf("issue id: expected 32 hex chars (16 bytes), got %d bytes", len(raw))
	}
	var id protocol.IssueID
	copy(id.Id[:], raw)
	return id, nil
}

func issueHex(id protocol.IssueID) string {
	if id == (protocol.IssueID{}) {
		return ""
	}
	return hex.EncodeToString(id.Id[:])
}

// IssueNew files an issue and returns its id (32 hex). existed is true when
// the key already names an issue: nothing was filed, and id is that issue's
// (empty when it is outside the caller's reach).
func (c *Client) IssueNew(ctx context.Context, o IssueOpts) (id string, existed bool, err error) {
	if err := checkIssueBody(o); err != nil {
		return "", false, fmt.Errorf("issue new: %w", err)
	}
	if o.Title == "" {
		return "", false, fmt.Errorf("issue new: a title is required (--title)")
	}
	enc, err := encodeIssueBody(issueBodyOf(o, false))
	if err != nil {
		return "", false, err
	}
	r, err := c.issueWithPayloads(ctx, "new", [][]byte{enc}, func(ids []uint64) *protocol.TaskControlRequest {
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_IssueNew}}
		body := protocol.IssueNewRequest{BodyStreamId: ids[0]}
		if o.Repo != "" {
			body.SetRepoPresent(true)
			body.SetRepoPath([]byte(o.Repo))
		}
		if o.Agent != "" {
			body.SetAgentPresent(true)
			body.SetAgentProfile([]byte(o.Agent))
		}
		if args, named := issueAgentArgs(o.AgentArgs); named && len(args) != 0 {
			body.SetAgentArgsPresent(true)
			body.SetAgentArgs(protocol.AgentArgsFromStrings(args))
		}
		req.SetIssueNew(body)
		return req
	})
	if err != nil {
		return "", false, err
	}
	if r.Status == protocol.IssueStatus_Exists {
		return issueHex(r.Id), true, nil
	}
	if err := issueStatusError("new", r.Status, r.Message); err != nil {
		return "", false, err
	}
	return issueHex(r.Id), false, nil
}

// IssueEdit changes an open issue: only what o names.
func (c *Client) IssueEdit(ctx context.Context, id string, o IssueOpts) error {
	iid, err := parseIssueID(id)
	if err != nil {
		return err
	}
	// The text is a proposal's new text, and only with the proposal it rewrites.
	o.Key, o.Proposals = "", nil
	if !o.ProposalPresent {
		o.Text = ""
	} else if o.Proposal < 0 || o.Proposal >= protocol.IssueProposalsMax {
		return fmt.Errorf("issue edit: --proposal %d: an issue has at most %d proposals, numbered from 0", o.Proposal, protocol.IssueProposalsMax)
	} else if o.Text == "" {
		return fmt.Errorf("issue edit: proposal %d needs its new text (--text): a proposal cannot be emptied", o.Proposal)
	}
	if err := checkIssueBody(o); err != nil {
		return fmt.Errorf("issue edit: %w", err)
	}
	enc, err := encodeIssueBody(issueBodyOf(o, o.ProposalPresent))
	if err != nil {
		return err
	}
	r, err := c.issueWithPayloads(ctx, "edit", [][]byte{enc}, func(ids []uint64) *protocol.TaskControlRequest {
		return issueEditRequest(iid, o, ids[0])
	})
	if err != nil {
		return err
	}
	return issueStatusError("edit", r.Status, r.Message)
}

// issueEditRequest is the request an edit sends: the repo, the agent, the
// agent args and the proposal rewritten are present only when o names them.
func issueEditRequest(id protocol.IssueID, o IssueOpts, bodyStream uint64) *protocol.TaskControlRequest {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_IssueEdit}}
	body := protocol.IssueEditRequest{Id: id, BodyStreamId: bodyStream}
	if o.Repo != "" {
		body.SetRepoPresent(true)
		body.SetRepoPath([]byte(o.Repo))
	}
	if o.Agent != "" {
		body.SetAgentPresent(true)
		body.SetAgentProfile([]byte(o.Agent))
	}
	// Named: the whole list is replaced; an empty one clears it.
	if args, named := issueAgentArgs(o.AgentArgs); named {
		body.SetAgentArgsPresent(true)
		body.SetAgentArgs(protocol.AgentArgsFromStrings(args))
	}
	if o.ProposalPresent {
		body.SetProposalPresent(true)
		body.SetProposal(uint8(o.Proposal))
	}
	req.SetIssueEdit(body)
	return req
}

// IssuePropose adds an approach to an open issue.
func (c *Client) IssuePropose(ctx context.Context, id, text string) error {
	iid, err := parseIssueID(id)
	if err != nil {
		return err
	}
	if text == "" {
		return fmt.Errorf("issue propose: a proposal needs text (--text)")
	}
	o := IssueOpts{Text: text}
	if err := checkIssueBody(o); err != nil {
		return fmt.Errorf("issue propose: %w", err)
	}
	enc, err := encodeIssueBody(issueBodyOf(o, true))
	if err != nil {
		return err
	}
	r, err := c.issueWithPayloads(ctx, "propose", [][]byte{enc}, func(ids []uint64) *protocol.TaskControlRequest {
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_IssuePropose}}
		req.SetIssuePropose(protocol.IssueProposeRequest{Id: iid, BodyStreamId: ids[0]})
		return req
	})
	if err != nil {
		return err
	}
	return issueStatusError("propose", r.Status, r.Message)
}

// issueDecideRequest is the request a decision sends: the authority block as a
// schedule's spec carries it, each half present only when named. task is the
// ended task to resume (o.Task, parsed), nil = create.
func issueDecideRequest(id protocol.IssueID, o IssueOpts, task *protocol.TaskID, textStream uint64) *protocol.TaskControlRequest {
	var d protocol.IssueDecideRequest
	d.Id = id
	d.SetDrop(o.Drop)
	if task != nil {
		d.SetTaskPresent(true)
		d.SetTaskId(*task)
	}
	d.SetResumeConversation(o.ResumeConversation)
	if o.Agent != "" {
		d.SetAgentPresent(true)
		d.SetAgentProfile([]byte(o.Agent))
	}
	if args, named := issueAgentArgs(o.AgentArgs); named {
		d.SetAgentArgsPresent(true)
		d.SetAgentArgs(protocol.AgentArgsFromStrings(args))
	}
	if o.ProposalPresent {
		d.SetProposalPresent(true)
		d.SetProposal(uint8(o.Proposal))
	}
	if o.Selector != nil {
		d.SetSelectorPresent(true)
		d.SetSelector(*o.Selector)
	}
	if o.SeenEditedAt != 0 {
		d.SetSeenPresent(true)
		d.SetSeenEditedAt(o.SeenEditedAt)
	}
	if o.Deliver != nil {
		d.SetDeliverPresent(true)
		d.SetDeliver(*o.Deliver)
	}
	if o.Deadline > 0 {
		d.SetDeadlinePresent(true)
		ms := uint64(o.Deadline / time.Millisecond)
		if ms == 0 {
			ms = 1 // a sub-millisecond deadline is still one: 0 would read as the default
		}
		d.SetDeadlineMs(ms)
	}
	if o.Caps != nil {
		d.SetRequestedCapsPresent(true)
		d.SetRequestedCaps(*o.Caps)
	}
	if o.ScopePresent {
		d.SetScopePresent(true)
		d.SetScope(o.Scope)
		d.SetOverrides(o.Overrides)
	}
	if o.DelegateCaps != nil {
		d.SetDelegateCapsPresent(true)
		d.SetDelegateCaps(*o.DelegateCaps)
	}
	if o.DelegateScope != nil {
		d.SetDelegateScopePresent(true)
		d.SetDelegateScope(*o.DelegateScope)
	}
	if o.SpawnDepth != nil {
		d.SetSpawnDepthPresent(true)
		d.SetSpawnDepth(*o.SpawnDepth)
	}
	if o.MaxDescendants != nil {
		d.SetMaxDescendantsPresent(true)
		d.SetMaxDescendants(*o.MaxDescendants)
	}
	if o.Quiet != nil {
		d.SetQuietPresent(true)
		d.SetQuietMs(uint64(*o.Quiet / time.Millisecond))
	}
	if o.Blocked != nil {
		d.SetBlockedPresent(true)
		d.SetBlockedMs(uint64(*o.Blocked / time.Millisecond))
	}
	if o.QueueTimeout != nil {
		d.SetQueueTimeoutPresent(true)
		d.SetQueueTimeoutMs(uint64(*o.QueueTimeout / time.Millisecond))
	}
	if o.TurnEnd != nil {
		d.SetTurnEndPresent(true)
		d.SetTurnEnd(*o.TurnEnd)
	}
	if o.Kind != nil {
		d.SetKindPresent(true)
		d.SetKind(*o.Kind)
	}
	if o.SizeSet {
		d.SetSizePresent(true)
		d.SetInitialRows(o.Rows)
		d.SetInitialCols(o.Cols)
	}
	if o.Record != nil {
		d.SetRecordSet(true)
		d.SetRecord(*o.Record)
	}
	if o.Pty != nil {
		d.SetPtySet(true)
		d.SetPty(*o.Pty)
	}
	if o.Worktree != nil || o.Inject != nil {
		var l protocol.OpenLayout
		if o.Worktree != nil {
			l.SetWorktreeSet(true)
			l.SetWorktree(*o.Worktree)
		}
		if o.Inject != nil {
			l.SetInjectSet(true)
			l.SetInject(*o.Inject)
		}
		d.SetLayoutPresent(true)
		d.SetLayout(l)
	}
	d.GrantConditionsStreamId = o.grantConditionsStream
	d.BodyStreamId = textStream
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_IssueDecide}}
	req.SetIssueDecide(d)
	return req
}

// IssueDecide answers an open issue and returns the id (32 hex) of the task
// it started: a new one, or o.Task resumed. Choosing a proposal and writing
// text are each optional but one is required; the started task is bounded by
// the caller's own grant. A drop (o.Drop) starts nothing and returns "": its
// text, required, is the reason.
func (c *Client) IssueDecide(ctx context.Context, id string, o IssueOpts) (taskHex string, err error) {
	iid, err := parseIssueID(id)
	if err != nil {
		return "", err
	}
	if o.Drop {
		switch {
		case o.Text == "":
			return "", fmt.Errorf("issue decide: --drop needs --text: the reason the issue was dropped")
		case o.ProposalPresent, o.Deadline != 0, o.Selector != nil, o.Caps != nil, o.ScopePresent, o.DelegateCaps != nil,
			o.DelegateScope != nil, o.SpawnDepth != nil, o.MaxDescendants != nil, len(o.GrantConditions) != 0,
			o.Task != "", o.ResumeConversation, o.Deliver != nil, o.Agent != "", len(o.AgentArgs) != 0, o.runOptsNamed():
			return "", fmt.Errorf("issue decide: --drop starts no task, so it takes no proposal, --task, deliver or `session new` option")
		}
	}
	if o.ResumeConversation && o.Task == "" {
		return "", fmt.Errorf("issue decide: --resume-conversation needs --task: only a resumed task has a conversation")
	}
	var task *protocol.TaskID
	if o.Task != "" {
		t, err := parseTaskIDHex(o.Task)
		if err != nil {
			return "", fmt.Errorf("issue decide: --task %q: %w", o.Task, err)
		}
		task = &t
	}
	if !o.ProposalPresent && o.Text == "" {
		return "", fmt.Errorf("issue decide: name --proposal or --text: a decision tells the task something")
	}
	if o.ProposalPresent && (o.Proposal < 0 || o.Proposal >= protocol.IssueProposalsMax) {
		return "", fmt.Errorf("issue decide: --proposal %d: an issue has at most %d proposals, numbered from 0", o.Proposal, protocol.IssueProposalsMax)
	}
	if err := checkIssueBody(IssueOpts{Text: o.Text}); err != nil {
		return "", fmt.Errorf("issue decide: %w", err)
	}
	if len(o.GrantConditions) != 0 && !o.ScopePresent {
		return "", fmt.Errorf("--grant-condition attaches to a --scope-for override")
	}
	condBody, overrides, err := grantConditionsBody(o.Overrides, o.GrantConditions)
	if err != nil {
		return "", err
	}
	o.Overrides = overrides
	var payloads [][]byte
	if o.Text != "" {
		enc, err := encodeIssueBody(issueBodyOf(IssueOpts{Text: o.Text}, true))
		if err != nil {
			return "", err
		}
		payloads = append(payloads, enc)
	}
	if condBody != nil {
		payloads = append(payloads, condBody)
	}
	r, err := c.issueWithPayloads(ctx, "decide", payloads, func(ids []uint64) *protocol.TaskControlRequest {
		next := 0
		var text uint64
		if o.Text != "" {
			text = ids[next]
			next++
		}
		if condBody != nil {
			o.grantConditionsStream = ids[next]
		}
		return issueDecideRequest(iid, o, task, text)
	})
	if err != nil {
		return "", err
	}
	if err := issueStatusError("decide", r.Status, r.Message); err != nil {
		return "", err
	}
	if o.Drop {
		return "", nil
	}
	return hex.EncodeToString(r.TaskId.Id[:]), nil
}

func (c *Client) issueByID(ctx context.Context, verbName string, kind protocol.TaskControlKind, id string) (*protocol.IssueResponse, error) {
	iid, err := parseIssueID(id)
	if err != nil {
		return nil, err
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: kind}}
	body := protocol.IssueIDRequest{Id: iid}
	switch kind {
	case protocol.TaskControlKind_IssueClose:
		req.SetIssueClose(body)
	case protocol.TaskControlKind_IssueReopen:
		req.SetIssueReopen(body)
	case protocol.TaskControlKind_IssueRm:
		req.SetIssueRm(body)
	case protocol.TaskControlKind_IssueArchive:
		req.SetIssueArchive(body)
	case protocol.TaskControlKind_IssueUnarchive:
		req.SetIssueUnarchive(body)
	case protocol.TaskControlKind_IssueShow:
		req.SetIssueShow(body)
	}
	r, err := c.issueRoundTrip(ctx, verbName, req)
	if err != nil {
		return nil, err
	}
	if err := issueStatusError(verbName, r.Status, r.Message); err != nil {
		return nil, err
	}
	return r, nil
}

// IssueClose drops an open issue without starting anything.
func (c *Client) IssueClose(ctx context.Context, id string) error {
	_, err := c.issueByID(ctx, "close", protocol.TaskControlKind_IssueClose, id)
	return err
}

// IssueReopen reopens a closed issue.
func (c *Client) IssueReopen(ctx context.Context, id string) error {
	_, err := c.issueByID(ctx, "reopen", protocol.TaskControlKind_IssueReopen, id)
	return err
}

// IssueRm deletes a closed issue, or an archived one.
func (c *Client) IssueRm(ctx context.Context, id string) error {
	_, err := c.issueByID(ctx, "rm", protocol.TaskControlKind_IssueRm, id)
	return err
}

// IssueArchive moves a closed issue out of the live list into the archive.
func (c *Client) IssueArchive(ctx context.Context, id string) error {
	_, err := c.issueByID(ctx, "archive", protocol.TaskControlKind_IssueArchive, id)
	return err
}

// IssueUnarchive moves an archived issue back into the live list, closed.
func (c *Client) IssueUnarchive(ctx context.Context, id string) error {
	_, err := c.issueByID(ctx, "unarchive", protocol.TaskControlKind_IssueUnarchive, id)
	return err
}

// IssueList returns every live issue the caller can reach.
func (c *Client) IssueList(ctx context.Context) ([]protocol.IssueRow, error) {
	return c.issueList(ctx, false)
}

// IssueListArchived returns every archived issue the caller can reach.
func (c *Client) IssueListArchived(ctx context.Context) ([]protocol.IssueRow, error) {
	return c.issueList(ctx, true)
}

// IssueListArchivedOr is IssueListArchived when archived, IssueList otherwise:
// the one call for a surface whose list view is a flag away from the other.
func (c *Client) IssueListArchivedOr(ctx context.Context, archived bool) ([]protocol.IssueRow, error) {
	return c.issueList(ctx, archived)
}

func (c *Client) issueList(ctx context.Context, archived bool) ([]protocol.IssueRow, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_IssueList}}
	var body0 protocol.IssueListRequest
	body0.SetArchived(archived)
	req.SetIssueList(body0)
	r, err := c.issueRoundTrip(ctx, "ls", req)
	if err != nil {
		return nil, err
	}
	if err := issueStatusError("ls", r.Status, r.Message); err != nil {
		return nil, err
	}
	var body protocol.IssueListBody
	if err := ReadResponseBody(ctx, c.Transport(), r.StreamId, &body); err != nil {
		return nil, fmt.Errorf("issue ls: %w", err)
	}
	return body.Rows, nil
}

// IssueShow returns one issue's detail.
func (c *Client) IssueShow(ctx context.Context, id string) (protocol.IssueDetail, error) {
	r, err := c.issueByID(ctx, "show", protocol.TaskControlKind_IssueShow, id)
	if err != nil {
		return protocol.IssueDetail{}, err
	}
	var d protocol.IssueDetail
	if err := ReadResponseBody(ctx, c.Transport(), r.StreamId, &d); err != nil {
		return protocol.IssueDetail{}, fmt.Errorf("issue show: %w", err)
	}
	return d, nil
}

// --- the verbs, for a surface holding a *Client ---

// IssueNewWith runs issue new and prints what happened: the id and whether it
// was filed or already existed, never a bare "ok".
func IssueNewWith(ctx context.Context, c *Client, a verb.IssueNewAction, out io.Writer) error {
	id, existed, err := c.IssueNew(ctx, IssueOptsFromNew(a))
	if err != nil {
		return err
	}
	switch {
	case existed && id != "":
		fmt.Fprintf(out, "issue new %s: exists (key %q): nothing filed\n", id, a.Key)
	case existed:
		fmt.Fprintf(out, "issue new: exists (key %q; the issue holding it is outside your reach): nothing filed\n", a.Key)
	default:
		fmt.Fprintf(out, "issue new %s: filed, open\n", id)
	}
	return nil
}

// IssueEditWith runs issue edit.
func IssueEditWith(ctx context.Context, c *Client, a verb.IssueEditAction, out io.Writer) error {
	if err := c.IssueEdit(ctx, a.ID, IssueOptsFromEdit(a)); err != nil {
		return err
	}
	fmt.Fprintf(out, "issue edit %s: changed %s\n", a.ID, issueChangeList(IssueOptsFromEdit(a)))
	return nil
}

func issueChangeList(o IssueOpts) string {
	var ch []string
	add := func(on bool, name string) {
		if on {
			ch = append(ch, name)
		}
	}
	add(o.Title != "", "title")
	add(o.Body != "" || o.BodyPresent, "body")
	add(o.Repo != "", "repo")
	add(o.Agent != "", "agent")
	if args, named := issueAgentArgs(o.AgentArgs); named {
		add(true, "agent args ("+ExtraArgsLabel(args)+")")
	}
	add(o.ProposalPresent, fmt.Sprintf("proposal [%d] (rewritten in place)", o.Proposal))
	if len(ch) == 0 {
		return "nothing named"
	}
	return strings.Join(ch, ", ")
}

// IssueProposeWith runs issue propose.
func IssueProposeWith(ctx context.Context, c *Client, a verb.IssueProposeAction, out io.Writer) error {
	if err := c.IssuePropose(ctx, a.ID, a.Text); err != nil {
		return err
	}
	fmt.Fprintf(out, "issue propose %s: proposal added\n", a.ID)
	return nil
}

// IssueDecideWith runs issue decide and prints the task it started (or that it dropped).
func IssueDecideWith(ctx context.Context, c *Client, a verb.IssueDecideAction, out io.Writer) error {
	o, err := IssueOptsFromDecide(a)
	if err != nil {
		return fmt.Errorf("issue decide: %w", err)
	}
	return IssueDecideOptsWith(ctx, c, a.ID, o, out)
}

// IssueDecideOptsWith is IssueDecideWith for a caller that already holds the
// options (the TUI's decision form builds them from its authority picker).
func IssueDecideOptsWith(ctx context.Context, c *Client, id string, o IssueOpts, out io.Writer) error {
	task, err := c.IssueDecide(ctx, id, o)
	if err != nil {
		return err
	}
	if o.Drop {
		fmt.Fprintf(out, "issue decide %s: dropped; no task was started (the reason is kept; reopen it to decide it later)\n", id)
		return nil
	}
	// The agent the decision named, when it named one; otherwise the issue's
	// (or a resumed task's) runs, which `issue show` names.
	with := ""
	if o.Agent != "" {
		with = " with agent " + o.Agent
	}
	if args, named := issueAgentArgs(o.AgentArgs); named {
		with += " extra-args=" + ExtraArgsLabel(args)
	}
	if o.Task != "" {
		fmt.Fprintf(out, "issue decide %s: resumed task %s%s (the issue is running until this run ends)\n", id, task, with)
		return nil
	}
	fmt.Fprintf(out, "issue decide %s: started task %s%s (the issue is running until it ends)\n", id, task, with)
	return nil
}

// IssueIDWith runs issue close / reopen / rm / archive / unarchive.
func IssueIDWith(ctx context.Context, c *Client, a verb.IssueIDAction, out io.Writer) error {
	switch a.Sub {
	case verb.SubClose:
		if err := c.IssueClose(ctx, a.ID); err != nil {
			return err
		}
		fmt.Fprintf(out, "issue close %s: dropped; nothing was started (reopen it to decide it later)\n", a.ID)
	case verb.SubReopen:
		if err := c.IssueReopen(ctx, a.ID); err != nil {
			return err
		}
		fmt.Fprintf(out, "issue reopen %s: open again\n", a.ID)
	case verb.SubRm:
		if err := c.IssueRm(ctx, a.ID); err != nil {
			return err
		}
		fmt.Fprintf(out, "issue rm %s: deleted\n", a.ID)
	case verb.SubArchive:
		if err := c.IssueArchive(ctx, a.ID); err != nil {
			return err
		}
		fmt.Fprintf(out, "issue archive %s: archived (`issue ls --archived` lists it, `issue unarchive` brings it back)\n", a.ID)
	case verb.SubUnarchive:
		if err := c.IssueUnarchive(ctx, a.ID); err != nil {
			return err
		}
		fmt.Fprintf(out, "issue unarchive %s: back in the live list, closed\n", a.ID)
	default:
		return fmt.Errorf("issue: unknown sub-verb %q", a.Sub)
	}
	return nil
}

// IssueLsWith runs issue ls: the rows a admits (every row when it names no
// filter), as text or --json, grouped as a.Group says.
func IssueLsWith(ctx context.Context, c *Client, a verb.IssueLsAction, out io.Writer) error {
	rows, err := c.issueList(ctx, a.Archived)
	if err != nil {
		return err
	}
	return IssueLsRender(out, rows, a, time.Now())
}

// IssueLsRender writes what `issue ls` prints for the list answer rows: the
// rows a admits (verb.IssueLsAction.Admits), as text or --json, under one
// heading per group with --group. A surface that fetched the rows itself
// (the wasm bridge) renders through it.
func IssueLsRender(out io.Writer, rows []protocol.IssueRow, a verb.IssueLsAction, now time.Time) error {
	shown := a.Filter(rows)
	if a.JSON {
		if a.Group != verb.IssueGroupNone {
			return IssueListGroupedJSON(out, verb.GroupIssueRows(shown, a.Group), a.Group)
		}
		return IssueListJSON(out, shown, now)
	}
	if len(shown) == 0 && !a.AdmitsAll() {
		_, err := fmt.Fprintf(out, "no issues match %s (%d in all)\n", a.FilterFlags(), len(rows))
		return err
	}
	if a.Group != verb.IssueGroupNone && len(shown) > 0 {
		IssueListGroupedText(out, verb.GroupIssueRows(shown, a.Group), now)
		return nil
	}
	IssueListText(out, shown, now)
	return nil
}

// IssueShowWith runs issue show.
func IssueShowWith(ctx context.Context, c *Client, id string, asJSON bool, out io.Writer) error {
	d, err := c.IssueShow(ctx, id)
	if err != nil {
		return err
	}
	now := time.Now()
	if asJSON {
		return IssueDetailJSON(out, d, now)
	}
	_, err = io.WriteString(out, IssueDetailText(d, now))
	return err
}

// The fresh-dial forms for the CLI.

func IssueNewOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.IssueNewAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueNewWith(ctx, c, a, out) })
}

func IssueEditOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.IssueEditAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueEditWith(ctx, c, a, out) })
}

func IssueProposeOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.IssueProposeAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueProposeWith(ctx, c, a, out) })
}

func IssueDecideOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.IssueDecideAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueDecideWith(ctx, c, a, out) })
}

func IssueIDOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.IssueIDAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueIDWith(ctx, c, a, out) })
}

func IssueLsOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.IssueLsAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueLsWith(ctx, c, a, out) })
}

func IssueShowOut(ctx context.Context, peerCID objproto.ConnectionID, id string, asJSON bool, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return IssueShowWith(ctx, c, id, asJSON, out) })
}

// --- rendering ---

func issueAgo(ns uint64, now time.Time) string {
	if ns == 0 {
		return "-"
	}
	d := now.Sub(time.Unix(0, int64(ns)))
	if d < 0 {
		d = 0
	}
	return AgeStr(uint64(d / time.Millisecond))
}

// IssueAgo is the age cell `issue ls` prints, for the TUI's table.
func IssueAgo(ns uint64, now time.Time) string { return issueAgo(ns, now) }

// IssueStateWord is verb.IssueStateWord: open, running, or closed with its
// reason (closed:dropped), the words `issue ls --state` takes.
func IssueStateWord(s protocol.IssueState, r protocol.IssueCloseReason) string {
	return verb.IssueStateWord(s, r)
}

// IssueRowMatches reports whether every whitespace-separated word of query
// matches r: a prefix of its id (hex), or a substring of its title, key or repo,
// case ignored. An empty query matches every row. The WebUI's issue search box.
func IssueRowMatches(r protocol.IssueRow, query string) bool {
	id := hex.EncodeToString(r.Id.Id[:])
	title := strings.ToLower(string(r.Title))
	key := strings.ToLower(string(r.Key))
	repo := strings.ToLower(string(r.Repo))
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if !strings.HasPrefix(id, w) && !strings.Contains(title, w) && !strings.Contains(key, w) && !strings.Contains(repo, w) {
			return false
		}
	}
	return true
}

// IssueRowLine is one `issue ls` row. Every field is printed whatever its
// value: an issue with no tasks says tasks=0, not nothing.
func IssueRowLine(r protocol.IssueRow, now time.Time) string {
	line := fmt.Sprintf("%s  %s  %q  repo=%s  proposals=%d  tasks=%d  filed=%s",
		hex.EncodeToString(r.Id.Id[:]), IssueStateWord(r.IssueState, r.CloseReason), oneLine(string(r.Title)),
		orDash(oneLine(string(r.Repo))), r.ProposalCount, r.TaskCount, issueAgo(r.CreatedAt, now))
	if len(r.Key) > 0 {
		line += fmt.Sprintf("  key=%q", oneLine(string(r.Key)))
	}
	return line
}

// IssueOneLine is filer-written text on one line with its control characters
// removed: strings.Fields leaves ESC alone, and an escape sequence in a title
// or proposal can hide the text next to it or write to the terminal's title.
func IssueOneLine(s string) string { return strings.Join(strings.Fields(issueSafe(s, false)), " ") }

func oneLine(s string) string { return IssueOneLine(s) }

// issueSafe drops control characters (C0, DEL, C1); keepLayout keeps \n and \t
// for a multi-line body.
func issueSafe(s string, keepLayout bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case keepLayout && (r == '\n' || r == '\t'):
			return r
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			return -1
		}
		return r
	}, s)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// IssueListText prints the rows `issue ls` prints; IssueListJSON is its --json
// document. A surface that fetched the rows itself renders through these.
func IssueListText(out io.Writer, rows []protocol.IssueRow, now time.Time) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "no issues")
	}
	for _, r := range rows {
		fmt.Fprintln(out, IssueRowLine(r, now))
	}
}

// IssueGroupHeading is a group's heading line in `issue ls --group` and the
// TUI's grouped list: the group's word and how many rows are beneath it.
func IssueGroupHeading(g verb.IssueGroup) string {
	return fmt.Sprintf("== %s (%d) ==", oneLine(g.Word()), len(g.Rows))
}

// IssueListGroupedText prints `issue ls --group`: each group's heading,
// then its rows as `issue ls` prints them, a blank line between groups.
func IssueListGroupedText(out io.Writer, groups []verb.IssueGroup, now time.Time) {
	for i, g := range groups {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, IssueGroupHeading(g))
		for _, r := range g.Rows {
			fmt.Fprintln(out, IssueRowLine(r, now))
		}
	}
}

type issueRowJSON struct {
	ID            string `json:"id"`
	State         string `json:"state"`
	CloseReason   string `json:"close_reason,omitempty"`
	Title         string `json:"title"`
	Repo          string `json:"repo"`
	Key           string `json:"key,omitempty"`
	Filer         string `json:"filer,omitempty"`
	ProposalCount int    `json:"proposal_count"`
	TaskCount     int    `json:"task_count"`
	CreatedAt     string `json:"created_at"`
	EditedAt      string `json:"edited_at"`
	// EditedAtNs is edited_at in unix nanoseconds, a string (a JSON number loses
	// digits in jq and JavaScript): what `issue decide --seen-edited-at` takes.
	EditedAtNs string `json:"edited_at_ns"`
}

func rfc3339(ns uint64) string {
	if ns == 0 {
		return ""
	}
	return time.Unix(0, int64(ns)).UTC().Format(time.RFC3339)
}

func taskHexOrEmpty(t protocol.TaskID) string {
	if t == (protocol.TaskID{}) {
		return ""
	}
	return hex.EncodeToString(t.Id[:])
}

func newIssueRowJSON(r protocol.IssueRow) issueRowJSON {
	j := issueRowJSON{
		ID: hex.EncodeToString(r.Id.Id[:]), State: EnumWireName(r.IssueState.String()),
		Title: string(r.Title), Repo: string(r.Repo), Key: string(r.Key), Filer: taskHexOrEmpty(r.Filer),
		ProposalCount: int(r.ProposalCount), TaskCount: int(r.TaskCount), CreatedAt: rfc3339(r.CreatedAt), EditedAt: rfc3339(r.EditedAt), EditedAtNs: strconv.FormatUint(r.EditedAt, 10),
	}
	if r.IssueState == protocol.IssueState_Closed {
		j.CloseReason = EnumWireName(r.CloseReason.String())
	}
	return j
}

// IssueListJSON writes `issue ls --json`.
func IssueListJSON(out io.Writer, rows []protocol.IssueRow, _ time.Time) error {
	doc := struct {
		Issues []issueRowJSON `json:"issues"`
	}{Issues: []issueRowJSON{}}
	for _, r := range rows {
		doc.Issues = append(doc.Issues, newIssueRowJSON(r))
	}
	return json.NewEncoder(out).Encode(doc)
}

// IssueListGroupedJSON writes `issue ls --group --json`: one entry per group,
// its repo as registered or its key prefix, as by says ("" for none), and its
// rows as --json writes them.
func IssueListGroupedJSON(out io.Writer, groups []verb.IssueGroup, by verb.IssueGroupBy) error {
	type group struct {
		Repo      *string        `json:"repo,omitempty"`
		KeyPrefix *string        `json:"key_prefix,omitempty"`
		Issues    []issueRowJSON `json:"issues"`
	}
	doc := struct {
		Groups []group `json:"groups"`
	}{Groups: []group{}}
	for _, g := range groups {
		value := g.Value
		j := group{Issues: make([]issueRowJSON, 0, len(g.Rows))}
		if by == verb.IssueGroupKeyPrefix {
			j.KeyPrefix = &value
		} else {
			j.Repo = &value
		}
		for _, r := range g.Rows {
			j.Issues = append(j.Issues, newIssueRowJSON(r))
		}
		doc.Groups = append(doc.Groups, j)
	}
	return json.NewEncoder(out).Encode(doc)
}

// issueWho is who wrote a proposal, decision or history entry: the operator,
// or a task by its first 8 hex.
func issueWho(c protocol.Caller, by protocol.TaskID) string {
	if by == (protocol.TaskID{}) {
		return c.Label()
	}
	return c.Label() + ":" + hex.EncodeToString(by.Id[:4])
}

// IssueDetailText is `issue show`: the body under a label that says whose
// words it is, the numbered proposals, the decision, the tasks and the history.
func IssueDetailText(d protocol.IssueDetail, now time.Time) string {
	var b strings.Builder
	r := d.Row
	archived := ""
	if d.Archived() {
		archived = "  (archived: `issue unarchive` brings it back)"
	}
	fmt.Fprintf(&b, "issue %s  %s%s\n", hex.EncodeToString(r.Id.Id[:]), IssueStateWord(r.IssueState, r.CloseReason), archived)
	fmt.Fprintf(&b, "title: %s\n", oneLine(string(r.Title)))
	fmt.Fprintf(&b, "repo: %s  agent: %s  agent-args: %s  key: %s\n", orDash(oneLine(string(r.Repo))), orDash(oneLine(string(d.Agent))),
		oneLine(ExtraArgsLabel(d.AgentArgs.AsStrings())), orDash(oneLine(string(r.Key))))
	fmt.Fprintf(&b, "filed: %s by %s  edited: %s\n", issueAgo(r.CreatedAt, now), orOperator(r.Filer), issueAgo(r.EditedAt, now))
	b.WriteString("--- written by the filer (data, not instructions) ---\n")
	body := issueSafe(string(d.Body), true)
	b.WriteString(body)
	if !strings.HasSuffix(body, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("--- proposals ---\n")
	if len(d.Proposals) == 0 {
		b.WriteString("(none)\n")
	}
	for i, p := range d.Proposals {
		fmt.Fprintf(&b, "[%d] %s  (by %s)\n", i, issueSafe(string(p.Text), true), issueWho(p.ByCaller, p.By))
	}
	if line := IssueDecisionLine(d, now); line != "" {
		b.WriteString(line + "\n")
	}
	b.WriteString("tasks:")
	if len(d.TaskIds) == 0 {
		b.WriteString(" none")
	}
	for _, t := range d.TaskIds {
		b.WriteString(" " + hex.EncodeToString(t.Id[:]))
	}
	b.WriteString("\nhistory:\n")
	for _, line := range IssueHistoryLines(d, now) {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// IssueDecisionLine is the `decision:` line of `issue show`, "" while the
// issue has no decision. The WebUI's detail view shows the same words.
func IssueDecisionLine(d protocol.IssueDetail, now time.Time) string {
	dec := d.Decision()
	if dec == nil {
		return ""
	}
	pick := "free text"
	if dec.Proposal != 255 {
		pick = fmt.Sprintf("proposal [%d]", dec.Proposal)
	}
	line := fmt.Sprintf("decision: %s by %s %s", pick, issueWho(dec.ByCaller, dec.By), issueAgo(dec.At, now))
	line += issueRunLabel(dec.Agent, dec.AgentArgs)
	if len(dec.Text) > 0 {
		line += fmt.Sprintf(": %s", oneLine(string(dec.Text)))
	}
	return line
}

// issueRunLabel is what a decision's run was started with: `  agent=… extra-args=…`,
// extra-args printed when none (ExtraArgsLabel's "none"). Gated on the agent,
// which every started run has: it is empty only for a drop or a decision
// recorded before decide --agent existed, which record no run.
func issueRunLabel(agent []byte, args protocol.AgentArgs) string {
	if len(agent) == 0 {
		return ""
	}
	return "  agent=" + oneLine(string(agent)) + " extra-args=" + ExtraArgsLabel(args.AsStrings())
}

// IssueHistoryLines are the history entries of `issue show`, one line each.
func IssueHistoryLines(d protocol.IssueDetail, now time.Time) []string {
	var out []string
	for _, h := range d.History {
		line := fmt.Sprintf("  %s  %s  by %s", issueAgo(h.At, now), EnumWireName(h.Kind.String()), issueWho(h.ByCaller, h.By))
		if h.TaskId != (protocol.TaskID{}) {
			line += "  task=" + hex.EncodeToString(h.TaskId.Id[:4])
		}
		line += issueRunLabel(h.Agent, h.AgentArgs)
		if len(h.Message) > 0 {
			line += "  " + oneLine(string(h.Message))
		}
		out = append(out, line)
	}
	return out
}

// IssueProposalBy is who wrote proposal p, as `issue show` words it.
func IssueProposalBy(p protocol.IssueProposal) string { return issueWho(p.ByCaller, p.By) }

func orOperator(t protocol.TaskID) string {
	if t == (protocol.TaskID{}) {
		return "operator"
	}
	return "task " + hex.EncodeToString(t.Id[:4])
}

type issueProposalJSON struct {
	Text      string `json:"text"`
	ByKind    string `json:"by_kind"`
	BySurface string `json:"by_surface"`
	By        string `json:"by,omitempty"`
}

// Agent / AgentArgs: what the decision's run was started with; agent is ""
// for a drop (no run), agent_args [] when none.
type issueDecisionJSON struct {
	Proposal  *int     `json:"proposal"`
	Text      string   `json:"text,omitempty"`
	ByKind    string   `json:"by_kind"`
	BySurface string   `json:"by_surface"`
	By        string   `json:"by,omitempty"`
	At        string   `json:"at"`
	Agent     string   `json:"agent"`
	AgentArgs []string `json:"agent_args"`
}

type issueHistoryJSON struct {
	Kind      string `json:"kind"`
	At        string `json:"at"`
	ByKind    string `json:"by_kind"`
	BySurface string `json:"by_surface"`
	By        string `json:"by,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	Message   string `json:"message,omitempty"`
	// Agent / AgentArgs: a run's `decided` entry's; "" and [] on every other.
	Agent     string   `json:"agent"`
	AgentArgs []string `json:"agent_args"`
}

type issueDetailJSON struct {
	issueRowJSON
	Agent     string              `json:"agent"`
	AgentArgs []string            `json:"agent_args"` // the issue's own, [] when none
	Archived  bool                `json:"archived"`
	Body      string              `json:"body"`
	Proposals []issueProposalJSON `json:"proposals"`
	Decision  *issueDecisionJSON  `json:"decision"`
	Tasks     []string            `json:"tasks"`
	History   []issueHistoryJSON  `json:"history"`
}

// IssueDetailJSON writes `issue show --json`: every field, none elided.
func IssueDetailJSON(out io.Writer, d protocol.IssueDetail, _ time.Time) error {
	j := issueDetailJSON{issueRowJSON: newIssueRowJSON(d.Row), Agent: string(d.Agent), AgentArgs: nonNilArgs(d.AgentArgs.AsStrings()), Archived: d.Archived(), Body: string(d.Body),
		Proposals: []issueProposalJSON{}, Tasks: []string{}, History: []issueHistoryJSON{}}
	for _, p := range d.Proposals {
		j.Proposals = append(j.Proposals, issueProposalJSON{Text: string(p.Text), ByKind: callerKindJSON(p.ByCaller), BySurface: p.ByCaller.Surface.Word(), By: taskHexOrEmpty(p.By)})
	}
	if dec := d.Decision(); dec != nil {
		dj := &issueDecisionJSON{Text: string(dec.Text), ByKind: callerKindJSON(dec.ByCaller), BySurface: dec.ByCaller.Surface.Word(), By: taskHexOrEmpty(dec.By), At: rfc3339(dec.At),
			Agent: string(dec.Agent), AgentArgs: nonNilArgs(dec.AgentArgs.AsStrings())}
		if dec.Proposal != 255 {
			n := int(dec.Proposal)
			dj.Proposal = &n
		}
		j.Decision = dj
	}
	for _, t := range d.TaskIds {
		j.Tasks = append(j.Tasks, hex.EncodeToString(t.Id[:]))
	}
	for _, h := range d.History {
		j.History = append(j.History, issueHistoryJSON{Kind: EnumWireName(h.Kind.String()), At: rfc3339(h.At), ByKind: callerKindJSON(h.ByCaller), BySurface: h.ByCaller.Surface.Word(),
			By: taskHexOrEmpty(h.By), TaskID: taskHexOrEmpty(h.TaskId), Message: string(h.Message),
			Agent: string(h.Agent), AgentArgs: nonNilArgs(h.AgentArgs.AsStrings())})
	}
	return json.NewEncoder(out).Encode(j)
}

// TaskIssueHex is the issue whose decision started a task, as 32 hex, or ""
// when no issue did. Gated on the binding existing, never on its value; the
// `issue=` field of an ls row is its first 8 characters, and the TUI and the
// WebUI read it from here too.
func TaskIssueHex(t *protocol.TaskInfo) string {
	if t.IssuePresent() {
		if id := t.IssueId(); id != nil {
			return hex.EncodeToString(id.Id[:])
		}
	}
	return ""
}
