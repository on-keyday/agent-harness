package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// Caps requests (docs/superpowers/specs/2026-12-10-caps-request-design.md):
// the client methods the CLI, the TUI and the wasm bridge share, and the text
// and JSON a list renders as. A task asks for bits for itself; every refusal
// it receives is on the same list; the operator, or a task that could caps-set
// the asker, approves or rejects.

// capsRequestStatusGloss is what a status means when the server sent no
// message of its own.
var capsRequestStatusGloss = map[protocol.CapsRequestStatus]string{
	protocol.CapsRequestStatus_Rejected:        "every bit named was rejected earlier; ask the operator directly if it is still needed",
	protocol.CapsRequestStatus_TooMany:         fmt.Sprintf("this task already has %d pending requests", protocol.CapsRequestPendingPerTask),
	protocol.CapsRequestStatus_Full:            fmt.Sprintf("the server's list holds %d entries, all pending", protocol.CapsRequestMaxEntries),
	protocol.CapsRequestStatus_BadReason:       fmt.Sprintf("the reason is not valid UTF-8 or over %d characters", protocol.CapsRequestReasonMax),
	protocol.CapsRequestStatus_Operator:        "only a task asks for a capability; the operator holds every bit",
	protocol.CapsRequestStatus_Held:            "this task already holds every bit named",
	protocol.CapsRequestStatus_NoBits:          "name at least one capability",
	protocol.CapsRequestStatus_NoSuchTask:      "no such task, or not one you could caps-set",
	protocol.CapsRequestStatus_NothingPending:  "the task has no matching request to decide",
	protocol.CapsRequestStatus_SetCapsRefused:  "the caps set the approval runs was refused",
	protocol.CapsRequestStatus_InternalError:   "the server failed; see its log",
	protocol.CapsRequestStatus_NothingToForget: "no matching entry (a task withdraws only its own pending request)",
}

// CapsRequestStatusError is the error for an answer: nil for ok, otherwise
// `caps <verb>: <status>: <the server's message, or the gloss>`.
func CapsRequestStatusError(verbName string, st protocol.CapsRequestStatus, msg []byte) error {
	if st == protocol.CapsRequestStatus_Ok {
		return nil
	}
	what := EnumWireName(st.String())
	switch {
	case len(msg) > 0:
		what += ": " + string(msg)
	case capsRequestStatusGloss[st] != "":
		what += ": " + capsRequestStatusGloss[st]
	}
	return fmt.Errorf("caps %s: %s", verbName, what)
}

func capsRequestResponseOf(resp *protocol.TaskControlResponse) *protocol.CapsRequestResponse {
	switch resp.Kind {
	case protocol.TaskControlKind_CapsRequest:
		return resp.CapsRequest()
	case protocol.TaskControlKind_CapsRequestList:
		return resp.CapsRequestList()
	case protocol.TaskControlKind_CapsRequestDecide:
		return resp.CapsRequestDecide()
	}
	return nil
}

func capsRequestAnswer(verbName string, req *protocol.TaskControlRequest, resp *protocol.TaskControlResponse) (*protocol.CapsRequestResponse, error) {
	if resp.Kind != req.Header.Kind {
		return nil, fmt.Errorf("caps %s: unexpected response kind %v", verbName, resp.Kind)
	}
	r := capsRequestResponseOf(resp)
	if r == nil {
		return nil, fmt.Errorf("caps %s: empty response", verbName)
	}
	return r, nil
}

