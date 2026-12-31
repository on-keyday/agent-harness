package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// RegisteredForward is one port forward the server has registered: the control
// stream that ends it, its id, and, on the forwarded and direct routes, the
// connection to the runner its bytes cross. On splice that connection is nil
// and the bytes cross the client's connection to the server.
type RegisteredForward struct {
	ctrl  trsf.BidirectionalStream
	id    uint64
	plane *forwardPlane
}

// ID is the server-assigned id, as `forward ls` shows it.
func (r *RegisteredForward) ID() uint64 { return r.id }

// forwardPlane is a forward's own connection to the runner. It carries every
// tcp connection (one stream each) or every datagram of that one forward.
type forwardPlane struct {
	conn  *peer.Conn
	close func()
}

func (p *forwardPlane) ended() bool {
	select {
	case <-p.conn.Done():
		return true
	default:
		return false
	}
}

// forwardPlaneRefusalWait is how long a refused connection waits for the
// server's closed record, which carries the runner's reason (a port it could
// not bind). forwardPlaneEndWait is the same wait when a running one ends.
const (
	forwardPlaneRefusalWait = 2 * time.Second
	forwardPlaneEndWait     = 3 * time.Second
)

// openForwardPlane dials the runner for a registration that named a route
// other than splice. ctx bounds the dial only; the connection lives until
// close. The runner answers once its own end is up, so a nil error means the
// forward carries.
func (c *Client) openForwardPlane(ctx context.Context, id uint64, t dataPlaneTarget) (*forwardPlane, error) {
	life, end := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, end)
	pc, cancelDial, err := c.dialDataPlane(life, t)
	if err != nil {
		stop()
		end()
		return nil, err
	}
	forwardsOnPlanes.Store(id, true)
	p := &forwardPlane{conn: pc, close: func() { forwardsOnPlanes.Delete(id); pc.Close(); cancelDial(); end() }}
	if !stop() {
		p.close()
		return nil, ctx.Err()
	}
	pc.SetOnDatagram(func(kind appwire.AppKind, payload []byte) {
		var dg protocol.ForwardDatagram
		// One forward's connection carries no other forward's datagrams.
		if kind != appwire.AppKind_ForwardDatagram || dg.DecodeExact(payload) != nil || dg.ForwardId != id {
			return
		}
		c.deliverDatagram(&dg)
	})
	return p, nil
}

// hold ties the forward's own connection, when it has one, to the forward's
// lifetime: the connection closes when ctx ends, and the context returned ends
// when the connection does. A forward whose connection is gone carries
// nothing, and must not go on listening as if it did.
func (r *RegisteredForward) hold(ctx context.Context, logf func(string)) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	if r.plane == nil {
		return ctx, cancel
	}
	go func() {
		defer cancel()
		defer r.plane.close()
		select {
		case <-ctx.Done():
			return
		case <-r.plane.conn.Done():
		}
		// The runner tells the server why, and the control stream says it.
		select {
		case <-ctx.Done():
		case <-time.After(forwardPlaneEndWait):
			logf("forward stopped: its connection to the runner ended")
		}
	}()
	return ctx, cancel
}

// sender is where this forward's datagrams go.
func (r *RegisteredForward) sender(c *Client) datagramSender {
	if r.plane != nil {
		return r.plane.conn
	}
	return c.conn
}

// openConn opens the stream one tcp connection of a -L crosses.
func (r *RegisteredForward) openConn(ctx context.Context, c *Client, taskIDHex, host string, port int, onHost bool) (trsf.BidirectionalStream, error) {
	if r.plane == nil {
		return c.OpenPortForward(ctx, taskIDHex, host, port, onHost, r.id)
	}
	st := r.plane.conn.Transport().CreateBidirectionalStream()
	if st == nil {
		return nil, errors.New("forward: could not open a stream to the runner")
	}
	if err := protocol.WriteForwardStreamHead(st, r.id); err != nil {
		_ = st.CloseBoth()
		return nil, fmt.Errorf("forward: %w", err)
	}
	return st, nil
}

// serveRemoteConns answers a tcp -R's connections, which the runner opens as
// streams on the forward's own connection. Nothing to do on splice, where the
// control stream announces each one.
func (r *RegisteredForward) serveRemoteConns(ctx context.Context, sp RemoteForwardSpec, logf func(string)) {
	if r.plane == nil {
		return
	}
	for {
		st, err := r.plane.conn.Transport().AcceptBidirectionalStream(ctx)
		if err != nil {
			return
		}
		go func() {
			if err := protocol.ReadForwardStreamHead(st, r.id); err != nil {
				logf("remote-forward: " + err.Error())
				_ = st.CloseBoth()
				return
			}
			spliceRemoteConn(sp, st, logf)
		}()
	}
}

// closedDetail waits briefly for the closed record on a registration whose
// connection the runner refused, and returns the reason in it, "" for none.
func closedDetail(ctx context.Context, ctrl trsf.BidirectionalStream) string {
	ctx, cancel := context.WithTimeout(ctx, forwardPlaneRefusalWait)
	defer cancel()
	var buf []byte
	for {
		data, eof, err := ctrl.ReadDirectContext(ctx, 64*1024)
		var evs []protocol.PortForwardEvent
		evs, buf = parsePortForwardEvents(append(buf, data...))
		for _, ev := range evs {
			if ev.Kind == protocol.PortForwardEventKind_Closed {
				return string(ev.Closed().Detail)
			}
		}
		if eof || err != nil {
			return ""
		}
	}
}

// routeRefusedText says why a route was refused and which routes are left.
func routeRefusedText(d protocol.DataRoutes) string {
	s := "the requested --route cannot be taken for this task"
	if d.BySetting() {
		s = "the runner's file_and_forward_routes setting refuses the requested --route"
	}
	var ok []string
	for _, r := range []struct {
		route protocol.DataPlaneRoute
		ok    bool
	}{{protocol.DataPlaneRoute_Splice, d.SpliceOk()}, {protocol.DataPlaneRoute_Forwarded, d.ForwardedOk()}, {protocol.DataPlaneRoute_Direct, d.DirectOk()}} {
		if r.ok {
			ok = append(ok, "--route "+r.route.String())
		}
	}
	if len(ok) == 0 {
		return s + "; no other route can be taken either"
	}
	return s + "; usable instead: " + strings.Join(ok, ", ")
}
