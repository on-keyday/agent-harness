package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// The nine issue verbs (docs/superpowers/specs/2026-12-09-issue-tracker-design.md):
// new, edit, propose, decide, close, reopen, rm, ls, show. The start machinery
// is issue_start.go; this file is what a caller may ask of the tracker.
//
// The central gate (authority.RequestNeed) has already checked the bits: the
// filer's verbs need issue_edit, decide needs issue_decide and spawn (resume
// instead when it names an ended task; neither for a drop), ls and
// stats need any issue bit (issue_view, which does nothing else, included).
// Show's bit is checked here (the route defers ClauseIssueRead), because a task
// started or resumed by a decision shows the issue it was started for with no
// bit (gate.Principal.OwnIssue); any other issue needs an issue bit. What is left here is reach (D21, revised): an
// issue is reached through its filer in the bit's task scope, for reading as for
// acting; the caller's visibility is not consulted (gate/issue_reach.go). The default scope is the
// caller's subtree; the operator reaches every issue. An issue out of reach
// answers no_such_issue, never a denial.

// issueBodyReadMax bounds one IssueBody stream: the limits at four UTF-8 bytes
// a code point (title, body, key, text, eight proposals) come to about 54 KB.
const issueBodyReadMax = 64 << 10

func issueRefusal(st protocol.IssueStatus, format string, args ...any) protocol.IssueResponse {
	r := protocol.IssueResponse{Status: st}
	if format != "" {
		r.SetMessage([]byte(fmt.Sprintf(format, args...)))
	}
	return r
}

func issueIDFromHex(idHex string) protocol.IssueID {
	var id protocol.IssueID
	raw, _ := hex.DecodeString(idHex)
	copy(id.Id[:], raw)
	return id
}

func issueHexOf(id protocol.IssueID) string { return hex.EncodeToString(id.Id[:]) }

func issueOK(i Issue) protocol.IssueResponse {
	return protocol.IssueResponse{Status: protocol.IssueStatus_Ok, Id: issueIDFromHex(i.ID), IssueState: i.State}
}

func (o *IssueOps) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *IssueOps) changed(id string) {
	if o.OnChanged != nil {
		o.OnChanged(id)
	}
}

func (o *IssueOps) ready() bool { return o.Ready == nil || o.Ready() }