// CheckCapsRequestReason refuses a reason the server would refuse, before
// anything is sent.
func CheckCapsRequestReason(reason string) error {
	if !utf8.ValidString(reason) {
		return fmt.Errorf("caps request: --reason is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(reason); n > protocol.CapsRequestReasonMax {
		return fmt.Errorf("caps request: --reason is %d characters (at most %d)", n, protocol.CapsRequestReasonMax)
	}
	return nil
}

// CapsRequestAnswer is what a caps request did: the bits now pending, and the
// server's note on the rest (rejected earlier, held, a bound reached).
type CapsRequestAnswer struct {
	Pending protocol.Capability
	Status  protocol.CapsRequestStatus
	Note    string
}

// CapsRequest asks for caps for the task this connection speaks for. A
// status other than ok with some bits pending is returned without an error,
// so the caller can say which bits were recorded; one with none pending is an
// error.
func (c *Client) CapsRequest(ctx context.Context, caps protocol.Capability, reason string) (CapsRequestAnswer, error) {
	if err := CheckCapsRequestReason(reason); err != nil {
		return CapsRequestAnswer{}, err
	}
	build := func(ids []uint64) *protocol.TaskControlRequest {
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CapsRequest}}
		body := protocol.CapsRequestRequest{Caps: caps}
		if len(ids) > 0 {
			body.ReasonStreamId = ids[0]
		}
		req.SetCapsRequest(body)
		return req
	}
	var r *protocol.CapsRequestResponse
	if reason == "" {
		req := build(nil)
		resp, err := c.RoundTripTaskControl(ctx, req)
		if err != nil {
			return CapsRequestAnswer{}, err
		}
		if r, err = capsRequestAnswer("request", req, resp); err != nil {
			return CapsRequestAnswer{}, err
		}
	} else {
		var body protocol.CapsRequestReason
		body.SetReason([]byte(reason))
		enc, err := body.EncodeCopy(nil)
		if err != nil {
			return CapsRequestAnswer{}, fmt.Errorf("caps request: encode reason: %w", err)
		}
		var sent *protocol.TaskControlRequest
		res, err := c.TaskControlWithPayloads(ctx, func(ids []uint64) (*protocol.TaskControlRequest, error) {
			sent = build(ids)
			return sent, nil
		}, [][]byte{enc})
		if err != nil {
			return CapsRequestAnswer{}, err
		}
		if res.Err != nil {
			return CapsRequestAnswer{}, res.Err
		}
		if r, err = capsRequestAnswer("request", sent, res.Resp); err != nil {
			return CapsRequestAnswer{}, err
		}
	}
	a := CapsRequestAnswer{Pending: r.Bits, Status: r.Status, Note: string(r.Message)}
	if r.Bits == 0 {
		return a, CapsRequestStatusError("request", r.Status, r.Message)
	}
	return a, nil
}

// CapsRequestList is every entry the caller may see, and the server-wide count
// of pairs the full list could not store.
func (c *Client) CapsRequestList(ctx context.Context) ([]protocol.CapsRequestRow, uint32, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CapsRequestList}}
	req.SetCapsRequestList(protocol.CapsRequestListRequest{})
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, 0, err
	}
	r, err := capsRequestAnswer("requests", req, resp)
	if err != nil {
		return nil, 0, err
	}
	if err := CapsRequestStatusError("requests", r.Status, r.Message); err != nil {
		return nil, 0, err
	}
	var body protocol.CapsRequestListBody
	if err := ReadResponseBody(ctx, c.Transport(), r.StreamId, &body); err != nil {
		return nil, 0, fmt.Errorf("caps requests: %w", err)
	}
	return body.Rows, body.Dropped, nil
}

// CapsApproveScope is what an approval writes besides the bits (caps approve
// --scope-for / --grant-condition): overrides narrowing bits it grants, added
// to the task's scope beside its own, and their condition bodies. The zero
// value is none: the approved bits take the task's scope.
type CapsApproveScope struct {
	Overrides       []protocol.ScopeOverride
	GrantConditions []protocol.GrantCondition
}

func (s CapsApproveScope) empty() bool { return len(s.Overrides) == 0 && len(s.GrantConditions) == 0 }

// capsApproveScopeBody encodes s as the approval's stream body, nil for none.
// It is refused before anything is sent when a condition names no override
// (verb.MarkGrantConditions) or the body is over CapsApproveScopeMax.
func capsApproveScopeBody(s CapsApproveScope) ([]byte, error) {
	if s.empty() {
		return nil, nil
	}
	if len(s.Overrides) == 0 {
		return nil, fmt.Errorf("--grant-condition attaches to a --scope-for override")
	}
	if len(s.Overrides) > 255 {
		return nil, fmt.Errorf("%d --scope-for overrides; at most 255", len(s.Overrides))
	}
	marked := s.Overrides
	if len(s.GrantConditions) > 0 {
		var err error
		if marked, err = verb.MarkGrantConditions(s.Overrides, s.GrantConditions); err != nil {
			return nil, err
		}
	}
	var body protocol.CapsApproveScope
	body.SetOverrides(marked)
	body.GrantConditions.SetConditions(s.GrantConditions)
	enc, err := body.EncodeCopy(nil)
	if err != nil {
		return nil, fmt.Errorf("encode the scope: %w", err)
	}
	if len(enc) > protocol.CapsApproveScopeMax {
		return nil, fmt.Errorf("the scope is %d bytes; at most %d (fewer --scope-for ids)", len(enc), protocol.CapsApproveScopeMax)
	}
	return enc, nil
}

