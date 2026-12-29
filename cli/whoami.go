package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// WhoAmIWith sends a whoami TaskControl request over an already-connected
// client and returns the server's decoded self-identity response. No
// capability is required: the answer is the caller's OWN principal plus the
// capability set the server enforces for THIS connection (callerCaps),
// resolved from the connection principal rather than anything the client
// sends. Long-lived embedders (TUI/WebUI) that already hold a *Client call
// this form; short-lived processes use WhoAmI.
func WhoAmIWith(ctx context.Context, c taskControlClient) (protocol.WhoAmIResponse, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Whoami}}
	req.SetWhoami(protocol.WhoAmIRequest{Reserved: 0})

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return protocol.WhoAmIResponse{}, err
	}
	if resp.Kind != protocol.TaskControlKind_Whoami {
		return protocol.WhoAmIResponse{}, fmt.Errorf("unexpected response kind: %v (want Whoami)", resp.Kind)
	}
	w := resp.Whoami()
	if w == nil {
		return protocol.WhoAmIResponse{}, fmt.Errorf("response missing Whoami variant")
	}
	return *w, nil
}

// WhoAmI dials the server and returns the decoded whoami response. Identity
// (agent vs operator) is auto-selected from the env by the shared Dial path —
// exactly as every other harness-cli subcommand, so an in-task agent reports
// its confined caps and an operator shell reports operator/all.
func WhoAmI(ctx context.Context, serverCID objproto.ConnectionID) (protocol.WhoAmIResponse, error) {
	c, err := Dial(ctx, serverCID, protocol.ClientSurface_Cli)
	if err != nil {
		return protocol.WhoAmIResponse{}, fmt.Errorf("dial server: %w", err)
	}
	defer c.Close()
	return WhoAmIWith(ctx, c)
}

// SelfGrantConditions fetches the bodies of the caller's own grant
// conditions through a List naming the caller's own task (the whoami answer
// carries only markers, grant conditions C6). nil when no override is marked,
// for the operator, or when the row does not come back; the markers then
// render as "(condition unknown)". A listing that fails is returned as the
// error, so the caller can say why the bodies are missing.
func SelfGrantConditions(ctx context.Context, c *Client, resp protocol.WhoAmIResponse) ([]protocol.GrantCondition, error) {
	marked := false
	for _, o := range resp.Overrides {
		marked = marked || o.Conditioned()
	}
	if !marked || isZeroTaskID(resp.PrincipalTaskId) {
		return nil, nil
	}
	row, ok, err := c.SnapshotTask(ctx, resp.PrincipalTaskId)
	if err != nil {
		return nil, fmt.Errorf("grant condition bodies: %w", err)
	}
	if !ok {
		return nil, nil
	}
	return row.GrantConditions, nil
}

// isZeroTaskID reports whether a TaskID is all-zero (the operator / no-creator
// sentinel used throughout the protocol).
func isZeroTaskID(t protocol.TaskID) bool { return t.Id == ([16]byte{}) }

// ServerRevisionLabel renders the server's build for a human: the full commit,
// or an explicit unknown.
//
// Never elided, and that is the point rather than a style choice. An empty
// revision is a REAL answer — a server built with -buildvcs=false carries none
// — and a line that simply omits the field cannot be told from a server too old
// to send one. The two demand opposite actions (rebuild it properly vs restart
// it), so they must not look the same.
func ServerRevisionLabel(resp protocol.WhoAmIResponse) string {
	rev := string(resp.ServerRevision)
	if rev == "" {
		return "unknown (server built without VCS stamping)"
	}
	if resp.ServerDirty() {
		return rev + " DIRTY"
	}
	return rev
}

// WriteWhoAmI renders a WhoAmIResponse to out. Human form is two lines:
//
//	operator                                  caps=all
//	server=<full-hex>
//	task=<full-hex>  by=<creator8>            caps=spawn,file_read
//	server=<full-hex> DIRTY
//
// An all-zero principal means an operator connection (no confined principal →
// full authority). The server line is its own line rather than a suffix because
// it is about a different subject — the process answering, not the caller — and
// it is the one field here somebody greps for during a deploy.
//
// JSON form emits the same fields with hex task ids ("" when zero) for
// scripting.
func WriteWhoAmI(out io.Writer, resp protocol.WhoAmIResponse, asJSON bool) error {
	return WriteWhoAmIWith(out, resp, nil, asJSON)
}

