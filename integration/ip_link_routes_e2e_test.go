//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

type linkRun struct {
	id             uint64
	client, runner *chanTun
	done           chan error
	stop           context.CancelFunc
}

// link starts an ip link from c on route and checks that a full-size packet
// crosses it unchanged each way.
func (r *routeRig) link(t *testing.T, c *cli.Client, tuns *tunFactory, route protocol.DataPlaneRoute) linkRun {
	t.Helper()
	cfg, err := cli.ParseIPLink("10.200.0.1/30", "10.200.0.2")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(r.ctx)
	t.Cleanup(stop)
	mine, ids := &tunFactory{}, make(chan uint64, 1)
	l := linkRun{done: make(chan error, 1), stop: stop}
	go func() {
		l.done <- cli.RunIPLink(ctx, c, r.taskID, cfg, func(s string) { t.Log(s) },
			cli.IPLinkOptions{Open: mine.open, Route: route, OnRegistered: func(id uint64) { ids <- id }})
	}()
	select {
	case l.id = <-ids:
	case err := <-l.done:
		t.Fatalf("link on %v: %v", route, err)
	case <-time.After(30 * time.Second):
		t.Fatalf("link on %v: not registered", route)
	}
	l.client, l.runner = mine.last(), tuns.last()
	full := bytes.Repeat([]byte{0x45}, protocol.IpLinkBaseMTU)
	// OnRegistered comes before the client's pump takes packets in.
	waitUntil(t, "a full packet each way on "+route.String(), func() bool {
		return crosses(l.client, l.runner, full) && crosses(l.runner, l.client, full)
	})
	for _, d := range []*chanTun{l.client, l.runner} {
		waitUntil(t, "both devices to follow the path on "+route.String(), func() bool { return d.mtu.Load() > protocol.IpLinkBaseMTU })
	}
	return l
}

func crosses(from, to *chanTun, pkt []byte) bool {
	from.in <- pkt
	select {
	case got := <-to.out:
		return bytes.Equal(got, pkt)
	case <-time.After(2 * time.Second):
		return false
	}
}

// gone waits for the link to end at both ends.
func (l linkRun) gone(t *testing.T, why string) error {
	t.Helper()
	var err error
	select {
	case err = <-l.done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: RunIPLink goes on", why)
	}
	waitUntil(t, why+": both devices closed", func() bool { return l.client.closed() && l.runner.closed() })
	return err
}

