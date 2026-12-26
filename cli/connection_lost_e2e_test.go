package cli_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The server stopping under a long poll ends the poll with ErrConnectionLost.
// The poll is await-progress with the reply sink on a task that has never
// reported progress, so the server holds the answer; the watcher showing up
// in `await ls` from a second connection proves the request is waiting there
// before the server is stopped.
func TestServerStopEndsALongPollWithConnectionLost(t *testing.T) {
	e, peerCID := startOperatorServerE2E(t)
	taskID := e.Tasks().Create("repo", "", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli), protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	waiter, err := cli.Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer waiter.Close()
	observer, err := cli.Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()

	done := make(chan error, 1)
	go func() {
		_, err := waiter.AwaitProgress(ctx, taskID, 0, protocol.AwaitSink_Reply, "")
		done <- err
	}()

	for armed := false; !armed; {
		ws, err := observer.AwaitIdleListWith(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		armed = len(ws) == 1
		if !armed {
			select {
			case err := <-done:
				t.Fatalf("the poll returned before the server was stopped: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}

	e.cancel()

	select {
	case err := <-done:
		if !errors.Is(err, cli.ErrConnectionLost) {
			t.Fatalf("the poll ended with %v, want ErrConnectionLost", err)
		}
		if got := cli.AwaitConnectionLost(err, protocol.AwaitSink_Reply, "await-progress ls").Error(); got == err.Error() {
			t.Errorf("the await verbs' error does not say the watcher ended: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("the poll was still waiting after the server stopped: the pre-fix hang")
	}
}