// CapsRequestDecide approves (a caps set adding the bits) or rejects a task's
// entries; caps 0 = every pending one. scope is an approval's --scope-for /
// --grant-condition (refused on a rejection). It returns the bits decided
// and, for an approval, the task's caps after.
func (c *Client) CapsRequestDecide(ctx context.Context, taskHex string, caps protocol.Capability, approve bool, scope CapsApproveScope) (decided, after protocol.Capability, err error) {
	verbName := "reject"
	if approve {
		verbName = "approve"
	}
	tid, err := parseTaskIDHex(taskHex)
	if err != nil {
		return 0, 0, fmt.Errorf("caps %s: %w", verbName, err)
	}
	if !approve && !scope.empty() {
		return 0, 0, fmt.Errorf("caps reject: --scope-for / --grant-condition belong to an approval")
	}
	enc, err := capsApproveScopeBody(scope)
	if err != nil {
		return 0, 0, fmt.Errorf("caps %s: %w", verbName, err)
	}
	r, err := c.capsRequestAct(ctx, verbName, tid, caps, approve, protocol.CapsRequestAction_Decide, enc)
	if err != nil {
		return 0, 0, err
	}
	return r.Bits, r.CapsAfter, nil
}

// capsRequestAct sends one caps_request_decide, the approval's scope body
// on a stream when there is one, and returns its answer, an error for any
// status but ok.
func (c *Client) capsRequestAct(ctx context.Context, verbName string, task protocol.TaskID, caps protocol.Capability, approve bool, action protocol.CapsRequestAction, scopeBody []byte) (*protocol.CapsRequestResponse, error) {
	var req *protocol.TaskControlRequest
	resp, err := roundTripWithBody(ctx, c, scopeBody, func(streamID uint64) *protocol.TaskControlRequest {
		req = &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CapsRequestDecide}}
		body := protocol.CapsRequestDecideRequest{TaskId: task, Caps: caps, Action: action, ScopeStreamId: streamID}
		body.SetApprove(approve)
		req.SetCapsRequestDecide(body)
		return req
	})
	if err != nil {
		return nil, err
	}
	r, err := capsRequestAnswer(verbName, req, resp)
	if err != nil {
		return nil, err
	}
	if err := CapsRequestStatusError(verbName, r.Status, r.Message); err != nil {
		return nil, err
	}
	return r, nil
}

// CapsRequestWithdraw takes back the caller's own pending entries for caps
// (all pending ones for Capability_All) and returns the bits removed.
func (c *Client) CapsRequestWithdraw(ctx context.Context, caps protocol.Capability) (protocol.Capability, error) {
	r, err := c.capsRequestAct(ctx, "request --withdraw", protocol.TaskID{}, caps, false, protocol.CapsRequestAction_Withdraw, nil)
	if err != nil {
		return 0, err
	}
	return r.Bits, nil
}

// CapsRequestForget deletes a task's entries in any state (caps 0 = all of
// them) and returns the bits removed.
func (c *Client) CapsRequestForget(ctx context.Context, taskHex string, caps protocol.Capability) (protocol.Capability, error) {
	tid, err := parseTaskIDHex(taskHex)
	if err != nil {
		return 0, fmt.Errorf("caps requests --forget: %w", err)
	}
	r, err := c.capsRequestAct(ctx, "requests --forget", tid, caps, false, protocol.CapsRequestAction_Forget, nil)
	if err != nil {
		return 0, err
	}
	return r.Bits, nil
}

// --- the verbs, for a surface holding a *Client ---

// CapsRequestWith runs caps request and says which bits are now pending.
func CapsRequestWith(ctx context.Context, c *Client, a verb.CapsRequestAction, out io.Writer) error {
	if a.Caps == nil || *a.Caps == 0 {
		return fmt.Errorf("caps request: --caps names nothing")
	}
	if a.Withdraw {
		removed, err := c.CapsRequestWithdraw(ctx, *a.Caps)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "caps request --withdraw: took back %s; nothing is pending for it now\n", CapsLabel(removed))
		return nil
	}
	ans, err := c.CapsRequest(ctx, *a.Caps, a.Reason)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "caps request: pending %s; the operator approves or rejects it (nothing is granted until then)\n", CapsLabel(ans.Pending))
	if ans.Note != "" {
		fmt.Fprintf(out, "  %s\n", ans.Note)
	}
	if ans.Status != protocol.CapsRequestStatus_Ok {
		return CapsRequestStatusError("request", ans.Status, []byte(ans.Note))
	}
	return nil
}

