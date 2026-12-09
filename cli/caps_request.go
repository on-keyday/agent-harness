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
	protocol.CapsRequestStatus_Rejected:       "every bit named was rejected earlier; ask the operator directly if it is still needed",
	protocol.CapsRequestStatus_TooMany:        fmt.Sprintf("this task already has %d pending requests", protocol.CapsRequestPendingPerTask),
	protocol.CapsRequestStatus_Full:           fmt.Sprintf("the server's list holds %d entries, all pending", protocol.CapsRequestMaxEntries),
	protocol.CapsRequestStatus_BadReason:      fmt.Sprintf("the reason is not valid UTF-8 or over %d characters", protocol.CapsRequestReasonMax),
	protocol.CapsRequestStatus_Operator:       "only a task asks for a capability; the operator holds every bit",
	protocol.CapsRequestStatus_Held:           "this task already holds every bit named",
	protocol.CapsRequestStatus_NoBits:         "name at least one capability",
	protocol.CapsRequestStatus_NoSuchTask:     "no such task, or not one you could caps-set",
	protocol.CapsRequestStatus_NothingPending: "the task has no matching request to decide",
	protocol.CapsRequestStatus_SetCapsRefused: "the caps set the approval runs was refused",
	protocol.CapsRequestStatus_InternalError:  "the server failed; see its log",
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

// CapsRequestDecide approves (a caps set adding the bits) or rejects a task's
// entries; caps 0 = every pending one. It returns the bits decided and, for an
// approval, the task's caps after.
func (c *Client) CapsRequestDecide(ctx context.Context, taskHex string, caps protocol.Capability, approve bool) (decided, after protocol.Capability, err error) {
	verbName := "reject"
	if approve {
		verbName = "approve"
	}
	tid, err := parseTaskIDHex(taskHex)
	if err != nil {
		return 0, 0, fmt.Errorf("caps %s: %w", verbName, err)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_CapsRequestDecide}}
	body := protocol.CapsRequestDecideRequest{TaskId: tid, Caps: caps}
	body.SetApprove(approve)
	req.SetCapsRequestDecide(body)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return 0, 0, err
	}
	r, err := capsRequestAnswer(verbName, req, resp)
	if err != nil {
		return 0, 0, err
	}
	if err := CapsRequestStatusError(verbName, r.Status, r.Message); err != nil {
		return 0, 0, err
	}
	return r.Bits, r.CapsAfter, nil
}

// --- the verbs, for a surface holding a *Client ---

// CapsRequestWith runs caps request and says which bits are now pending.
func CapsRequestWith(ctx context.Context, c *Client, a verb.CapsRequestAction, out io.Writer) error {
	if a.Caps == nil || *a.Caps == 0 {
		return fmt.Errorf("caps request: --caps names nothing")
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

// CapsRequestsWith runs caps requests.
func CapsRequestsWith(ctx context.Context, c *Client, asJSON bool, out io.Writer) error {
	rows, dropped, err := c.CapsRequestList(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	if asJSON {
		return CapsRequestListJSON(out, rows, dropped)
	}
	_, err = io.WriteString(out, CapsRequestListText(rows, dropped, now))
	return err
}

// CapsDecideWith runs caps approve / caps reject.
func CapsDecideWith(ctx context.Context, c *Client, a verb.CapsDecideAction, out io.Writer) error {
	approve := a.Sub == verb.SubApprove
	var caps protocol.Capability
	if a.Caps != nil {
		caps = *a.Caps
	}
	decided, after, err := c.CapsRequestDecide(ctx, a.TaskID, caps, approve)
	if err != nil {
		return err
	}
	if approve {
		fmt.Fprintf(out, "caps approve %s: granted %s; caps now %s\n", a.TaskID, CapsLabel(decided), CapsLabel(after))
	} else {
		fmt.Fprintf(out, "caps reject %s: rejected %s; later refusals of these bits are counted, not asked again\n", a.TaskID, CapsLabel(decided))
	}
	return nil
}

func CapsRequestOut(ctx context.Context, peerCID objproto.ConnectionID, a verb.CapsRequestAction, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return CapsRequestWith(ctx, c, a, out) })
}

func CapsRequestsOut(ctx context.Context, peerCID objproto.ConnectionID, asJSON bool, out io.Writer) error {
	return recordDial(ctx, peerCID, func(c *Client) error { return CapsRequestsWith(ctx, c, asJSON, out) })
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
	return fmt.Sprintf("%-16s %-8s %-16s count=%d refused=%s last=%s",
		CapsLabel(r.Bit), EnumWireName(r.EntryState.String()), CapsRequestSource(r), r.Count, kind, issueAgo(r.LastAt, now))
}

// CapsRequestReasonLine is a row's reason, marked as the task's words; "" when
// it gave none.
func CapsRequestReasonLine(r protocol.CapsRequestRow) string {
	if len(r.Reason) == 0 {
		return ""
	}
	return "reason (written by the task): " + IssueOneLine(string(r.Reason))
}

// CapsRequestListText is `caps requests`: one block per task, pending first,
// and every count printed (zero included).
func CapsRequestListText(rows []protocol.CapsRequestRow, dropped uint32, now time.Time) string {
	var b strings.Builder
	groups := CapsRequestsByTask(rows)
	fmt.Fprintf(&b, "caps requests: %d pending, %d tasks, %d dropped (list full)\n", CapsRequestPendingCount(rows), len(groups), dropped)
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
}

// CapsRequestListJSON is `caps requests --json`: every field, none elided.
func CapsRequestListJSON(out io.Writer, rows []protocol.CapsRequestRow, dropped uint32) error {
	doc := struct {
		Dropped uint32               `json:"dropped"`
		Rows    []capsRequestRowJSON `json:"rows"`
	}{Dropped: dropped, Rows: []capsRequestRowJSON{}}
	for _, r := range rows {
		j := capsRequestRowJSON{Task: hex.EncodeToString(r.TaskId.Id[:]), Bit: CapsLabel(r.Bit),
			State: EnumWireName(r.EntryState.String()), FromRequest: r.FromRequest(), FromDenial: r.FromDenial(),
			Count: r.Count, FirstAt: rfc3339(r.FirstAt), LastAt: rfc3339(r.LastAt), TaskDropped: r.TaskDropped,
			Reason: string(r.Reason)}
		if r.FromDenial() {
			j.LastKind = EnumWireName(r.LastKind.String())
		}
		doc.Rows = append(doc.Rows, j)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}