// handleIssue dispatches the ten kinds. The kinds that carry a body read it
// from its payload stream off the receive loop, as a schedule's prompt is read.
func (h *TaskHandler) handleIssue(c *call) {
	who, conn, req := callerOf(c), c.Conn(), c.Req()
	kind := req.Header.Kind
	deny := func(c protocol.Capability) {
		h.denyTaskControl(conn, kind, req.Header.RequestId, c)
	}
	send := func(r protocol.IssueResponse) {
		resp := protocol.TaskControlResponse{Kind: kind, RequestId: req.Header.RequestId}
		switch kind {
		case protocol.TaskControlKind_IssueNew:
			resp.SetIssueNew(r)
		case protocol.TaskControlKind_IssueEdit:
			resp.SetIssueEdit(r)
		case protocol.TaskControlKind_IssuePropose:
			resp.SetIssuePropose(r)
		case protocol.TaskControlKind_IssueDecide:
			resp.SetIssueDecide(r)
		case protocol.TaskControlKind_IssueClose:
			resp.SetIssueClose(r)
		case protocol.TaskControlKind_IssueReopen:
			resp.SetIssueReopen(r)
		case protocol.TaskControlKind_IssueRm:
			resp.SetIssueRm(r)
		case protocol.TaskControlKind_IssueArchive:
			resp.SetIssueArchive(r)
		case protocol.TaskControlKind_IssueUnarchive:
			resp.SetIssueUnarchive(r)
		case protocol.TaskControlKind_IssueList:
			resp.SetIssueList(r)
		case protocol.TaskControlKind_IssueShow:
			resp.SetIssueShow(r)
		case protocol.TaskControlKind_IssueStats:
			resp.SetIssueStats(r)
		}
		conn.SendMessage(resp.MustAppend([]byte{byte(appwire.AppKind_TaskControl)})) //nolint:errcheck
	}
	empty := func() {
		discardPayloadStreams(conn, req)
		send(issueRefusal(protocol.IssueStatus_InternalError, "empty request"))
	}
	if h.Issues == nil || h.Issues.Store == nil {
		discardPayloadStreams(conn, req)
		send(issueRefusal(protocol.IssueStatus_InternalError, "this server keeps no issues"))
		return
	}
	switch kind {
	case protocol.TaskControlKind_IssueNew:
		r := req.IssueNew()
		if r == nil {
			empty()
			return
		}
		repo, agent := optString(r.RepoPresent(), r.RepoPath()), optString(r.AgentPresent(), r.AgentProfile())
		args := optArgs(r.AgentArgsPresent(), r.AgentArgs())
		h.withIssueBody(conn, r.BodyStreamId, send, func(body *protocol.IssueBody) {
			send(h.issueNew(who, repo, agent, args, body))
		})
	case protocol.TaskControlKind_IssueEdit:
		r := req.IssueEdit()
		if r == nil {
			empty()
			return
		}
		id := r.Id
		repo, agent := optString(r.RepoPresent(), r.RepoPath()), optString(r.AgentPresent(), r.AgentProfile())
		args := optArgs(r.AgentArgsPresent(), r.AgentArgs())
		proposal := -1
		if r.ProposalPresent() && r.Proposal() != nil {
			proposal = int(*r.Proposal())
		}
		h.withIssueBody(conn, r.BodyStreamId, send, func(body *protocol.IssueBody) {
			send(h.issueEdit(who, id, repo, agent, args, proposal, body))
		})
	case protocol.TaskControlKind_IssuePropose:
		r := req.IssuePropose()
		if r == nil {
			empty()
			return
		}
		id := r.Id
		h.withIssueBody(conn, r.BodyStreamId, send, func(body *protocol.IssueBody) {
			send(h.issuePropose(who, id, body))
		})
	case protocol.TaskControlKind_IssueDecide:
		r := req.IssueDecide()
		if r == nil {
			empty()
			return
		}
		// The decoded frame is borrowed; a re-decoded copy owns its bytes.
		var own protocol.IssueDecideRequest
		if err := own.DecodeExactCopy(r.MustAppend(nil)); err != nil {
			discardPayloadStreams(conn, req)
			send(issueRefusal(protocol.IssueStatus_InternalError, "decide: %v", err))
			return
		}
		h.withIssueDecideBodies(conn, &own, send, func(text string, conds protocol.GrantConditions) {
			resp, c := h.issueDecide(who, own.Id, &own, text, conds)
			if c != 0 {
				deny(c)
				return
			}
			send(resp)
		})
	case protocol.TaskControlKind_IssueClose:
		if r := req.IssueClose(); r != nil {
			send(h.issueClose(who, r.Id))
			return
		}
		empty()
	case protocol.TaskControlKind_IssueReopen:
		if r := req.IssueReopen(); r != nil {
			send(h.issueReopen(who, r.Id))
			return
		}
		empty()
	case protocol.TaskControlKind_IssueRm:
		if r := req.IssueRm(); r != nil {
			send(h.issueRm(who, r.Id))
			return
		}
		empty()
	case protocol.TaskControlKind_IssueArchive:
		if r := req.IssueArchive(); r != nil {
			send(h.issueArchive(who, r.Id))
			return
		}
		empty()
	case protocol.TaskControlKind_IssueUnarchive:
		if r := req.IssueUnarchive(); r != nil {
			send(h.issueUnarchive(who, r.Id))
			return
		}
		empty()
	case protocol.TaskControlKind_IssueList:
		archived := false
		if r := req.IssueList(); r != nil {
			archived = r.Archived()
		}
		body := h.issueListBody(who, archived)
		respondWithBody(conn, "issue list", &body, func(streamID uint64) {
			send(protocol.IssueResponse{Status: protocol.IssueStatus_Ok, StreamId: streamID})
		})
	case protocol.TaskControlKind_IssueShow:
		r := req.IssueShow()
		if r == nil {
			empty()
			return
		}
		id := r.Id
		// The clause the route defers: the issue the caller's task was started
		// or resumed for is shown with no bit and through no scope; any other
		// needs an issue bit (a refusal is recorded as a caps request, as
		// the gate's are), then the bit's reach.
		var reach func(Issue) bool
		if own, ok := who.OwnIssue(); ok && own == issueHexOf(id) {
			reach = func(Issue) bool { return true }
		} else {
			switch _, v := gate.RequireClause[gate.IssueReadClause](c, ""); v.Kind {
			case gate.Allowed:
			case gate.Denied:
				deny(v.Report)
				return
			default:
				send(issueRefusal(protocol.IssueStatus_NoSuchIssue, ""))
				return
			}
			reach = h.issueReadReacher(who)
		}
		detail, refusal := h.issueDetailIn(reach, id)
		if refusal != nil {
			send(*refusal)
			return
		}
		respondWithBody(conn, "issue detail", detail, func(streamID uint64) {
			send(protocol.IssueResponse{Status: protocol.IssueStatus_Ok, StreamId: streamID, Id: id, IssueState: detail.Row.IssueState})
		})
	case protocol.TaskControlKind_IssueStats:
		body := h.issueStatsBody(who)
		respondWithBody(conn, "issue stats", &body, func(streamID uint64) {
			send(protocol.IssueResponse{Status: protocol.IssueStatus_Ok, StreamId: streamID})
		})
	}
}

// optString is a presence-gated optional text field of a request; nil when absent.
func optString(present bool, v *[]uint8) *string {
	if !present || v == nil {
		return nil
	}
	s := string(*v)
	return &s
}

// optArgs is a present agent-args list (possibly empty: an edit that clears
// it), nil when the request does not name one.
func optArgs(present bool, v *protocol.AgentArgs) *[]string {
	if !present || v == nil {
		return nil
	}
	s := v.AsStrings()
	return &s
}

// issueLimitOf is the limit CheckIssueBody enforced on field, for the message.
func issueLimitOf(field string) int {
	switch field {
	case "title":
		return protocol.IssueTitleMax
	case "body":
		return protocol.IssueBodyMax
	case "key":
		return protocol.IssueKeyMax
	case "proposals":
		return protocol.IssueProposalsMax
	}
	return protocol.IssueTextMax // text, proposal
}

// readIssueBody reads the IssueBody a request named on streamID, bounded and
// cancelled past the bound, and checks its limits: refused and never cut.
func readIssueBody(conn ConnHandle, streamID uint64) (*protocol.IssueBody, protocol.IssueStatus, string) {
	raw, err := readAgentPayloadStream(conn, streamID, issueBodyReadMax)
	if errors.Is(err, errPayloadTooLarge) {
		return nil, protocol.IssueStatus_TooLong, fmt.Sprintf("the body stream exceeds %d bytes", issueBodyReadMax)
	}
	if err != nil {
		return nil, protocol.IssueStatus_BadBody, "body stream: " + err.Error()
	}
	var b protocol.IssueBody
	if err := b.DecodeExactCopy(raw); err != nil {
		return nil, protocol.IssueStatus_BadBody, "body: " + err.Error()
	}
	switch st, field, n := protocol.CheckIssueBody(&b); st {
	case protocol.IssueStatus_TooLong:
		return nil, st, fmt.Sprintf("%s is %d (at most %d)", field, n, issueLimitOf(field))
	case protocol.IssueStatus_BadBody:
		return nil, st, field + " is not valid UTF-8"
	}
	return &b, protocol.IssueStatus_Ok, ""
}