// CapsRequestsWith runs caps requests: the list (pending only unless --all),
// or with --forget the deletion of a task's entries.
func CapsRequestsWith(ctx context.Context, c *Client, a verb.CapsRequestsAction, out io.Writer) error {
	if a.Forget != "" {
		var caps protocol.Capability
		if a.Need != nil {
			caps = *a.Need
		}
		removed, err := c.CapsRequestForget(ctx, a.Forget, caps)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "caps requests --forget %s: deleted %s; the next refusal of these bits asks again\n", a.Forget, CapsLabel(removed))
		return nil
	}
	rows, dropped, err := c.CapsRequestList(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	if a.JSON {
		return CapsRequestListJSON(out, rows, dropped, a.All, now)
	}
	_, err = io.WriteString(out, CapsRequestListText(rows, dropped, now, a.All))
	return err
}

// CapsDecideWith runs caps approve / caps reject.
func CapsDecideWith(ctx context.Context, c *Client, a verb.CapsDecideAction, out io.Writer) error {
	approve := a.Sub == verb.SubApprove
	var caps protocol.Capability
	if a.Caps != nil {
		caps = *a.Caps
	}
	scope := CapsApproveScope{Overrides: a.Overrides, GrantConditions: a.GrantConditions}
	decided, after, err := c.CapsRequestDecide(ctx, a.TaskID, caps, approve, scope)
	if err != nil {
		return err
	}
	if approve {
		fmt.Fprintf(out, "caps approve %s: granted %s%s; caps now %s\n", a.TaskID, CapsLabel(decided), capsApproveScopeLabel(scope), CapsLabel(after))
	} else {
		fmt.Fprintf(out, "caps reject %s: rejected %s; later refusals of these bits are counted, not asked again, for %s (or until forgotten)\n",
			a.TaskID, CapsLabel(decided), shortDays(protocol.CapsRequestRejectedKeep))
	}
	return nil
}

// capsApproveScopeLabel is the result line's account of an approval's scope:
// "(the task's own scope)" when it named none, else each override and
// condition as `ls` spells them (CAPS:SCOPE, which --scope-for also takes).
func capsApproveScopeLabel(s CapsApproveScope) string {
	if s.empty() {
		return " (the task's own scope)"
	}
	out := " with scope-for " + OverridesLabel(s.Overrides)
	if marked, err := verb.MarkGrantConditions(s.Overrides, s.GrantConditions); err == nil && len(s.GrantConditions) > 0 {
		out += " condition " + ConditionsLabel(marked, s.GrantConditions)
	}
	return out
}

func CapsRequestOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.CapsRequestAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return CapsRequestWith(ctx, c, a, out) })
}

func CapsRequestsOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.CapsRequestsAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return CapsRequestsWith(ctx, c, a, out) })
}

func CapsDecideOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.CapsDecideAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return CapsDecideWith(ctx, c, a, out) })
}

// --- rendering ---

// CapsRequestTask is one task's entries, in the order a surface shows them:
// pending first.
type CapsRequestTask struct {
	Task     string
	Pending  protocol.Capability
	Rows     []protocol.CapsRequestRow
	Dropped  uint32
	LastSeen uint64
}

// CapsRequestsByTask groups rows by task, tasks with pending entries first,
// then by latest activity.
func CapsRequestsByTask(rows []protocol.CapsRequestRow) []CapsRequestTask {
	idx := map[string]int{}
	var out []CapsRequestTask
	for _, r := range rows {
		t := hex.EncodeToString(r.TaskId.Id[:])
		i, ok := idx[t]
		if !ok {
			i = len(out)
			idx[t] = i
			out = append(out, CapsRequestTask{Task: t})
		}
		g := &out[i]
		g.Rows = append(g.Rows, r)
		if r.EntryState == protocol.CapsRequestState_Pending {
			g.Pending |= r.Bit
		}
		g.Dropped = r.TaskDropped
		if r.LastAt > g.LastSeen {
			g.LastSeen = r.LastAt
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := out[i].Pending != 0, out[j].Pending != 0
		if pi != pj {
			return pi
		}
		return out[i].LastSeen > out[j].LastSeen
	})
	return out
}