// WriteWhoAmIWith is WriteWhoAmI with the bodies of the caller's grant
// conditions. The whoami answer itself carries only each override's marker
// (grant conditions C6), which renders "(condition unknown)"; conds, when the
// caller fetched them (SelfGrantConditions), fill those in.
func WriteWhoAmIWith(out io.Writer, resp protocol.WhoAmIResponse, conds []protocol.GrantCondition, asJSON bool) error {
	operator := isZeroTaskID(resp.PrincipalTaskId)
	if asJSON {
		taskHex := ""
		if !operator {
			taskHex = hex.EncodeToString(resp.PrincipalTaskId.Id[:])
		}
		creatorHex := ""
		if !isZeroTaskID(resp.CreatorTaskId) {
			creatorHex = hex.EncodeToString(resp.CreatorTaskId.Id[:])
		}
		// Hand-built rather than encoding/json because the field ORDER is part
		// of what a reader greps; scope_by_cap is marshalled on its own so the
		// map still escapes correctly.
		byCap, err := json.Marshal(ResolvedScopeByCap(resp.Capabilities, resp.Scope, resp.Overrides))
		if err != nil {
			return err
		}
		condByCap, err := json.Marshal(ConditionsByCap(resp.Capabilities, resp.Overrides, conds))
		if err != nil {
			return err
		}
		overlap, err := json.Marshal(ActionOverlapNames(resp.ActionOverlap))
		if err != nil {
			return err
		}
		unbound, err := json.Marshal(AgentsUnboundNames(AgentsUnbound(resp.Capabilities, resp.Scope, resp.Overrides)))
		if err != nil {
			return err
		}
		// server_revision is the RAW value, empty string included: item 22's
		// rule (a machine surface reports the value, a human surface labels
		// it), so a script can compare it against a sha without parsing the
		// "unknown …" prose the text form prints.
		_, err = fmt.Fprintf(out,
			"{\"operator\":%t,\"principal_task_id\":%q,\"creator_task_id\":%q,\"capabilities\":%q,\"scope\":%q,\"scope_by_cap\":%s,\"conditions_by_cap\":%s,\"action_overlap\":%s,\"agents_unbound\":%s,\"delegate_caps\":%q,\"delegate_scope\":%q,\"spawn_depth\":%s,\"max_descendants\":%s,\"descendants\":%d,\"spawn_room\":%s,\"server_revision\":%q,\"server_dirty\":%t,\"server_order\":%s,\"principal_kind\":%q,\"surface\":%q,\"credential_expires_at\":%q,\"owner_id\":%q,\"owner\":%q}\n",
			operator, taskHex, creatorHex, CapsLabel(resp.Capabilities), ScopeLabel(resp.Scope), byCap, condByCap, overlap, unbound,
			CapsLabel(resp.DelegateCaps), ScopeLabel(resp.DelegateScope),
			limitJSONText(resp.SpawnDepth), limitJSONText(resp.MaxDescendants), resp.Descendants, limitJSONText(resp.SpawnRoom),
			string(resp.ServerRevision), resp.ServerDirty(), whoamiServerOrderJSON(resp), whoamiKindWord(resp), resp.Caller.Surface.Word(), whoamiCredentialExpiry(resp), taskIDHexOrEmpty(resp.Owner.Id[:]), string(resp.OwnerName))
		return err
	}
	caps := "caps=" + CapsLabel(resp.Capabilities)
	// Always printed, subtree included. whoami answers "what am I allowed to
	// do", and scope is half that answer — omitting it when it happens to be the
	// default leaves a caller unable to tell a subtree scope from a whoami that
	// does not report scope at all. The --json form always carried it.
	caps += "  scope=" + ScopeLabel(resp.Scope)
	if ov := OverridesLabel(resp.Overrides); ov != "" {
		caps += " +" + ov
	}
	if cl := ConditionsLabel(resp.Overrides, conds); cl != "" {
		caps += "  conditions=" + cl
	}
	if w := ActionOverlapLabel(resp.ActionOverlap); w != "" {
		caps += "  " + w
	}
	if w := AgentsUnboundLabel(AgentsUnbound(resp.Capabilities, resp.Scope, resp.Overrides)); w != "" {
		caps += "  " + w
	}
	// What this caller may hand to the tasks it spawns — the line to read
	// before promising a worker a bit.
	caps += "  delegate=" + CapsLabel(resp.DelegateCaps) + " delegate-scope=" + ScopeLabel(resp.DelegateScope)
	// The spawn limits and how many more tasks this caller may create now --
	// the number to check before promising to start workers.
	caps += "  spawn-depth=" + authority.LimitLabel(resp.SpawnDepth) + " max-descendants=" + authority.LimitLabel(resp.MaxDescendants) +
		" descendants=" + strconv.FormatUint(uint64(resp.Descendants), 10) + " room=" + authority.LimitLabel(resp.SpawnRoom)
	// The program this connection said it is: a credential's refusals are filed
	// as caps requests or not by it.
	caps += "  surface=" + orDash(resp.Caller.Surface.Word())
	if operator {
		_, err := fmt.Fprintf(out, "operator  %s\nserver=%s  commit=%s\n", caps, ServerRevisionLabel(resp), whoamiServerCommit(resp))
		return err
	}
	by := ""
	if !isZeroTaskID(resp.CreatorTaskId) {
		by = "  by=" + hex.EncodeToString(resp.CreatorTaskId.Id[:])[:8]
	}
	// The user this caller is, or belongs to.
	if u := WhoAmIUser(resp); u != "" {
		by += "  user=" + u
	}
	// A credential says so, with the time it ends: the one thing about its
	// authority that is not in the caps and scope. A user has no such time.
	if resp.Caller.Kind == protocol.CallerKind_Credential && resp.Owner != resp.PrincipalTaskId {
		by += "  kind=credential expires=" + whoamiCredentialExpiry(resp)
	}
	_, err := fmt.Fprintf(out, "task=%s%s  %s\nserver=%s  commit=%s\n",
		hex.EncodeToString(resp.PrincipalTaskId.Id[:]), by, caps, ServerRevisionLabel(resp), whoamiServerCommit(resp))
	return err
}

