//go:build js

package cli

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"syscall/js"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// pinSlot is one rendered preview's REGISTERED REACH: the forward registration
// that says "this preview may reach host:port", held for as long as the preview
// exists rather than for the length of one request.
//
// Registering the pin instead of each fetch is what makes the reach visible.
// Per-fetch registrations lived tens of milliseconds against a registry with no
// history and a 5s poll, so nothing the page did ever appeared in `forward ls`
// — see docs/superpowers/specs/2026-08-12-preview-pin-forward-registration-design.md.
//
// Same shape and same reason as rawSlots in raw_forward_wasm.go: the register
// RPC is asynchronous, so a preview closed while it is in flight must discard
// the registration rather than install an orphan (stop-wins).
type pinSlot struct {
	ctrl      trsf.BidirectionalStream
	forwardID uint64
	taskID    string
	host      string
	port      int
	onHost    bool // the runner connects from its host (forward_local_host)
	gen       uint64
	stop      context.CancelFunc
	// ready settles when the registration below finishes, successfully or not.
	// A fetch that arrives while it is still in flight waits on this instead of
	// being told the pin does not exist — the slot is entered BEFORE the round
	// trip and completed after it, and the page is already running by then.
	ready *pinReady
	// closedLocally records that WE closed the registration, so the control
	// watcher does not report our own teardown to the page as a revocation.
	// Same trap RawConn.closedLocally exists for.
	closedLocally atomic.Bool
	note          string
}

var (
	pinMu    sync.Mutex
	pinSlots = map[string]*pinSlot{}
	pinGen   atomic.Uint64
)

// OpenPreviewPin registers the reach for the preview under key and holds it.
// Any previous registration for key is superseded and closed first. Returns the
// forward id so the page can show what an operator would kill.
func OpenPreviewPin(ctx context.Context, c *Client, key, taskIDHex, host string, port int, onHost bool) (uint64, error) {
	mine := &pinSlot{gen: 0, taskID: taskIDHex, host: host, port: port, onHost: onHost, ready: newPinReady()}
	pinMu.Lock()
	old := pinSlots[key]
	gen := pinGen.Add(1)
	mine.gen = gen
	pinSlots[key] = mine
	pinMu.Unlock()
	if old != nil {
		closePinSlot(old)
	}

	// tcp, stated rather than inherited from the enum's zero value: a preview
	// pin serves HTTP to a browser, so the protocol is never in question here
	// and saying so keeps this out of the set of call sites where the axis was
	// nobody's decision.
	reg, err := c.RegisterPortForward(ctx, taskIDHex, protocol.PortForwardDirection_Local,
		"", 0, host, port, protocol.ClientEndpointKind_InProcessPreview,
		protocol.ForwardProtocol_Tcp, protocol.DataPlaneRoute_Splice, onHost)
	if err != nil {
		pinMu.Lock()
		if slot := pinSlots[key]; slot != nil && slot.gen == gen {
			delete(pinSlots, key)
		}
		pinMu.Unlock()
		// Waiters get the registration's own error. Without this a fetch parked
		// on a pin the server refused would sit until its context expired and
		// then blame the timeout.
		mine.ready.settle(err)
		return 0, err
	}

	ctrl, fid := reg.ctrl, reg.id
	pinMu.Lock()
	slot := pinSlots[key]
	if slot == nil || slot.gen != gen {
		pinMu.Unlock()
		_ = ctrl.CloseBoth() // superseded while registering: discard
		// closePinSlot already settled `mine` when it was superseded; this is
		// belt and braces for the path where it was deleted rather than closed.
		mine.ready.settle(errPinSuperseded)
		return 0, nil
	}
	watchCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	slot.ctrl = ctrl
	slot.forwardID = fid
	slot.stop = stop
	pinMu.Unlock()
	// After ctrl is installed, never before: a waiter released earlier would
	// find the very nil it was waiting to stop seeing.
	slot.ready.settle(nil)

	go func() {
		serveForwardControl(watchCtx, ctrl, func(line string) {
			pinMu.Lock()
			if s := pinSlots[key]; s != nil && s.gen == gen && !s.closedLocally.Load() {
				s.note = line
			}
			pinMu.Unlock()
		}, func() {
			// The registration ended: either an operator killed it from another
			// surface, or the server connection went. Either way the preview's
			// reach is gone, so the page must stop believing it has one.
			pinMu.Lock()
			s := pinSlots[key]
			mine := s != nil && s.gen == gen
			local := mine && s.closedLocally.Load()
			reason := "forward closed"
			if mine && s.note != "" {
				reason = s.note
			}
			if mine {
				delete(pinSlots, key)
			}
			pinMu.Unlock()
			if !mine || local {
				return // superseded, or our own teardown: not a revocation
			}
			if fn := js.Global().Get("harness_previewPinClosed"); fn.Type() == js.TypeFunction {
				fn.Invoke(key, reason)
			}
		})
	}()
	return fid, nil
}