// CapsRequestPendingCount is how many entries are pending in rows: the
// number the TUI header and the WebUI 権限 area show.
func CapsRequestPendingCount(rows []protocol.CapsRequestRow) int {
	n := 0
	for _, r := range rows {
		if r.EntryState == protocol.CapsRequestState_Pending {
			n++
		}
	}
	return n
}

// CapsRequestWanted is each task's pending bits, by task id hex: what `ls`
// prints as wanted= and the overview lists. Decided entries are not in it.
func CapsRequestWanted(rows []protocol.CapsRequestRow) map[string]protocol.Capability {
	out := map[string]protocol.Capability{}
	for _, r := range rows {
		if r.EntryState == protocol.CapsRequestState_Pending {
			out[hex.EncodeToString(r.TaskId.Id[:])] |= r.Bit
		}
	}
	return out
}

// CapsBitNames is a mask as its bit names, in CapsLabel's order; [] (never
// nil) for none, so a JSON field always carries a list.
func CapsBitNames(c protocol.Capability) []string {
	out := []string{}
	for _, g := range GrantableCaps() {
		if g == protocol.Capability_None || g == protocol.Capability_All {
			continue
		}
		if c&g == g {
			out = append(out, g.String())
		}
	}
	return out
}

// CapsRequestSource names what fed a row: requested, denied, or both.
func CapsRequestSource(r protocol.CapsRequestRow) string {
	switch {
	case r.FromRequest() && r.FromDenial():
		return "requested+denied"
	case r.FromRequest():
		return "requested"
	}
	return "denied"
}

// CapsRequestRowLine is one row: bit, state, source, count, the refused kind,
// age. The reason is not here: it is the task's words and goes on its own,
// fenced line (CapsRequestReasonLine).
func CapsRequestRowLine(r protocol.CapsRequestRow, now time.Time) string {
	kind := "-"
	if r.FromDenial() {
		kind = EnumWireName(r.LastKind.String())
	}
	line := fmt.Sprintf("%-16s %-8s %-16s count=%d refused=%s last=%s",
		CapsLabel(r.Bit), EnumWireName(r.EntryState.String()), CapsRequestSource(r), r.Count, kind, issueAgo(r.LastAt, now))
	if e := CapsRequestExpiry(r, now); e != "" {
		line += " " + e
	}
	return line
}

// capsRequestExpiresAt is when a decided row is removed; zero while pending.
func capsRequestExpiresAt(r protocol.CapsRequestRow) time.Time {
	if r.DecidedAt == 0 {
		return time.Time{}
	}
	keep := protocol.CapsRequestApprovedKeep
	if r.EntryState == protocol.CapsRequestState_Rejected {
		keep = protocol.CapsRequestRejectedKeep
	}
	return time.Unix(0, int64(r.DecidedAt)).Add(keep)
}

// CapsRequestExpiry is a decided row's `decided=<age> expires=in <left>`
// ("" while pending): after it, the next refusal of the bit asks again.
func CapsRequestExpiry(r protocol.CapsRequestRow, now time.Time) string {
	at := capsRequestExpiresAt(r)
	if at.IsZero() {
		return ""
	}
	left := at.Sub(now)
	if left < 0 {
		left = 0
	}
	return fmt.Sprintf("decided=%s expires=in %s", issueAgo(r.DecidedAt, now), shortDays(left))
}

// shortDays is a duration the way an expiry reads: whole days from two days
// up, else hours, rounded up -- an entry rejected a second ago reads "30d",
// not "29d".
func shortDays(d time.Duration) string {
	const day = 24 * time.Hour
	if d > 47*time.Hour {
		return fmt.Sprintf("%dd", int((d+day-1)/day))
	}
	return fmt.Sprintf("%dh", int((d+time.Hour-1)/time.Hour))
}

// CapsRequestCounts are a list's entries by state.
type CapsRequestCounts struct{ Pending, Approved, Rejected int }

func CapsRequestCountsOf(rows []protocol.CapsRequestRow) CapsRequestCounts {
	var c CapsRequestCounts
	for _, r := range rows {
		switch r.EntryState {
		case protocol.CapsRequestState_Pending:
			c.Pending++
		case protocol.CapsRequestState_Approved:
			c.Approved++
		case protocol.CapsRequestState_Rejected:
			c.Rejected++
		}
	}
	return c
}

