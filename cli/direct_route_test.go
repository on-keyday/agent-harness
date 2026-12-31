package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/directpath"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A verb that names a route may send what --route direct sends around it, and
// no other verb may.
func TestDirectKindsFollowTheRouteKinds(t *testing.T) {
	extra := []protocol.TaskControlKind{protocol.TaskControlKind_PrepareDirect, protocol.TaskControlKind_DirectOutcome}
	for _, tc := range []struct {
		kind protocol.TaskControlKind
		want bool
	}{{protocol.TaskControlKind_OpenFileTransfer, true}, {protocol.TaskControlKind_ListFiles, true},
		{protocol.TaskControlKind_RegisterPortForward, true}, {protocol.TaskControlKind_RecordList, false}} {
		e := expectedKindsFrom(WithExpectedKinds(context.Background(), "v", []protocol.TaskControlKind{tc.kind}))
		for _, k := range extra {
			if got := e.check(k) == nil; got != tc.want {
				t.Errorf("a verb of %v may send %v: %v", tc.kind, k, got)
			}
		}
	}
}

// Every other route goes out as before: nothing is prepared, no socket opened.
func TestOnlyDirectPrepares(t *testing.T) {
	for _, route := range []protocol.DataPlaneRoute{protocol.DataPlaneRoute_Splice, protocol.DataPlaneRoute_Forwarded} {
		if a, err := (&Client{}).beginDirect(context.Background(), route, protocol.TaskID{}); a != nil || err != nil {
			t.Errorf("%v: %v %v", route, a, err)
		}
	}
	// And a request without an attempt ends without one.
	var none *directAttempt
	none.finish(errors.New("x"), 0)
	want := dataPlaneTarget{SlotID: 4}
	if got, err := none.directTarget(context.Background(), want, &protocol.DirectAnswer{}); err != nil || got.SlotID != 4 || got.endpoint != nil {
		t.Errorf("%+v %v", got, err)
	}
	a := &directAttempt{}
	if _, err := a.directTarget(context.Background(), want, &protocol.DirectAnswer{}); err == nil || !strings.Contains(err.Error(), "names no addresses") {
		t.Errorf("an answer without addresses: %v", err)
	}
	if directAttemptMax <= directpath.CheckFor || directAttemptMax.Seconds() >= 6 {
		t.Errorf("an attempt may last %v", directAttemptMax)
	}
}

// A forward has its id before a path is looked for, so one that finds none ends
// with an id and an error, and its process with it.
func TestOnlyAStandingForwardDoesNotWaitForItsOutcome(t *testing.T) {
	bad := errors.New("no path")
	for _, c := range []struct {
		err  error
		id   uint64
		want bool
	}{{nil, 0, true}, {bad, 0, true}, {bad, 7, true}, {nil, 7, false}} {
		if got := mayEndNow(c.err, c.id); got != c.want {
			t.Errorf("err %v, forward %d: %v", c.err, c.id, got)
		}
	}
}