// whoamiCredentialExpiry is a credential principal's expiry as RFC3339, empty
// for any other principal.
func whoamiCredentialExpiry(resp protocol.WhoAmIResponse) string {
	if resp.Caller.Kind != protocol.CallerKind_Credential || resp.CredentialExpiresAt == 0 {
		return ""
	}
	return time.Unix(0, int64(resp.CredentialExpiresAt)).Format(time.RFC3339)
}

// WhoAmIUser is the name of the user the caller is or belongs to, its id8 when
// the server sent no name, "" for the operator's side.
func WhoAmIUser(resp protocol.WhoAmIResponse) string {
	if isZeroTaskID(resp.Owner) {
		return ""
	}
	if len(resp.OwnerName) > 0 {
		return taskNameText(resp.OwnerName)
	}
	return hex.EncodeToString(resp.Owner.Id[:4])
}

// whoamiKindWord is the principal's connection kind as its wire name, empty
// for the operator (no principal task).
func whoamiKindWord(resp protocol.WhoAmIResponse) string {
	if isZeroTaskID(resp.PrincipalTaskId) {
		return ""
	}
	return EnumWireName(resp.Caller.Kind.String())
}

// limitJSONText is LimitJSON written into hand-built JSON: the number or null.
func limitJSONText(l protocol.SpawnLimit) string {
	if !l.Limited() {
		return "null"
	}
	return strconv.FormatUint(uint64(l.Value()), 10)
}

// whoamiServerBuild is the response's server build as a listing's
// (ServerBuildIn), so whoami and `ls` render one build through one function.
func whoamiServerBuild(resp protocol.WhoAmIResponse) Build {
	var b protocol.RunnerBuild
	b.SetRevision(resp.ServerRevision)
	b.SetDirty(resp.ServerDirty())
	return Build{Reported: true, B: &b, Order: stampedOrder(resp.ServerOrder())}
}

// whoamiServerCommit is the server's place in the history, as the `ls` server
// line's commit= ("#3974", "#3975(off-trunk)", "unknown"). Never elided: a
// server from before the field and a build not stamped with it both read
// unknown.
func whoamiServerCommit(resp protocol.WhoAmIResponse) string {
	return whoamiServerBuild(resp).CommitToken()
}

// whoamiServerOrderJSON is server_order: `ls --json`'s server_build.order,
// null when the server reported none.
func whoamiServerOrderJSON(resp protocol.WhoAmIResponse) string {
	o := buildOrderOf(whoamiServerBuild(resp))
	if o == nil {
		return "null"
	}
	b, err := json.Marshal(o)
	if err != nil {
		return "null"
	}
	return string(b)
}
