package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// parseNotifyLevel maps the CLI --level string to a NotifyLevel; empty → info.
func parseNotifyLevel(s string) (protocol.NotifyLevel, error) {
	switch s {
	case "", "info":
		return protocol.NotifyLevel_Info, nil
	case "warn":
		return protocol.NotifyLevel_Warn, nil
	case "error":
		return protocol.NotifyLevel_Error, nil
	default:
		return 0, fmt.Errorf("invalid --level %q (want info|warn|error)", s)
	}
}

// notifyBody is the encoded NotifyBody for title and text, refused when either
// is past its limit (spec 2026-12-01-notify-long-text-design.md, L2): the
// notification is never cut, and nothing is sent.
func notifyBody(title, text string) ([]byte, error) {
	switch st, field, n := protocol.CheckNotifyBody([]byte(title), []byte(text)); st {
	case protocol.NotifyStatus_Accepted:
	case protocol.NotifyStatus_TooLong:
		limit := protocol.NotifyTextMax
		if field == "title" {
			limit = protocol.NotifyTitleMax
		}
		return nil, fmt.Errorf("notify: %s is %d characters; the limit is %d", field, n, limit)
	default:
		return nil, fmt.Errorf("notify: %s is not valid UTF-8", field)
	}
	var b protocol.NotifyBody
	b.SetTitle([]byte(title))
	b.SetText([]byte(text))
	return b.EncodeCopy(nil)
}

// notifySend sends a request whose body rides a payload stream:
// (*Client).TaskControlWithPayload, or a test's fake.
type notifySend func(ctx context.Context, build func(streamID uint64) (*protocol.TaskControlRequest, error), payload []byte) (TaskControlResult, error)

// sendNotify checks and sends one notification. The request names the level
// and the body's stream and nothing else: the server derives the sender from
// the connection's principal.
func sendNotify(ctx context.Context, send notifySend, level, title, text string, stderr io.Writer) error {
	lvl, err := parseNotifyLevel(level)
	if err != nil {
		return err
	}
	payload, err := notifyBody(title, text)
	if err != nil {
		return err
	}
	r, err := send(ctx, func(streamID uint64) (*protocol.TaskControlRequest, error) {
		tcr := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Notify}}
		tcr.SetNotify(protocol.NotifyRequest{Level: lvl, PayloadStreamId: streamID})
		return tcr, nil
	}, payload)
	if err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	if r.Err != nil {
		return r.Err
	}
	resp := r.Resp
	if resp == nil || resp.Kind != protocol.TaskControlKind_Notify {
		return fmt.Errorf("notify: unexpected response")
	}
	out := resp.Notify()
	if out == nil {
		return fmt.Errorf("nil notify response")
	}
	switch out.Status {
	case protocol.NotifyStatus_NoHook:
		fmt.Fprintln(stderr, "notify: server has no --notify-hook configured (recorded live-only, no external delivery)")
	case protocol.NotifyStatus_SpawnFailed:
		return fmt.Errorf("notify: server failed to spawn the configured hook")
	case protocol.NotifyStatus_TooLong:
		return fmt.Errorf("notify: refused: the title or text is past its limit (title %d, text %d characters)", protocol.NotifyTitleMax, protocol.NotifyTextMax)
	case protocol.NotifyStatus_BadBody:
		return fmt.Errorf("notify: refused: the server could not read the body")
	}
	return nil
}

// Notify sends a notification over an existing *Client. Long-lived consumers
// (TUI/WebUI) call this on their persistent client. level is "info|warn|error".
// Its notes (truncated, no hook) go to os.Stderr; NotifyTo names the writer.
func (c *Client) Notify(ctx context.Context, level, title, text string) error {
	return c.NotifyTo(ctx, level, title, text, os.Stderr)
}

// NotifyTo is Notify with its notes written to stderr -- in the MCP server,
// the tool result (spec D20).
func (c *Client) NotifyTo(ctx context.Context, level, title, text string, stderr io.Writer) error {
	return sendNotify(ctx, c.TaskControlWithPayload, level, title, text, stderr)
}

// Notify (package-level) opens a fresh Client per call — for short-lived
// harness-cli. Long-lived consumers should hold a *Client and call the method.
func Notify(ctx context.Context, peerCID objproto.ConnectionID, level, title, text string, stderr io.Writer) error {
	c, err := Dial(ctx, peerCID, protocol.ClientKind_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.NotifyTo(ctx, level, title, text, stderr)
}