// CapsRequestShown is the rows a list shows: the pending ones, and with all
// the decided ones too. Every surface filters through it.
func CapsRequestShown(rows []protocol.CapsRequestRow, all bool) []protocol.CapsRequestRow {
	if all {
		return rows
	}
	out := make([]protocol.CapsRequestRow, 0, len(rows))
	for _, r := range rows {
		if r.EntryState == protocol.CapsRequestState_Pending {
			out = append(out, r)
		}
	}
	return out
}

// CapsRequestCountsLine is the head of every list: each state's count, zero
// included, and whether the decided ones are listed.
func CapsRequestCountsLine(rows []protocol.CapsRequestRow, dropped uint32, all bool) string {
	c := CapsRequestCountsOf(rows)
	shown := "--all lists them"
	if all {
		shown = "listed"
	}
	return fmt.Sprintf("%d pending, %d approved, %d rejected (%s), %d dropped by a full list", c.Pending, c.Approved, c.Rejected, shown, dropped)
}

// CapsRequestReasonLine is a row's reason, marked as the task's words; "" when
// it gave none.
func CapsRequestReasonLine(r protocol.CapsRequestRow) string {
	if len(r.Reason) == 0 {
		return ""
	}
	return "reason (written by the task): " + IssueOneLine(string(r.Reason))
}

// CapsRequestListText is `caps requests`: the counts of every state, then one
// block per task, pending first -- the pending entries only unless all.
func CapsRequestListText(rows []protocol.CapsRequestRow, dropped uint32, now time.Time, all bool) string {
	var b strings.Builder
	groups := CapsRequestsByTask(CapsRequestShown(rows, all))
	fmt.Fprintf(&b, "caps requests: %s, %d tasks shown\n", CapsRequestCountsLine(rows, dropped, all), len(groups))
	for _, g := range groups {
		fmt.Fprintf(&b, "%s  pending=%s  dropped=%d\n", g.Task, CapsLabel(g.Pending), g.Dropped)
		for _, r := range g.Rows {
			fmt.Fprintf(&b, "  %s\n", CapsRequestRowLine(r, now))
			if l := CapsRequestReasonLine(r); l != "" {
				fmt.Fprintf(&b, "    %s\n", l)
			}
		}
	}
	return b.String()
}

type capsRequestRowJSON struct {
	Task        string `json:"task"`
	Bit         string `json:"bit"`
	State       string `json:"state"`
	FromRequest bool   `json:"from_request"`
	FromDenial  bool   `json:"from_denial"`
	Count       uint32 `json:"count"`
	FirstAt     string `json:"first_at"`
	LastAt      string `json:"last_at"`
	LastKind    string `json:"last_kind"`
	TaskDropped uint32 `json:"task_dropped"`
	Reason      string `json:"reason"`
	DecidedAt   string `json:"decided_at"`
	ExpiresAt   string `json:"expires_at"`
}

// CapsRequestListJSON is `caps requests --json`: the counts of every state,
// then the rows the text would list (pending only unless all), every field.
func CapsRequestListJSON(out io.Writer, rows []protocol.CapsRequestRow, dropped uint32, all bool, now time.Time) error {
	c := CapsRequestCountsOf(rows)
	doc := struct {
		Dropped  uint32               `json:"dropped"`
		Pending  int                  `json:"pending"`
		Approved int                  `json:"approved"`
		Rejected int                  `json:"rejected"`
		All      bool                 `json:"all"`
		Rows     []capsRequestRowJSON `json:"rows"`
	}{Dropped: dropped, Pending: c.Pending, Approved: c.Approved, Rejected: c.Rejected, All: all, Rows: []capsRequestRowJSON{}}
	for _, r := range CapsRequestShown(rows, all) {
		j := capsRequestRowJSON{Task: hex.EncodeToString(r.TaskId.Id[:]), Bit: CapsLabel(r.Bit),
			State: EnumWireName(r.EntryState.String()), FromRequest: r.FromRequest(), FromDenial: r.FromDenial(),
			Count: r.Count, FirstAt: rfc3339(r.FirstAt), LastAt: rfc3339(r.LastAt), TaskDropped: r.TaskDropped,
			Reason: string(r.Reason)}
		if r.FromDenial() {
			j.LastKind = EnumWireName(r.LastKind.String())
		}
		if r.DecidedAt != 0 {
			j.DecidedAt = rfc3339(r.DecidedAt)
			j.ExpiresAt = capsRequestExpiresAt(r).UTC().Format(time.RFC3339)
		}
		doc.Rows = append(doc.Rows, j)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}