// An ip link on the routes the server does not read, for every pair of
// transports that has them: a full MTU 1100 packet crosses, the listing and the
// tap say what they say of the other forwards, and whatever ends the forward
// takes the device away at both ends. The kernel's tun is faked, as in
// TestIPLinkE2E.
func TestIPLinkRoutesE2E(t *testing.T) {
	tuns := &tunFactory{}
	r := newRouteRig(t, func(cfg *runner.Config, _ objproto.ConnectionID) { cfg.TunOpener = tuns.open })
	waitUntil(t, "the runner's configuration", func() bool {
		s, err := r.c.Snapshot(r.ctx)
		return err == nil && len(s.Runners) == 1 && s.Runners[0].DataRoutesKnown()
	})
	forwarded, direct := protocol.DataPlaneRoute_Forwarded, protocol.DataPlaneRoute_Direct
	set := func(p protocol.DataRoutePolicy) { r.state.Store(runner.RootsConfig{Roots: r.roots, DataRoutes: p}) }

	for _, route := range []protocol.DataPlaneRoute{forwarded, direct} {
		t.Run(route.String(), func(t *testing.T) {
			l := r.link(t, r.c, tuns, route)
			rows := r.rows(t)
			if len(rows) != 1 || rows[0].Route != route || !strings.Contains(cli.PortForwardTrafficLine(&rows[0]), "traffic=unknown") {
				t.Fatalf("rows = %+v", rows)
			}
			if _, err := r.c.OpenForwardTap(r.ctx, l.id, cli.ForwardTapOpts{}); err == nil || !strings.Contains(err.Error(), "does not see its bytes") {
				t.Errorf("tap = %v, want a refusal that says why", err)
			}
			if err := r.c.KillPortForwardWith(r.ctx, l.id); err != nil {
				t.Fatal(err)
			}
			var closed *cli.ForwardClosedError
			if err := l.gone(t, "a kill"); !errors.As(err, &closed) || closed.Reason != protocol.PortForwardCloseReason_Killed {
				t.Errorf("RunIPLink after a kill = %v", err)
			}

			l = r.link(t, r.c, tuns, route)
			l.stop()
			if err := l.gone(t, "the client's stop"); err != nil {
				t.Errorf("RunIPLink after its own stop = %v", err)
			}

			// What a revoked right comes to: the client's connection to the
			// server ends. The packets never crossed it.
			c, err := cli.Dial(r.ctx, r.udp, protocol.ClientSurface_Cli)
			if err != nil {
				t.Fatal(err)
			}
			l = r.link(t, c, tuns, route)
			c.Close()
			_ = l.gone(t, "the client's server connection ending")

			tuns.mu.Lock()
			tuns.err = syscall.EPERM
			tuns.mu.Unlock()
			cfg, _ := cli.ParseIPLink("10.200.0.1/30", "10.200.0.2")
			mine := &tunFactory{}
			err = cli.RunIPLink(r.ctx, r.c, r.taskID, cfg, nil, cli.IPLinkOptions{Open: mine.open, Route: route})
			if err == nil || !strings.Contains(err.Error(), "operation not permitted") || !mine.last().closed() {
				t.Errorf("a runner that cannot open its device: %v, client's closed=%v", err, mine.last().closed())
			}
			tuns.mu.Lock()
			tuns.err = nil
			tuns.mu.Unlock()
			waitUntil(t, "every row to go", func() bool { return len(r.rows(t)) == 0 })
		})
	}

	t.Run("a ws client to a udp runner", func(t *testing.T) {
		c, err := cli.Dial(r.ctx, r.ws, protocol.ClientSurface_Cli)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		l := r.link(t, c, tuns, forwarded)
		l.stop()
		_ = l.gone(t, "stop")
		cfg, _ := cli.ParseIPLink("10.200.0.1/30", "10.200.0.2")
		err = cli.RunIPLink(r.ctx, c, r.taskID, cfg, nil, cli.IPLinkOptions{Open: (&tunFactory{}).open, Route: direct})
		if err == nil || !strings.Contains(err.Error(), "--route splice, --route forwarded") {
			t.Errorf("direct from ws = %v", err)
		}
	})

	t.Run("the runner's setting", func(t *testing.T) {
		spliced := r.link(t, r.c, tuns, protocol.DataPlaneRoute_Splice)
		fwd := r.link(t, r.c, tuns, forwarded)
		set(protocol.DataRoutesNoSplice)
		if err := spliced.gone(t, "no-splice"); err == nil || !strings.Contains(err.Error(), "no-splice") {
			t.Errorf("the spliced link ended with %v", err)
		}
		if !crosses(fwd.client, fwd.runner, []byte("still")) {
			t.Error("no-splice cut a forwarded link")
		}
		cfg, _ := cli.ParseIPLink("10.200.0.1/30", "10.200.0.2")
		if err := cli.RunIPLink(r.ctx, r.c, r.taskID, cfg, nil, cli.IPLinkOptions{Open: (&tunFactory{}).open}); err == nil || !strings.Contains(err.Error(), "no-splice") {
			t.Errorf("a spliced link under no-splice = %v", err)
		}
		dir := r.link(t, r.c, tuns, direct)
		set(protocol.DataRoutesNoDirect)
		if err := dir.gone(t, "no-direct"); err == nil || !strings.Contains(err.Error(), "no-direct") {
			t.Errorf("the direct link ended with %v", err)
		}
		if !crosses(fwd.client, fwd.runner, []byte("still")) {
			t.Error("no-direct cut a forwarded link")
		}
		r.endRunner()
		_ = fwd.gone(t, "the runner's server connection ending")
	})
}

// Both ends on ws, where a datagram rides a reliable stream.
func TestIPLinkForwardedOverWsE2E(t *testing.T) {
	tuns := &tunFactory{}
	r := newRouteRig(t, func(cfg *runner.Config, ws objproto.ConnectionID) {
		cfg.TunOpener, cfg.ServerCandidates = tuns.open, runner.CandidatesOf(ws)
	})
	waitUntil(t, "the runner's configuration", func() bool {
		s, err := r.c.Snapshot(r.ctx)
		return err == nil && len(s.Runners) == 1 && s.Runners[0].DataRoutesKnown()
	})
	c, err := cli.Dial(r.ctx, r.ws, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for name, from := range map[string]*cli.Client{"ws to ws": c, "udp to ws": r.c} {
		t.Run(name, func(t *testing.T) {
			l := r.link(t, from, tuns, protocol.DataPlaneRoute_Forwarded)
			l.stop()
			_ = l.gone(t, "stop")
		})
	}
}
