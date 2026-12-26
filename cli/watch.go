package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// Watch subscribes to tasks.status and runners.status topics and prints a
// human-readable line to out for each event. Returns when ctx is cancelled or a stream fails.
//
// Method form: callable on an existing *Client without re-dialing. Long-lived
// consumers (tui, wasm) should use this directly.
//
// Each JOIN carries a unique request_id (managed by pubsub.Client); the
// broker echoes it back in the PubSubResponse along with the StreamId of the
// stream it created. Both subscribers are correlated independently, so
// concurrent JOIN ordering on the wire does not affect which goroutine reads
// which stream.
func (c *Client) Watch(ctx context.Context, out io.Writer) error {
	tasksTopic := topics.TasksStatus()
	runnersTopic := topics.RunnersStatus()

	tasksStream, err := c.Peer().JoinAndGetStream(ctx, "watch", tasksTopic)
	if err != nil {
		return fmt.Errorf("join %s: %w", tasksTopic, err)
	}
	runnersStream, err := c.Peer().JoinAndGetStream(ctx, "watch", runnersTopic)
	if err != nil {
		return fmt.Errorf("join %s: %w", runnersTopic, err)
	}

	// issues.status is joined best effort: a principal that may not read the
	// issue list (or a server that predates it) must still get its task and
	// runner events, so a refused join only means no `issue ...` lines.
	issuesTopic := topics.IssuesStatus()
	issuesStream, issuesErr := c.Peer().JoinAndGetStream(ctx, "watch", issuesTopic)
	if issuesErr != nil {
		slog.Debug("watch: not following issues.status", "err", issuesErr)
	}

	// caps_requests.status, likewise best effort: `caps-request ...` lines
	// are what an open caps-request list, and its pending count, re-read on.
	capsTopic := topics.CapsRequestsStatus()
	capsStream, capsErr := c.Peer().JoinAndGetStream(ctx, "watch", capsTopic)
	if capsErr != nil {
		slog.Debug("watch: not following caps_requests.status", "err", capsErr)
	}

	var mu sync.Mutex

	// consumeTasks reads a stream carrying TaskStatusEvent messages.
	consumeTasks := func(st trsf.BidirectionalStream) error {
		return readFrames(st, tasksTopic, func(p []byte) {
			ev := &protocol.TaskStatusEvent{}
			if _, err := ev.Decode(p); err != nil {
				slog.Warn("decode task event", "err", err)
				return
			}
			mu.Lock()
			fmt.Fprintln(out, taskEventLine(ev))
			mu.Unlock()
		})
	}

	// consumeRunners reads a stream carrying RunnerStatusEvent messages.
	consumeRunners := func(st trsf.BidirectionalStream) error {
		return readFrames(st, runnersTopic, func(p []byte) {
			ev := &protocol.RunnerStatusEvent{}
			if _, err := ev.Decode(p); err != nil {
				slog.Warn("decode runner event", "err", err)
				return
			}
			mu.Lock()
			fmt.Fprintf(out, "runner kind=%s status=%s ts=%d\n", ev.Kind, ev.RunnerStatus, ev.Ts)
			mu.Unlock()
		})
	}

	readers := []func() error{
		func() error { return consumeTasks(tasksStream) },
		func() error { return consumeRunners(runnersStream) },
	}
	if issuesErr == nil {
		// One `issue <id8> kind=<kind> state=<state>` line per event: what an
		// open issue list re-reads on. A failing issue stream ends only itself.
		readers = append(readers, func() error {
			_ = readFrames(issuesStream, issuesTopic, func(p []byte) {
				ev := &protocol.IssueStatusEvent{}
				if _, err := ev.Decode(p); err != nil {
					slog.Warn("decode issue event", "err", err)
					return
				}
				mu.Lock()
				fmt.Fprintln(out, issueEventLine(ev))
				mu.Unlock()
			})
			return nil
		})
	}
	if capsErr == nil {
		readers = append(readers, func() error {
			_ = readFrames(capsStream, capsTopic, func(p []byte) {
				ev := &protocol.CapsRequestStatusEvent{}
				if _, err := ev.Decode(p); err != nil {
					slog.Warn("decode caps request event", "err", err)
					return
				}
				mu.Lock()
				fmt.Fprintln(out, capsRequestEventLine(ev))
				mu.Unlock()
			})
			return nil
		})
	}
	return watchFrames(ctx, readers...)
}

// capsRequestEventLine is one `watch` line for a caps-request event: the
// task's id8 and its pending count after the change, 0 included.
func capsRequestEventLine(ev *protocol.CapsRequestStatusEvent) string {
	return fmt.Sprintf("caps-request %x kind=%s pending=%d ts=%d", ev.TaskId.Id[:4], ev.Kind, ev.Pending, ev.Ts)
}

// issueEventLine is one `watch` line for an issue event.
func issueEventLine(ev *protocol.IssueStatusEvent) string {
	return fmt.Sprintf("issue %x kind=%s state=%s ts=%d", ev.IssueId.Id[:4], ev.Kind, IssueStateWord(ev.IssueState, ev.CloseReason), ev.Ts)
}

// Watch (package-level) is a thin wrapper that opens a fresh Client per call.
// Suitable for short-lived CLI processes (harness-cli). Long-lived consumers
// should hold a *Client and call (*Client).Watch instead.
func Watch(ctx context.Context, peerCID objproto.ConnectionID, out io.Writer) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Watch(ctx, out)
}

// taskEventLine is one `watch` line for a task event. A task bound to a
// schedule names it (schedule=<id8>, as `ls` does), which is what a
// task_schedule event (a binding change) carries.
func taskEventLine(ev *protocol.TaskStatusEvent) string {
	line := fmt.Sprintf("task %x kind=%s status=%s ts=%d exit=%d",
		ev.TaskId.Id[:6], ev.Kind, ev.TaskStatus, ev.Ts, ev.ExitCode)
	if ev.SchedulePresent() {
		if id := ev.ScheduleId(); id != nil {
			line += fmt.Sprintf(" schedule=%x", id.Id[:4])
		}
	}
	if ev.IssuePresent() {
		if id := ev.IssueId(); id != nil {
			line += fmt.Sprintf(" issue=%x", id.Id[:4])
		}
	}
	return line
}