// withIssueBody runs then with the body the request named on streamID, nil when
// it named none. A body that cannot be read, or is over a limit, is answered
// through send, and then does not run.
func (h *TaskHandler) withIssueBody(conn ConnHandle, streamID uint64, send func(protocol.IssueResponse), then func(*protocol.IssueBody)) {
	if streamID == 0 {
		then(nil)
		return
	}
	go func() {
		b, st, msg := readIssueBody(conn, streamID)
		if st != protocol.IssueStatus_Ok {
			send(issueRefusal(st, "%s", msg))
			return
		}
		then(b)
	}()
}

// withIssueDecideBodies runs then with the decision text and the grant
// conditions a decide named; a refusal of either is answered and then does not
// run, and the stream not yet read is cancelled.
func (h *TaskHandler) withIssueDecideBodies(conn ConnHandle, req *protocol.IssueDecideRequest, send func(protocol.IssueResponse), then func(string, protocol.GrantConditions)) {
	if req.BodyStreamId == 0 && req.GrantConditionsStreamId == 0 {
		then("", protocol.GrantConditions{})
		return
	}
	go func() {
		var text string
		if req.BodyStreamId != 0 {
			b, st, msg := readIssueBody(conn, req.BodyStreamId)
			if st != protocol.IssueStatus_Ok {
				if req.GrantConditionsStreamId != 0 {
					discardPayloadStream(conn, req.GrantConditionsStreamId)
				}
				send(issueRefusal(st, "%s", msg))
				return
			}
			if t := b.Text(); t != nil {
				text = string(*t)
			}
		}
		conds, err := readGrantConditions(conn, req.GrantConditionsStreamId)
		if err != nil {
			send(issueRefusal(protocol.IssueStatus_BadGrantConditions, "%s", err.Error()))
			return
		}
		then(text, conds)
	}()
}

// --- reach ---

// issueActReacher is who's reach for acting on an issue through bit
// (issue_edit or issue_decide): the bit's own action scope over the issue's
// filer, resolved in gate/issue_reach.go as a schedule's is. Computed once.
func (h *TaskHandler) issueActReacher(who caller, bit protocol.Capability) func(Issue) bool {
	reach := who.IssueActReach(bit)
	return func(i Issue) bool { return reach(i.Filer) }
}

// issueReadReacher is who's reach for reading an issue: the scope of each issue
// bit it holds (issue_view's included), not its visibility. Computed once.
func (h *TaskHandler) issueReadReacher(who caller) func(Issue) bool {
	reach := who.IssueReadReach(authority.IssueViewCap, authority.IssueEditCap, authority.IssueDecideCap)
	return func(i Issue) bool { return reach(i.Filer) }
}

// issueReadReach reports whether who may know that issue i exists.
func (h *TaskHandler) issueReadReach(who caller, i Issue) bool { return h.issueReadReacher(who)(i) }

// issueFor is the issue a verb names, once the caller reaches it through reach
// (issueActReacher for a verb that acts, issueReadReacher for one that reads):
// an unknown id and one out of reach answer alike.
func (h *TaskHandler) issueFor(id protocol.IssueID, reach func(Issue) bool) (Issue, *protocol.IssueResponse) {
	i, ok := h.Issues.Store.Get(issueHexOf(id))
	if !ok || !reach(i) {
		r := issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
		return Issue{}, &r
	}
	return i, nil
}

// issueVisibleTo is ls's whole test for one issue — a bit and reach — which the
// event stream asks too, so a subscriber is never told of a row its own ls
// would not show.
func (h *TaskHandler) issueVisibleTo(who caller, i Issue) bool {
	return who.HasAny(authority.IssueReadCaps) && h.issueReadReach(who, i)
}

// issueEventVisibleTo is whether the subscriber on cid is told of a change to
// issue i: its `issue ls` would show it. A removed issue (exists false) has no
// filer left to reach through, so only the operator is told.
func (h *TaskHandler) issueEventVisibleTo(cid objproto.ConnectionID, i Issue, exists bool) bool {
	who := caller{gate.Resolve(gateFacts{h}, h.identityOf(cid)), cid}
	if !exists {
		return who.IsOperator()
	}
	return h.issueVisibleTo(who, i)
}

// --- the verbs ---

func (h *TaskHandler) issueNew(who caller, repo, agent *string, args *[]string, body *protocol.IssueBody) protocol.IssueResponse {
	ops := h.Issues
	if body == nil || body.Title() == nil || len(*body.Title()) == 0 {
		return issueRefusal(protocol.IssueStatus_BadBody, "an issue needs a title")
	}
	kind := h.lookupClientKind(who.cid)
	filer := actorHex(who.Principal)
	i := Issue{Title: string(*body.Title()), Filer: filer}
	if b := body.Body(); b != nil {
		i.Body = string(*b)
	}
	if k := body.Key(); k != nil {
		i.Key = string(*k)
	}
	if repo != nil && *repo != "" {
		i.Repo = path.Clean(*repo)
	}
	if agent != nil {
		i.Agent = *agent
	}
	if args != nil && len(*args) != 0 {
		i.AgentArgs = *args
	}
	for _, p := range body.Proposals {
		if len(p.Text) == 0 {
			return issueRefusal(protocol.IssueStatus_BadBody, "a proposal is empty")
		}
		i.Proposals = append(i.Proposals, IssueProposal{Text: string(p.Text), ByKind: kind, By: filer})
	}
	now := ops.now()
	i.CreatedAt, i.EditedAt = now, now
	i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Filed, At: now, ByKind: kind, By: filer})
	added, err := ops.Store.Add(i)
	var exists *ErrIssueKeyExists
	switch {
	case errors.As(err, &exists):
		// A status, not an error; the id only when the caller may read that issue (D21).
		r := issueRefusal(protocol.IssueStatus_Exists, "an issue with that key exists")
		if ex, _, ok := ops.Store.GetAny(exists.ID); ok && h.issueReadReach(who, ex) {
			r.Id = issueIDFromHex(exists.ID)
			r.IssueState = ex.State
		}
		return r
	case errors.Is(err, ErrIssueFull):
		return issueRefusal(protocol.IssueStatus_Full, "the server holds %d issues: archive a closed one with `issue archive`, or remove it with `issue rm` (a closed issue is archived by itself a week after it closed)", issueMax)
	case err != nil:
		return issueRefusal(protocol.IssueStatus_InternalError, "could not save the issue: %v", err)
	}
	ops.changed(added.ID)
	return issueOK(added)
}

