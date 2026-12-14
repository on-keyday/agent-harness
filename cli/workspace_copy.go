package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The server-kept workspace copies
// (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md): the
// wire half. What a push or pull does with the local .harness/config is
// cli/workspace's (Push, Pull), which both the CLI and the TUI call.

// WorkspaceCopyRow is one server copy, decoded.
type WorkspaceCopyRow struct {
	Name      string    `json:"name"`
	Rev       uint64    `json:"rev"`
	TaskCount int       `json:"task_count"`
	UpdatedAt time.Time `json:"updated_at"`
	// UpdatedBy is the task that last pushed or renamed it, "" = the operator.
	UpdatedBy string `json:"updated_by,omitempty"`
}

// WorkspaceCopyRowOf decodes a wire row.
func WorkspaceCopyRowOf(r protocol.WorkspaceRow) WorkspaceCopyRow {
	out := WorkspaceCopyRow{Name: string(r.Name), Rev: r.Rev, TaskCount: int(r.TaskCount), UpdatedAt: time.Unix(0, int64(r.UpdatedAt))}
	if r.UpdatedBy != (protocol.TaskID{}) {
		out.UpdatedBy = hex.EncodeToString(r.UpdatedBy.Id[:])
	}
	return out
}

// Who is how a row names its writer: `operator`, or the task's short id.
func (r WorkspaceCopyRow) Who() string {
	if r.UpdatedBy == "" {
		return "operator"
	}
	return "task " + shortID(r.UpdatedBy)
}

// Summary is the row as a refusal or a listing names it:
// `rev 11, 4 task(s), updated 2026-12-14 10:02 (5m ago) by operator`.
func (r WorkspaceCopyRow) Summary(now time.Time) string {
	return fmt.Sprintf("rev %d, %d task(s), updated %s by %s", r.Rev, r.TaskCount, WhenAgo(r.UpdatedAt, now), r.Who())
}

// WhenAgo renders an instant as local time plus its age.
func WhenAgo(t, now time.Time) string {
	return fmt.Sprintf("%s (%s ago)", t.Local().Format("2006-01-02 15:04"), now.Sub(t).Round(time.Second))
}

// ErrWorkspaceRevMismatch is a refused push: the server's copy is not the one
// the client last pulled or pushed. Cur is that copy, nil when the server
// keeps none under the name.
type ErrWorkspaceRevMismatch struct{ Cur *WorkspaceCopyRow }

func (e *ErrWorkspaceRevMismatch) Error() string { return "the server copy changed" }

// ErrWorkspaceExists is a refused server rename: Cur holds the name.
type ErrWorkspaceExists struct{ Cur WorkspaceCopyRow }

func (e *ErrWorkspaceExists) Error() string {
	return fmt.Sprintf("the server already keeps a workspace named %q", e.Cur.Name)
}

var workspaceStatusGloss = map[protocol.WorkspaceStatus]string{
	protocol.WorkspaceStatus_NoSuchWorkspace: "the server keeps no workspace by that name (`workspace ls --server`)",
	protocol.WorkspaceStatus_BadText:         "the server refused the text",
	protocol.WorkspaceStatus_TooLong:         fmt.Sprintf("the text is over %d bytes", protocol.WorkspaceTextMax),
	protocol.WorkspaceStatus_TooMany:         fmt.Sprintf("the server keeps %d workspaces already: `workspace rm --server` one", protocol.WorkspaceCopiesMax),
	protocol.WorkspaceStatus_InternalError:   "the server failed; see its log",
}

func workspaceResponseOf(resp *protocol.TaskControlResponse) *protocol.WorkspaceResponse {
	switch resp.Kind {
	case protocol.TaskControlKind_WorkspacePush:
		return resp.WorkspacePush()
	case protocol.TaskControlKind_WorkspacePull:
		return resp.WorkspacePull()
	case protocol.TaskControlKind_WorkspaceList:
		return resp.WorkspaceList()
	case protocol.TaskControlKind_WorkspaceRm:
		return resp.WorkspaceRm()
	case protocol.TaskControlKind_WorkspaceRename:
		return resp.WorkspaceRename()
	}
	return nil
}

// workspaceAnswer checks the response's kind and turns a refusal into an
// error; the two refusals a caller acts on come back typed.
func workspaceAnswer(verbName string, kind protocol.TaskControlKind, resp *protocol.TaskControlResponse) (*protocol.WorkspaceResponse, error) {
	if resp.Kind != kind {
		return nil, fmt.Errorf("workspace %s: unexpected response kind %v", verbName, resp.Kind)
	}
	r := workspaceResponseOf(resp)
	if r == nil {
		return nil, fmt.Errorf("workspace %s: empty response", verbName)
	}
	var row *WorkspaceCopyRow
	if r.RowPresent() && r.Row() != nil {
		rr := WorkspaceCopyRowOf(*r.Row())
		row = &rr
	}
	switch r.Status {
	case protocol.WorkspaceStatus_Ok:
		return r, nil
	case protocol.WorkspaceStatus_RevMismatch:
		return nil, &ErrWorkspaceRevMismatch{Cur: row}
	case protocol.WorkspaceStatus_Exists:
		if row != nil {
			return nil, &ErrWorkspaceExists{Cur: *row}
		}
	}
	what := EnumWireName(r.Status.String())
	switch {
	case len(r.Message) > 0:
		what += ": " + string(r.Message)
	case workspaceStatusGloss[r.Status] != "":
		what += ": " + workspaceStatusGloss[r.Status]
	}
	return nil, fmt.Errorf("workspace %s: %s", verbName, what)
}

