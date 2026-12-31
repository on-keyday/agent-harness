package cli

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"github.com/on-keyday/agent-harness/directpath"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// The client's part in the direct route
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md §2).

// directSocket is this process's udp socket for the direct route: an endpoint
// outlives the clients that use it, as every other one here does.
var directSocket = &directpath.Socket{Mode: objproto.EndpointModeClient}

const (
	// prepareTries and prepareTimeout: a server from before prepare_direct
	// does not answer it, and over udp an answer may be lost.
	prepareTries   = 2
	prepareTimeout = time.Second
	// directAttemptMax is how long after its start an attempt stops looking for
	// a path, so that a failure is told within 6 s.
	directAttemptMax = 5800 * time.Millisecond
	// outcomeTimeout bounds the wait for the server to take an outcome.
	outcomeTimeout = 500 * time.Millisecond
)

// directAttempt is one attempt of this client. It ends with finish.
type directAttempt struct {
	c       *Client
	id      [16]byte
	start   time.Time
	sock    *transport.UDPSocket
	release func()
	ours    protocol.PathEnd
	// theirs, path and found are set by find.
	theirs protocol.PathEnd
	path   directpath.Path
	found  bool
	checks *directpath.Checks
	// prepared is the server's answer.
	prepared protocol.PrepareDirectResponse
}

// errPrepareUnanswered: the server is from before prepare_direct.
var errPrepareUnanswered = errors.New("the server does not know prepare_direct (an older build)")

// prepareDirect asks for an attempt to the runner of a task, or to a runner,
// and finds out this end's addresses. A nil attempt with a nil error means
// that the server refused one; the answer says why. The duration is the round trip
// to the server, which waits for nobody before it answers.
func (c *Client) prepareDirect(ctx context.Context, body protocol.PrepareDirectRequest) (*directAttempt, *protocol.PrepareDirectResponse, time.Duration, error) {
	a := &directAttempt{c: c, start: time.Now()}
	var p *protocol.PrepareDirectResponse
	var rtt time.Duration
	for try := 0; p == nil; try++ {
		if try == prepareTries {
			return nil, nil, 0, errPrepareUnanswered
		}
		req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_PrepareDirect}}
		req.SetPrepareDirect(body)
		tctx, cancel := context.WithTimeout(ctx, prepareTimeout)
		asked := time.Now()
		resp, err := c.RoundTripTaskControl(tctx, req)
		cancel()
		rtt = time.Since(asked)
		switch {
		case ctx.Err() != nil:
			return nil, nil, 0, ctx.Err()
		case errors.Is(err, context.DeadlineExceeded):
			continue
		case err != nil:
			return nil, nil, 0, err
		}
		if p = resp.PrepareDirect(); p == nil {
			return nil, nil, 0, fmt.Errorf("direct route: unexpected response kind %v", resp.Kind)
		}
	}
	if p.Status != protocol.PrepareDirectStatus_Ok {
		return nil, p, rtt, nil
	}
	sock, release, err := directSocket.Acquire()
	if err != nil {
		return nil, p, rtt, fmt.Errorf("direct route: this end could not open a udp socket: %w", err)
	}
	server := c.conn.Connection().ConnectionID()
	a.id, a.sock, a.release, a.prepared = p.Attempt, sock, release, *p
	a.ours = directpath.Gather(ctx, sock, p.Observers, server.Addr, server.Transport == "udp")
	return a, p, rtt, nil
}

// beginDirect is prepareDirect for a request that names a route: nil when the
// request is to be sent without an offer, which a server or a runner from
// before offers, a browser, and every other route get.
func (c *Client) beginDirect(ctx context.Context, route protocol.DataPlaneRoute, task protocol.TaskID) (*directAttempt, error) {
	if route != protocol.DataPlaneRoute_Direct || runtime.GOOS == "js" {
		return nil, nil
	}
	a, _, _, err := c.prepareDirect(ctx, protocol.PrepareDirectRequest{TaskId: task})
	if errors.Is(err, errPrepareUnanswered) {
		return nil, nil
	}
	// A refused attempt too: the request itself says why, in its own words.
	return a, err
}

func (a *directAttempt) offer() protocol.DirectOffer {
	return protocol.DirectOffer{Attempt: a.id, End: a.ours}
}

// find checks the runner's addresses until one answers.
func (a *directAttempt) find(ctx context.Context, answer *protocol.DirectAnswer) error {
	a.theirs = answer.End
	fctx, cancel := context.WithDeadline(ctx, a.start.Add(directAttemptMax))
	defer cancel()
	a.checks = directpath.NewChecks(a.sock, answer.Token, answer.End, a.ours)
	a.path, a.found = a.checks.Find(fctx)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case !a.found:
		return fmt.Errorf("no path to the runner in %v: %s; --route forwarded goes through the server, which cannot read it",
			time.Since(a.start).Round(100*time.Millisecond), directpath.Explain(a.ours, a.theirs))
	}
	return nil
}

// mayEndNow: the process may end right after a transfer or a failure, so the
// server is to have the outcome first. A forward that stands goes on to serve.
func mayEndNow(err error, forwardID uint64) bool { return err != nil || forwardID == 0 }

// finish gives the socket back and tells the server what became of the
// attempt: a listing shows it. err is that of the request it was for.
func (a *directAttempt) finish(err error, forwardID uint64) {
	if a == nil {
		return
	}
	a.release()
	if a.checks == nil || errors.Is(err, context.Canceled) || !a.found && errors.Is(err, context.DeadlineExceeded) {
		return // nothing was tried, or it was given up
	}
	o := protocol.DirectOutcome{Result: protocol.DirectResult_Ok, Ours: uint8(len(a.ours.Usable())), Theirs: uint8(len(a.theirs.Usable()))}
	switch {
	case !a.found:
		o.Result = protocol.DirectResult_NoPath
	case err != nil:
		o.Result = protocol.DirectResult_Failed
	}
	if a.found {
		o.Kind, o.RttUs = a.path.Kind, uint32(min(a.path.RTT.Microseconds(), 1<<32-1))
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_DirectOutcome}}
	req.SetDirectOutcome(protocol.DirectOutcomeRequest{Attempt: a.id, Outcome: o, ForwardId: forwardID})
	taken := make(chan struct{})
	go func() {
		defer close(taken)
		ctx, cancel := context.WithTimeout(context.Background(), outcomeTimeout)
		defer cancel()
		a.c.RoundTripTaskControl(ctx, req) //nolint:errcheck // only a listing is the poorer
	}()
	if mayEndNow(err, forwardID) {
		<-taken
	}
}

// target completes t with the path found.
func (a *directAttempt) target(t dataPlaneTarget) dataPlaneTarget {
	t.endpoint, t.addr = a.sock, a.path.Addr
	return t
}

// directTarget is what a request that went out with a's offer (nil: without
// one) dials, once the server answered it.
func (a *directAttempt) directTarget(ctx context.Context, t dataPlaneTarget, answer *protocol.DirectAnswer) (dataPlaneTarget, error) {
	if a == nil {
		return t, nil
	}
	if answer.IsZero() {
		return t, errors.New("direct route: the server's answer names no addresses of the runner")
	}
	if err := a.find(ctx, answer); err != nil {
		return t, err
	}
	return a.target(t), nil
}