// issueUpdate runs f on an issue the caller reaches, under the store's lock and
// only while the verb applies to its state; f's refusal, the state's and the
// save's become the response. On success OnChanged is told.
func (h *TaskHandler) issueUpdate(who caller, id protocol.IssueID, verb IssueVerb, f func(*Issue) *protocol.IssueResponse) protocol.IssueResponse {
	cur, refusal := h.issueFor(id, h.issueActReacher(who, authority.IssueEditCap))
	if refusal != nil {
		return *refusal
	}
	var refuse *protocol.IssueResponse
	var after Issue
	err := h.Issues.Store.Update(cur.ID, func(i *Issue) error {
		if !issueAllows(i.State, verb) {
			st := protocol.IssueStatus_NotOpen
			if verb == issueVerbReopen || verb == issueVerbRm {
				st = protocol.IssueStatus_NotClosed
			}
			r := issueRefusal(st, "the issue is %s", issueStateNames[i.State])
			refuse = &r
			return errIssueRefused
		}
		if r := f(i); r != nil {
			refuse = r
			return errIssueRefused
		}
		after = i.clone()
		return nil
	})
	switch {
	case errors.Is(err, errIssueRefused):
		return *refuse
	case errors.Is(err, ErrIssueNotFound):
		return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
	case err != nil:
		return issueRefusal(protocol.IssueStatus_InternalError, "could not save the issue: %v", err)
	}
	h.Issues.changed(cur.ID)
	return issueOK(after)
}

// issueEdit changes what the request names. proposal >= 0 rewrites that
// proposal's text in place (the body's text): its number, and every other
// proposal, stay as they are, so a decider's numbers still name the same
// approaches; the edited_at it advances makes a decide made on the older read
// answer `changed`.
func (h *TaskHandler) issueEdit(who caller, id protocol.IssueID, repo, agent *string, args *[]string, proposal int, body *protocol.IssueBody) protocol.IssueResponse {
	var proposalText string
	if body != nil {
		if body.Key() != nil {
			return issueRefusal(protocol.IssueStatus_BadBody, "an issue's key cannot be changed")
		}
		if len(body.Proposals) != 0 {
			return issueRefusal(protocol.IssueStatus_BadBody, "edit adds no proposal: use propose to add an approach")
		}
		if body.Text() != nil && proposal < 0 {
			return issueRefusal(protocol.IssueStatus_BadBody, "a text on edit is a proposal's new text: name the proposal")
		}
		if t := body.Title(); t != nil && len(*t) == 0 {
			return issueRefusal(protocol.IssueStatus_BadBody, "an issue needs a title")
		}
		if t := body.Text(); t != nil {
			proposalText = string(*t)
		}
	}
	if proposal >= 0 && proposalText == "" {
		return issueRefusal(protocol.IssueStatus_BadBody, "a proposal needs text: there is no removing one")
	}
	kind := h.lookupClientKind(who.cid)
	by := actorHex(who.Principal)
	now := h.Issues.now()
	return h.issueUpdate(who, id, issueVerbEdit, func(i *Issue) *protocol.IssueResponse {
		if body != nil {
			if t := body.Title(); t != nil {
				i.Title = string(*t)
			}
			if b := body.Body(); b != nil {
				i.Body = string(*b)
			}
		}
		if repo != nil {
			i.Repo = ""
			if *repo != "" {
				i.Repo = path.Clean(*repo)
			}
		}
		if agent != nil {
			i.Agent = *agent
		}
		if args != nil {
			// The whole list is replaced; an empty one clears it.
			i.AgentArgs = nil
			if len(*args) != 0 {
				i.AgentArgs = *args
			}
		}
		entry := IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Edited, At: now, ByKind: kind, By: by}
		if proposal >= 0 {
			if proposal >= len(i.Proposals) {
				r := issueRefusal(protocol.IssueStatus_BadBody, "the issue has no proposal %d", proposal)
				return &r
			}
			// The text is now the editor's words, so the proposal names them.
			i.Proposals[proposal] = IssueProposal{Text: proposalText, ByKind: kind, By: by}
			entry.Message = fmt.Sprintf("proposal [%d] rewritten", proposal)
		}
		i.EditedAt = now
		i.appendHistory(entry)
		return nil
	})
}

func (h *TaskHandler) issuePropose(who caller, id protocol.IssueID, body *protocol.IssueBody) protocol.IssueResponse {
	if body == nil || body.Text() == nil || len(*body.Text()) == 0 {
		return issueRefusal(protocol.IssueStatus_BadBody, "a proposal needs text")
	}
	text := string(*body.Text())
	kind := h.lookupClientKind(who.cid)
	by := actorHex(who.Principal)
	now := h.Issues.now()
	return h.issueUpdate(who, id, issueVerbPropose, func(i *Issue) *protocol.IssueResponse {
		if len(i.Proposals) >= protocol.IssueProposalsMax {
			r := issueRefusal(protocol.IssueStatus_TooLong, "proposals is %d (at most %d)", len(i.Proposals)+1, protocol.IssueProposalsMax)
			return &r
		}
		i.Proposals = append(i.Proposals, IssueProposal{Text: text, ByKind: kind, By: by})
		i.EditedAt = now
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Proposed, At: now, ByKind: kind, By: by})
		return nil
	})
}