func workspaceNameReq(name string) protocol.WorkspaceNameRequest {
	var r protocol.WorkspaceNameRequest
	r.SetName([]byte(name))
	return r
}

// WorkspacePush stores text as the server copy of name. expected is the rev
// the caller last pulled or pushed (0 = never); force skips that check. It
// answers the stored copy's row.
func (c *Client) WorkspacePush(ctx context.Context, name, text string, expected uint64, force bool) (WorkspaceCopyRow, error) {
	var t protocol.WorkspaceText
	t.SetText([]byte(text))
	enc, err := t.EncodeCopy(nil)
	if err != nil {
		return WorkspaceCopyRow{}, fmt.Errorf("workspace push: %w", err)
	}
	var sent *protocol.TaskControlRequest
	res, err := c.TaskControlWithPayloads(ctx, func(ids []uint64) (*protocol.TaskControlRequest, error) {
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_WorkspacePush}}
		body := protocol.WorkspacePushRequest{ExpectedRev: expected, BodyStreamId: ids[0]}
		body.SetForce(force)
		body.SetName([]byte(name))
		req.SetWorkspacePush(body)
		sent = req
		return req, nil
	}, [][]byte{enc})
	if err != nil {
		return WorkspaceCopyRow{}, err
	}
	if res.Err != nil {
		return WorkspaceCopyRow{}, res.Err
	}
	r, err := workspaceAnswer("push", sent.Header.Kind, res.Resp)
	if err != nil {
		return WorkspaceCopyRow{}, err
	}
	return WorkspaceCopyRowOf(*r.Row()), nil
}

// WorkspacePull returns the server copy of name: its row and its text.
func (c *Client) WorkspacePull(ctx context.Context, name string) (WorkspaceCopyRow, string, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_WorkspacePull}}
	req.SetWorkspacePull(workspaceNameReq(name))
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return WorkspaceCopyRow{}, "", err
	}
	r, err := workspaceAnswer("pull", req.Header.Kind, resp)
	if err != nil {
		return WorkspaceCopyRow{}, "", err
	}
	var body protocol.WorkspacePullBody
	if err := ReadResponseBody(ctx, c.Transport(), r.StreamId, &body); err != nil {
		return WorkspaceCopyRow{}, "", fmt.Errorf("workspace pull: %w", err)
	}
	return WorkspaceCopyRowOf(body.Row), string(body.Text.Text), nil
}

// WorkspaceList returns every server copy's row, by name.
func (c *Client) WorkspaceList(ctx context.Context) ([]WorkspaceCopyRow, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_WorkspaceList}}
	req.SetWorkspaceList(protocol.WorkspaceListRequest{})
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	r, err := workspaceAnswer("ls --server", req.Header.Kind, resp)
	if err != nil {
		return nil, err
	}
	var body protocol.WorkspaceListBody
	if err := ReadResponseBody(ctx, c.Transport(), r.StreamId, &body); err != nil {
		return nil, fmt.Errorf("workspace ls --server: %w", err)
	}
	out := make([]WorkspaceCopyRow, 0, len(body.Rows))
	for _, row := range body.Rows {
		out = append(out, WorkspaceCopyRowOf(row))
	}
	return out, nil
}

// WorkspaceRm removes the server copy of name and returns what was removed.
func (c *Client) WorkspaceRm(ctx context.Context, name string) (WorkspaceCopyRow, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_WorkspaceRm}}
	req.SetWorkspaceRm(workspaceNameReq(name))
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return WorkspaceCopyRow{}, err
	}
	r, err := workspaceAnswer("rm --server", req.Header.Kind, resp)
	if err != nil {
		return WorkspaceCopyRow{}, err
	}
	return WorkspaceCopyRowOf(*r.Row()), nil
}

// WorkspaceRename renames the server copy from -> to and returns it renamed.
func (c *Client) WorkspaceRename(ctx context.Context, from, to string) (WorkspaceCopyRow, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_WorkspaceRename}}
	var body protocol.WorkspaceRenameRequest
	body.SetName([]byte(from))
	body.SetNewName([]byte(to))
	req.SetWorkspaceRename(body)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return WorkspaceCopyRow{}, err
	}
	r, err := workspaceAnswer("rename --server", req.Header.Kind, resp)
	if err != nil {
		return WorkspaceCopyRow{}, err
	}
	return WorkspaceCopyRowOf(*r.Row()), nil
}