// PreviewPinFetch sends one HTTP request over a connection opened under the
// pin. The connection itself is NOT registered: the pin already represents it,
// for longer and more visibly than a per-request row ever did. It still names
// the pin's forward id on the wire, so the traffic is counted and tappable
// under that row.
func PreviewPinFetch(ctx context.Context, c *Client, key string, spec HTTPRequestSpec) (*HTTPFetchResult, error) {
	pinMu.Lock()
	slot := pinSlots[key]
	pinMu.Unlock()
	if slot == nil {
		return nil, errors.New("previewPinFetch: no live pin for this preview")
	}
	// The registration may still be in flight. Waiting for it is the point:
	// the slot is entered before the round trip and completed after it, and
	// the page starts fetching the moment its iframe is built, so refusing
	// here told a page whose pin was BEING established that it had none.
	if err := slot.ready.wait(ctx); err != nil {
		return nil, err
	}
	// Re-read under the lock rather than reuse what was looked up before the
	// wait: a re-render replaces the slot under the same key, and the target
	// can change with it. Reading ctrl outside the lock was also a plain data
	// race against the write in OpenPreviewPin.
	pinMu.Lock()
	cur := pinSlots[key]
	var taskID, host string
	var port int
	var fid uint64
	var live, onHost bool
	if cur != nil {
		taskID, host, port, onHost, fid = cur.taskID, cur.host, cur.port, cur.onHost, cur.forwardID
		live = cur.ctrl != nil
	}
	pinMu.Unlock()
	if cur != slot {
		return nil, errPinSuperseded
	}
	if !live {
		return nil, errors.New("previewPinFetch: no live pin for this preview")
	}
	req, method, err := buildFetchRequest(spec, host, port)
	if err != nil {
		return nil, err
	}
	// The fetch rides the PIN's registration rather than making one of its
	// own — which is what the pin is for — so its bytes land on the pin's row
	// and are tappable without a row per request.
	st, err := c.OpenPortForward(ctx, taskID, host, port, onHost, fid)
	if err != nil {
		return nil, err
	}
	defer st.CloseBoth()
	// Not half-closed after the request: the runner splices with
	// either-side-wins teardown, so a half-close propagates as a full close and
	// discards the reply (see spliceStdio's comment in forward_stdio.go).
	// Connection: close on the request is what ends it instead.
	chunk := make([]byte, len(req))
	copy(chunk, req)
	if err := st.AppendData(false, chunk); err != nil {
		return nil, err
	}
	return readFetchResponse(method, func() ([]byte, bool, error) {
		return st.ReadDirectContext(ctx, 64*1024)
	})
}

// ClosePreviewPin drops the registration for key. The generation bump silences
// the watcher, so the page sees no harness_previewPinClosed for a close it
// asked for. Idempotent, and safe while OpenPreviewPin is still registering.
func ClosePreviewPin(key string) {
	pinMu.Lock()
	slot := pinSlots[key]
	delete(pinSlots, key)
	pinGen.Add(1)
	pinMu.Unlock()
	closePinSlot(slot)
}

// errPinSuperseded is what a fetch gets when the preview it belongs to was
// re-rendered or closed while the request was starting. Distinct from "no live
// pin": the page is not wrong about having had one, it just no longer owns the
// realm that did.
var errPinSuperseded = errors.New("previewPinFetch: this preview's pin was replaced")

func closePinSlot(slot *pinSlot) {
	if slot == nil {
		return
	}
	// Release anything parked on a registration that will now never complete.
	// settle keeps the first outcome, so a pin that had already come up stays
	// successful — its waiters were released with the truth at the time.
	if slot.ready != nil {
		slot.ready.settle(errPinSuperseded)
	}
	slot.closedLocally.Store(true)
	if slot.stop != nil {
		slot.stop()
	}
	if slot.ctrl != nil {
		_ = slot.ctrl.CloseBoth()
	}
}