// issueClose drops an open issue without starting anything.
func (h *TaskHandler) issueClose(who caller, id protocol.IssueID) protocol.IssueResponse {
	kind := h.lookupClientKind(who.cid)
	by := actorHex(who.Principal)
	now := h.Issues.now()
	return h.issueUpdate(who, id, issueVerbClose, func(i *Issue) *protocol.IssueResponse {
		i.State, i.CloseReason, i.EditedAt = protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped, now
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Closed, At: now, ByKind: kind, By: by})
		return nil
	})
}

func (h *TaskHandler) issueReopen(who caller, id protocol.IssueID) protocol.IssueResponse {
	kind := h.lookupClientKind(who.cid)
	by := actorHex(who.Principal)
	now := h.Issues.now()
	return h.issueUpdate(who, id, issueVerbReopen, func(i *Issue) *protocol.IssueResponse {
		i.State, i.CloseReason, i.EditedAt = protocol.IssueState_Open, protocol.IssueCloseReason_None, now
		i.Decision = nil
		i.appendHistory(IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Reopened, At: now, ByKind: kind, By: by})
		return nil
	})
}

// issueRm deletes a closed issue.
func (h *TaskHandler) issueRm(who caller, id protocol.IssueID) protocol.IssueResponse {
	reach := h.issueActReacher(who, authority.IssueEditCap)
	cur, refusal := h.issueFor(id, reach)
	if refusal != nil {
		// Not in the live list: an archived issue is removed the same way (A6),
		// and is closed by construction.
		if a, archived, ok := h.Issues.Store.GetAny(issueHexOf(id)); ok && archived && reach(a) {
			switch err := h.Issues.Store.RemoveArchived(a.ID); {
			case errors.Is(err, ErrIssueNotFound):
				return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
			case err != nil:
				return issueRefusal(protocol.IssueStatus_InternalError, "could not save the archive: %v", err)
			}
			return issueOK(a)
		}
		return *refusal
	}
	removed, err := h.Issues.Store.RemoveIf(cur.ID, func(i Issue) bool { return issueAllows(i.State, issueVerbRm) })
	switch {
	case errors.Is(err, ErrIssueNotFound):
		return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
	case err != nil:
		return issueRefusal(protocol.IssueStatus_InternalError, "could not save the issues: %v", err)
	case !removed:
		return issueRefusal(protocol.IssueStatus_NotClosed, "only a closed issue can be removed")
	}
	h.Issues.changed(cur.ID)
	cur.State = protocol.IssueState_Closed
	return issueOK(cur)
}

// issueArchive moves a closed issue out of the live list into the archive (A1).
// It is issueRm's power and reach: issue_edit over the issue's filer.
func (h *TaskHandler) issueArchive(who caller, id protocol.IssueID) protocol.IssueResponse {
	reach := h.issueActReacher(who, authority.IssueEditCap)
	cur, refusal := h.issueFor(id, reach)
	if refusal != nil {
		if a, archived, ok := h.Issues.Store.GetAny(issueHexOf(id)); ok && archived && reach(a) {
			return issueRefusal(protocol.IssueStatus_NoSuchIssue, "that issue is already archived")
		}
		return *refusal
	}
	switch err := h.Issues.Store.Archive(cur.ID, func(i Issue) bool { return i.State == protocol.IssueState_Closed }); {
	case errors.Is(err, ErrIssueNotFound):
		return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
	case errors.Is(err, ErrIssueNotArchivable):
		return issueRefusal(protocol.IssueStatus_NotClosed, "only a closed issue can be archived (the issue is %s)", issueStateNames[cur.State])
	case errors.Is(err, ErrIssueArchiveFull):
		return issueRefusal(protocol.IssueStatus_Full, "the archive holds %d issues: remove an archived one with `issue rm <id>`", issueArchiveMax)
	case err != nil:
		return issueRefusal(protocol.IssueStatus_InternalError, "could not save the issues: %v", err)
	}
	h.Issues.changed(cur.ID)
	return issueOK(cur)
}

// issueUnarchive moves an archived issue back into the live list, closed (A6).
func (h *TaskHandler) issueUnarchive(who caller, id protocol.IssueID) protocol.IssueResponse {
	a, archived, ok := h.Issues.Store.GetAny(issueHexOf(id))
	if !ok || !archived || !h.issueActReacher(who, authority.IssueEditCap)(a) {
		return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
	}
	switch err := h.Issues.Store.Unarchive(a.ID); {
	case errors.Is(err, ErrIssueNotFound):
		return issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
	case errors.Is(err, ErrIssueFull):
		return issueRefusal(protocol.IssueStatus_Full, "the live list holds %d issues: archive or remove one first", issueMax)
	case err != nil:
		return issueRefusal(protocol.IssueStatus_InternalError, "could not save the issues: %v", err)
	}
	h.Issues.changed(a.ID)
	return issueOK(a)
}

// issueDecideGrantRequest reads a decide's authority block as a grant request. A half
// the decide does not carry is the least authority: no capabilities, the
// default scope. The started task is bounded by the decider either way
// (grantFor), and never carries the filer's grant (D15).
func issueDecideGrantRequest(req *protocol.IssueDecideRequest, conds protocol.GrantConditions, namer func(string) ([]byte, error)) (grantRequest, error) {
	r, err := specGrantRequest(req, conds, namer)
	if err != nil {
		return grantRequest{}, err
	}
	if !r.ScopePresent {
		r.Scope = authority.DefaultScope()
	}
	return r, nil
}

