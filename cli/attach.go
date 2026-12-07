package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// ErrAttachNotFound / ErrAttachTerminal mark AttachSession failures that can
// never succeed on retry: the task is gone (pruned/unknown) or has already
// finished. A monitoring caller that reattaches on drop (the TUI grid) uses
// IsAttachPermanent to stop retrying these, while treating every other error
// (runner briefly unreachable, wire hiccup, a fell-behind observer dropped by
// the server) as transient and worth another attach.
var (
	ErrAttachNotFound = errors.New("attach: task not found")
	ErrAttachTerminal = errors.New("attach: task already finished")
)

// Replay is what an attach asks the server to send ahead of live output: the
// AttachSessionRequest's replay and replay_limit, as one value so no call site
// can set one without the other.
type Replay struct {
	Mode  protocol.AttachReplay
	Limit uint32 // bytes of history at most; 0 = the whole ring
}

// FullReplay is the whole ring, then the screen: what an attach asked for
// before the low-bandwidth setting existed.
var FullReplay = Replay{Mode: protocol.AttachReplay_Ring}

// GridPaneReplayLimit caps a grid pane's replay — a pane shows a small crop,
// not the full ~1 MiB ring. The single preview passes 0 (uncapped): it is a
// full-size terminal, and the scrollback is the point.
//
// It is also the bound a low-bandwidth attach sends with AttachReplay_Screen:
// a session with no screen (the event-stream kind) gets that much history
// instead, so its chat does not open empty.
const GridPaneReplayLimit = 128 * 1024

// ReplayFor is the replay an attach asks for. limit is the call site's own cap
// (0 for a full terminal, GridPaneReplayLimit for a pane); lowBandwidth — the
// client's setting — overrides it with the screen alone.
func ReplayFor(lowBandwidth bool, limit uint32) Replay {
	if lowBandwidth {
		return Replay{Mode: protocol.AttachReplay_Screen, Limit: GridPaneReplayLimit}
	}
	return Replay{Mode: protocol.AttachReplay_Ring, Limit: limit}
}

// IsAttachPermanent reports whether an AttachSession error will never succeed on
// retry, so a reattaching caller should give up rather than back off and try
// again.
func IsAttachPermanent(err error) bool {
	return errors.Is(err, ErrAttachNotFound) || errors.Is(err, ErrAttachTerminal)
}

// attachSessionRPC performs the AttachSession RPC round-trip and returns the
// raw bidirectional stream plus the server's full response — replayBytes and,
// since the kind field landed, the task's TaskKind, which is what tells a
// caller whether the stream carries terminal bytes or neutral NDJSON.
// It is shared between native (cli/attach_native.go) and WASM
// (cli/attach_js.go) callers; neither syscall nor exec dependencies are
// introduced here.
// r is what the server replays ahead of live output; see Replay.
func (c *Client) attachSessionRPC(ctx context.Context, taskIDHex string, mode protocol.AttachMode, r Replay) (trsf.BidirectionalStream, *protocol.AttachSessionResponse, error) {
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return nil, nil, fmt.Errorf("AttachSession: parse task id: %w", err)
	}

	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_AttachSession}}
	req.SetAttach(protocol.AttachSessionRequest{TaskId: tid, Mode: mode, ReplayLimit: r.Limit, Replay: r.Mode})

	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if resp.Kind != protocol.TaskControlKind_AttachSession {
		return nil, nil, fmt.Errorf("expected AttachSession response, got kind=%v", resp.Kind)
	}
	ar := resp.Attach()
	if ar == nil {
		return nil, nil, fmt.Errorf("AttachSession response variant missing")
	}
	if err := attachStatusError(taskIDHex, ar.Status); err != nil {
		return nil, nil, err
	}

	st := peer.WaitForBidirectionalStream(ctx, c.Transport(), trsf.StreamID(ar.StreamId))
	if st == nil {
		return nil, ar, fmt.Errorf("exec stream %d not visible after AttachSession", ar.StreamId)
	}
	return st, ar, nil
}

// ErrAttachWrongKind marks an attach that succeeded at the RPC level but
// targets a task whose data plane the caller cannot interpret — a PTY verb
// pointed at an event-stream task or vice versa. The stream is already closed
// when this is returned; the caller only reports it.
var ErrAttachWrongKind = errors.New("attach: wrong session kind for this verb")

// attachStatusError converts a non-Ok AttachSessionStatus into a Go error.
// Returns nil for AttachSessionStatus_Ok.
func attachStatusError(taskID string, status protocol.AttachSessionStatus) error {
	switch status {
	case protocol.AttachSessionStatus_Ok:
		return nil
	case protocol.AttachSessionStatus_NotFound:
		return fmt.Errorf("attach not_found: task %q not found (pruned, or wrong id?): %w", taskID, ErrAttachNotFound)
	case protocol.AttachSessionStatus_NotInteractive:
		return fmt.Errorf("attach not_interactive: task %q is not an interactive session", taskID)
	case protocol.AttachSessionStatus_AlreadyTerminal:
		return fmt.Errorf("attach already_terminal: task %q has already finished: %w", taskID, ErrAttachTerminal)
	case protocol.AttachSessionStatus_RunnerUnreachable:
		return fmt.Errorf("attach runner_unreachable: the runner hosting task %q is not connected", taskID)
	case protocol.AttachSessionStatus_InternalError:
		return fmt.Errorf("attach internal_error: server error while attaching to task %q", taskID)
	default:
		return fmt.Errorf("attach error (status=%d) for task %q", status, taskID)
	}
}