// issueDropShape is why a drop request is malformed, "" when it is not: a drop
// starts no task, so a proposal, a run deadline, a runner, any authority or
// grant conditions would be ignored, and an ignored field is a refusal here
// rather than a silent no-op.
func issueDropShape(req *protocol.IssueDecideRequest) string {
	switch {
	case req.ProposalPresent():
		return "a drop takes no proposal: the text is the reason"
	case req.DeadlinePresent(), req.SelectorPresent():
		return "a drop starts no task, so it takes no deadline or runner"
	case req.RequestedCapsPresent(), req.ScopePresent(), req.DelegateCapsPresent(), req.DelegateScopePresent(),
		req.SpawnDepthPresent(), req.MaxDescendantsPresent(), req.GrantConditionsStreamId != 0:
		return "a drop starts no task, so it takes no authority"
	case req.TaskPresent(), req.ResumeConversation():
		return "a drop starts no task, so it resumes none"
	case req.DeliverPresent():
		return "a drop starts no task, so it takes no deliver"
	case req.AgentPresent(), req.AgentArgsPresent():
		return "a drop starts no task, so it takes no agent or agent args"
	case req.QuietPresent(), req.BlockedPresent(), req.QueueTimeoutPresent(), req.TurnEndPresent(), req.KindPresent(),
		req.SizePresent(), req.RecordSet(), req.PtySet(), req.LayoutPresent():
		return "a drop starts no task, so it takes no run option"
	}
	return ""
}

// issueRun is a decide's `session new` run options as the handler resolved
// them (Amendment 14): the kind, and the RunSpec without its mode and
// deadline, which decideIssue fills.
type issueRun struct {
	kind              protocol.TaskKind
	spec              RunSpec
	queueTimeoutNamed bool
}

// issueDecideRun reads a decide's run options as a background open reads its
// own (openBackground, recordForOpen, resolveNoPTY): a kind a session can
// have, conditions the server can honour for it, a PTY a stream does not
// refuse, the record switch and the layout. task is the ended task the decide
// resumes, "" for a creation. A refusal comes back as a response; a missing
// bit as the capability to deny with: record_persist over the resumed task
// (the bit itself is the gate's ClauseRecordOn), worktree_mode for a layout.
func (h *TaskHandler) issueDecideRun(who caller, req *protocol.IssueDecideRequest, task string) (issueRun, *protocol.IssueResponse, protocol.Capability) {
	bad := func(format string, a ...any) (issueRun, *protocol.IssueResponse, protocol.Capability) {
		r := issueRefusal(protocol.IssueStatus_BadBody, format, a...)
		return issueRun{}, &r, 0
	}
	run := issueRun{kind: protocol.TaskKind_Interactive}
	if req.KindPresent() && req.Kind() != nil {
		run.kind = *req.Kind()
		if !protocol.IsSessionKind(run.kind) {
			return bad("kind %s: a decision runs oneshot, interactive or stream", run.kind)
		}
	}
	var wc protocol.BackgroundConditions
	if req.QuietPresent() && req.QuietMs() != nil {
		wc.QuietMs = *req.QuietMs()
	}
	if req.BlockedPresent() && req.BlockedMs() != nil {
		wc.BlockedMs = *req.BlockedMs()
	}
	if req.QueueTimeoutPresent() && req.QueueTimeoutMs() != nil {
		wc.QueueTimeoutMs, run.queueTimeoutNamed = *req.QueueTimeoutMs(), true
	}
	if req.TurnEndPresent() && req.TurnEnd() != nil {
		wc.TurnEnd = *req.TurnEnd()
	}
	if p, msg := checkConditions(&wc, run.kind); p != condOK {
		return bad("%s", msg)
	}
	run.spec.Cond = ConditionsFromWire(&wc)
	if req.SizePresent() && req.InitialRows() != nil && req.InitialCols() != nil {
		run.spec.Cond.Rows, run.spec.Cond.Cols = *req.InitialRows(), *req.InitialCols()
	}
	stream := run.kind == protocol.TaskKind_Stream
	switch {
	case req.PtySet() && req.Pty() && stream:
		return bad("--pty: an event-stream session has no PTY")
	case req.PtySet():
		run.spec.NoPTY = !req.Pty()
	default:
		run.spec.NoPTY = run.kind == protocol.TaskKind_Oneshot // the kind's default (A-D33)
	}
	if stream {
		run.spec.NoPTY = false
	}
	// The record switch, as recordForOpen: on needs record_persist (the gate
	// checked the bit), over the resumed task too; off and nothing need
	// nothing. Nothing takes the server's default, which records a resumed
	// task only within record_persist's scope over it; outside that scope the
	// run is not recorded rather than refused (the decider asked for nothing).
	// A stream session is never recorded.
	switch {
	case req.RecordSet() && req.Record():
		if task != "" && !who.InScope(authority.RecordOnCap, task) {
			return issueRun{}, nil, authority.RecordOnCap
		}
		run.spec.Record = !stream
	case req.RecordSet():
	default:
		if _, ok := who.RequireRecordDefault(task); ok {
			run.spec.Record = !stream
		}
	}
	if req.LayoutPresent() {
		if l := layoutChoiceOf(req.Layout()); l != nil {
			if !who.Held().Has(authority.WorktreeModeCap) {
				return issueRun{}, nil, authority.WorktreeModeCap
			}
			run.spec.Layout = l
		}
	}
	return run, nil, 0
}

// issueDecideTask is the ended task a decide names to resume (32 hex), "" when
// it names none (a creation).
func issueDecideTask(req *protocol.IssueDecideRequest) string {
	if !req.TaskPresent() || req.TaskId() == nil {
		return ""
	}
	return hex.EncodeToString(req.TaskId().Id[:])
}

// issueDecide answers an issue by starting a task (a new one, or the ended task
// the request names, resumed), or, for a drop, by closing it without one. It is
// the only caller of gate.FromDecision and gate.FromResumeDecision: the permit
// carries the grant computed here with the decider as granter. A missing bit
// comes back as the capability to deny with.
func (h *TaskHandler) issueDecide(who caller, id protocol.IssueID, req *protocol.IssueDecideRequest, text string, conds protocol.GrantConditions) (protocol.IssueResponse, protocol.Capability) {
	ops := h.Issues
	if !ops.ready() || ops.Decide == nil {
		return issueRefusal(protocol.IssueStatus_NotReady, "the server is still starting its issues"), 0
	}
	cur, refusal := h.issueFor(id, h.issueActReacher(who, authority.IssueDecideCap))
	if refusal != nil {
		return *refusal, 0
	}
	// The cheap refusals first, so a decider hears the real reason; decideIssue
	// checks them again atomically with the write.
	switch {
	case !issueAllows(cur.State, issueVerbDecide):
		return issueRefusal(protocol.IssueStatus_NotOpen, "the issue is %s", issueStateNames[cur.State]), 0
	case !req.Drop() && !req.TaskPresent() && cur.Repo == "":
		return issueRefusal(protocol.IssueStatus_RepoRequired, "the issue has no repo: edit it with --repo first"), 0
	case req.ResumeConversation() && !req.TaskPresent():
		return issueRefusal(protocol.IssueStatus_BadBody, "resume_conversation needs a task to resume"), 0
	case req.TaskPresent() && issueDecideTask(req) == "":
		return issueRefusal(protocol.IssueStatus_BadBody, "task_present without a task id"), 0
	}

	// A drop starts nothing, so it holds no authority, needs no spawn room and
	// carries none of the run's fields; the rest of the request builds the task.
	// A decision naming an ended task resumes it: the decider's resume reach
	// over it replaces the spawn room, and the grant is written onto it.
	var permit gate.IssueStart
	var run issueRun
	task := issueDecideTask(req)
	if req.Drop() {
		if why := issueDropShape(req); why != "" {
			return issueRefusal(protocol.IssueStatus_BadBody, "%s", why), 0
		}
	} else if task != "" {
		// Out of the resume bit's scope reads as absent, as `session new
		// --resume` answers resume_not_found: checked before anything reads the
		// task's record.
		target, ok := who.RequireResumeTarget(false, task)
		if !ok {
			return issueRefusal(protocol.IssueStatus_NoSuchTask, "no task %s within your resume reach", short(task)), 0
		}
		// Live first: a running task is also bound to its runner, and the
		// stopping check's words are for an ended one.
		if t, ok := taskFor(h, target); ok && !scheduleTerminal(t.Status) {
			return issueRefusal(protocol.IssueStatus_TaskRunning, "task %s is %v: only an ended task is resumed", short(task), t.Status), 0
		}
		if msg, stopping := h.previousRunStopping(target); stopping {
			return issueRefusal(protocol.IssueStatus_TaskRunning, "%s", msg), 0
		}
		var refusal *protocol.IssueResponse
		var c protocol.Capability
		if run, refusal, c = h.issueDecideRun(who, req, task); c != 0 {
			return protocol.IssueResponse{}, c
		} else if refusal != nil {
			return *refusal, 0
		}
		gr, err := issueDecideGrantRequest(req, conds, h.runnerNamer(who.Principal))
		if err != nil {
			return issueRefusal(protocol.IssueStatus_BadGrantConditions, "%s", err.Error()), 0
		}
		// Every half is written, as for a creation: a half the decide does not
		// name is the least authority, never the task's previous one. The two
		// spawn limits are the exception: each is written only when the decide
		// names it (IssueDecideInput.LimitsNamed), so a limit set on the task
		// is not lifted by a decide that says nothing about it.
		gr.CapsPresent, gr.ScopePresent, gr.DelegateCapsPresent, gr.DelegateScopePresent = true, true, true, true
		grant, err := h.storedGrant(who.Granter(who.Held()), gr, grantOnto(h, target, task))
		if err != nil {
			return issueRefusal(protocol.IssueStatus_ScopeNotPermitted, "%s", err.Error()), 0
		}
		if permit, ok = gate.FromResumeDecision(target, grant, run.spec.Record); !ok {
			return protocol.IssueResponse{}, authority.IssueResumeCap
		}
	} else {
		if actorHex(who.Principal) != "" {
			if err := h.spawnRoomOf(who.Principal); err != nil {
				return issueRefusal(protocol.IssueStatus_SpawnLimit, "%s", err.Error()), 0
			}
		}
		var refusal *protocol.IssueResponse
		var c protocol.Capability
		if run, refusal, c = h.issueDecideRun(who, req, ""); c != 0 {
			return protocol.IssueResponse{}, c
		} else if refusal != nil {
			return *refusal, 0
		}
		gr, err := issueDecideGrantRequest(req, conds, h.runnerNamer(who.Principal))
		if err != nil {
			return issueRefusal(protocol.IssueStatus_BadGrantConditions, "%s", err.Error()), 0
		}
		grant, err := h.storedGrant(who.Granter(who.Held()), gr, grantBase{})
		if err != nil {
			return issueRefusal(protocol.IssueStatus_ScopeNotPermitted, "%s", err.Error()), 0
		}
		var ok bool
		if permit, ok = gate.FromDecision(who.Principal, grant, run.spec.Record); !ok {
			return protocol.IssueResponse{}, authority.IssueSpawnCap
		}
	}

	in := IssueDecideInput{Proposal: -1, Text: text, Drop: req.Drop(), Permit: permit, Decider: who.Actor(), DeciderKind: h.lookupClientKind(who.cid),
		Task: task, ResumeConversation: req.ResumeConversation(),
		SpawnDepthNamed: req.SpawnDepthPresent(), MaxDescendantsNamed: req.MaxDescendantsPresent(),
		Kind: &run.kind, Run: run.spec, QueueTimeoutNamed: run.queueTimeoutNamed}
	if req.Drop() {
		in.Kind = nil
	}
	if req.ProposalPresent() && req.Proposal() != nil {
		in.Proposal = int(*req.Proposal())
	}
	if req.DeadlinePresent() && req.DeadlineMs() != nil {
		ms := *req.DeadlineMs()
		if ms > uint64(issueMaxDeadline/time.Millisecond) {
			return issueRefusal(protocol.IssueStatus_BadBody, "the deadline is over %s", issueMaxDeadline), 0
		}
		in.Deadline = time.Duration(ms) * time.Millisecond
	}
	if req.SeenPresent() && req.SeenEditedAt() != nil {
		in.SeenEditedAt = int64(*req.SeenEditedAt())
	}
	if !req.Drop() {
		in.Deliver = protocol.IssueDeliver_Commit
		if req.DeliverPresent() && req.Deliver() != nil {
			d := *req.Deliver()
			if _, known := issueDeliverNames[d]; !known {
				return issueRefusal(protocol.IssueStatus_BadBody, "unknown deliver %d", d), 0
			}
			in.Deliver = d
		}
	}
	if req.SelectorPresent() && req.Selector() != nil {
		in.Selector = cloneSelector(*req.Selector())
	}
	if req.AgentPresent() && req.AgentProfile() != nil {
		in.Agent = string(*req.AgentProfile())
	}
	if req.AgentArgsPresent() && req.AgentArgs() != nil {
		in.AgentArgs, in.AgentArgsPresent = req.AgentArgs().AsStrings(), true
	}

	taskHex, st, msg := ops.Decide(cur.ID, in)
	r := protocol.IssueResponse{Status: st, Id: id}
	if msg != "" {
		r.SetMessage([]byte(msg))
	}
	if after, ok := ops.Store.Get(cur.ID); ok {
		r.IssueState = after.State
	}
	if st == protocol.IssueStatus_Ok {
		r.TaskId = taskIDFromHex(taskHex)
	}
	return r, 0
}

// --- ls and show ---

func issueRow(i Issue) protocol.IssueRow {
	row := protocol.IssueRow{
		Id: issueIDFromHex(i.ID), IssueState: i.State, CloseReason: i.CloseReason, Filer: taskIDFromHex(i.Filer),
		ProposalCount: uint8(len(i.Proposals)), TaskCount: uint16(len(i.TaskIDs)),
		CreatedAt: unixNano(i.CreatedAt), EditedAt: unixNano(i.EditedAt),
	}
	row.SetTitle([]byte(i.Title))
	row.SetRepo([]byte(i.Repo))
	row.SetKey([]byte(i.Key))
	return row
}

func (h *TaskHandler) issueListBody(who caller, archived bool) protocol.IssueListBody {
	reach := h.issueReadReacher(who)
	var rows []protocol.IssueRow
	issues := h.Issues.Store.List()
	if archived {
		issues = h.Issues.Store.ListArchived()
	}
	for _, i := range issues {
		if reach(i) {
			rows = append(rows, issueRow(i))
		}
	}
	var body protocol.IssueListBody
	body.SetRows(rows)
	return body
}

func (h *TaskHandler) issueDetail(who caller, id protocol.IssueID) (*protocol.IssueDetail, *protocol.IssueResponse) {
	return h.issueDetailIn(h.issueReadReacher(who), id)
}

// issueDetailIn is issueDetail through reach: the bit's (issueReadReacher), or
// every issue for the one a task was started for (handleIssue's show).
func (h *TaskHandler) issueDetailIn(reach func(Issue) bool, id protocol.IssueID) (*protocol.IssueDetail, *protocol.IssueResponse) {
	// An archived issue is shown as a live one is (A4): same reach, same body.
	i, archived, ok := h.Issues.Store.GetAny(issueHexOf(id))
	if !ok || !reach(i) {
		r := issueRefusal(protocol.IssueStatus_NoSuchIssue, "")
		return nil, &r
	}
	d := &protocol.IssueDetail{Row: issueRow(i)}
	d.SetArchived(archived)
	d.SetAgent([]byte(i.Agent))
	d.AgentArgs = protocol.AgentArgsFromStrings(i.AgentArgs)
	d.SetBody([]byte(i.Body))
	var props []protocol.IssueProposal
	for _, p := range i.Proposals {
		w := protocol.IssueProposal{ByKind: p.ByKind, By: taskIDFromHex(p.By)}
		w.SetText([]byte(p.Text))
		props = append(props, w)
	}
	d.SetProposals(props)
	if dec := i.Decision; dec != nil {
		w := protocol.IssueDecision{Proposal: 255, ByKind: dec.ByKind, By: taskIDFromHex(dec.By), At: unixNano(dec.At)}
		if dec.Proposal >= 0 && dec.Proposal < 255 {
			w.Proposal = uint8(dec.Proposal)
		}
		w.SetText([]byte(dec.Text))
		w.SetAgent([]byte(dec.Agent))
		w.AgentArgs = protocol.AgentArgsFromStrings(dec.AgentArgs)
		d.SetDecisionPresent(true)
		d.SetDecision(w)
	}
	var ids []protocol.TaskID
	for _, t := range i.TaskIDs {
		ids = append(ids, taskIDFromHex(t))
	}
	d.SetTaskIds(ids)
	var hist []protocol.IssueHistoryEntry
	for _, e := range i.History {
		w := protocol.IssueHistoryEntry{Kind: e.Kind, At: unixNano(e.At), ByKind: e.ByKind, By: taskIDFromHex(e.By), TaskId: taskIDFromHex(e.TaskID)}
		w.SetMessage([]byte(e.Message))
		w.SetAgent([]byte(e.Agent))
		w.AgentArgs = protocol.AgentArgsFromStrings(e.AgentArgs)
		hist = append(hist, w)
	}
	d.SetHistory(hist)
	return d, nil
}
