package connauth

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"math/rand"
	"sync/atomic"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// ErrConnectionClosed is returned by PersistLoop when Enabled=false and the
// peer closed the underlying connection (rather than the caller cancelling
// ctx). Callers that map this to a non-zero exit code should test with
// errors.Is(err, connauth.ErrConnectionClosed).
var ErrConnectionClosed = errors.New("persist: connection closed by peer")

// PersistPhase is the current state of a PersistLoop.
type PersistPhase int

const (
	PersistPhaseConnecting PersistPhase = iota
	PersistPhaseConnected
	PersistPhaseReconnecting
	PersistPhaseClosed
)

// PersistState is delivered to PersistConfig.OnState on each phase change.
type PersistState struct {
	Phase     PersistPhase
	Attempt   int           // 1-based; resets to 0 after a stable connection
	NextRetry time.Duration // 0 unless Phase == Reconnecting
	LastError error
}

// PersistHandle is the per-iteration connection facade. peer.Conn satisfies
// this interface via the Done()/Close() methods it already exposes.
type PersistHandle interface {
	Done() <-chan struct{}
	Close()
}

// PersistDialer establishes a fresh connection. Returning *PSKAuthError causes
// PersistLoop to exit immediately even when Enabled=true.
type PersistDialer func(ctx context.Context) (PersistHandle, error)

// PersistOnConnect runs once per successful dial. The supplied runCtx is
// cancelled when the connection dies; spawned goroutines must derive their
// own ctxs from it. Returning an error tears down the iteration and triggers
// reconnect (or exit, when Enabled=false).
type PersistOnConnect func(runCtx context.Context, h PersistHandle) error

// PSKAuthError marks a fatal authentication failure that no retry can fix.
type PSKAuthError struct{ Err error }

func (e *PSKAuthError) Error() string { return "psk auth: " + e.Err.Error() }
func (e *PSKAuthError) Unwrap() error { return e.Err }

// PskRejectedError marks an EXPLICIT server rejection of the merged handshake
// (BadPsk / BadTicket / NoIdentity). A transport drop or context cancellation
// DURING the handshake returns a plain (retryable) error instead (e.g.
// context.Canceled), so a server restart that interrupts an in-flight handshake
// triggers a normal reconnect rather than killing the runner/client.
//
// An explicit rejection is fatal ONLY when it is a credential failure — see
// Retryable. Dial and runner.Connect wrap a PskRejectedError as *PSKAuthError
// (fatal) only when !Retryable(); everything else propagates as retryable.
// Code is the ONLY field on purpose. An earlier version also carried a
// human-readable `Status string`, and every construction site had to set both
// from the same resp.Status — three sites, hand-built. One of them (the runner's
// own RunnerHello handshake in runner/connect.go, easy to miss when grepping
// cli/) set Status but not Code; the zero Code read as PskAuthStatus_Ok, made
// Retryable() false, and silently restored fatal-on-wire-skew. Deriving the
// message from Code makes that whole class unrepresentable. Construct via
// NewPskRejectedError so a field can never be forgotten.
type PskRejectedError struct {
	Code protocol.PskAuthStatus
}

// NewPskRejectedError builds the error from the wire status. Use this instead of
// a struct literal: it is the single place that knows what a rejection needs.
func NewPskRejectedError(status protocol.PskAuthStatus) *PskRejectedError {
	return &PskRejectedError{Code: status}
}

func (e *PskRejectedError) Error() string { return "psk: server rejected: " + e.Code.String() }

// Retryable reports whether reconnecting could plausibly succeed.
//
// BadPsk / BadTicket are credential failures: no retry fixes a wrong PSK or an
// invalid ticket, so they stay fatal.
//
// NoIdentity is NOT a credential failure. It means the server accepted the
// binder but could not read an identity union — which psk.go long assumed could
// only be our own bug ("should not happen: we always embed a hello"). It ALSO
// happens when a version-skewed server cannot DECODE the hello we did send: e.g.
// the runner was upgraded past a wire/schema change before the server was. That
// fixes itself the moment the server is upgraded, so it MUST back off and retry.
// Treating it as fatal is what turned a restart-order mistake into a permanent
// fleet-wide wipe (2026-07-16: every runner exited within ~1s and none returned
// when the server was upgraded) — the exact failure this fatal/retryable split
// was drawn to prevent.
//
// A credential task's Revoked and Expired are credential failures and stay
// fatal, by not being listed below: the server answers them only to a peer that
// proved the key, so the key is genuine and the task is over — no retry brings
// it back, and a loop that kept dialing would be a script hammering a dead
// identity. Re-keying (`credential rekey`) is a human's act.
//
// NotEnrolled is not a credential failure either: the runner proved its key,
// and the server does not list it YET. Enrolling it (runner enroll) is how a
// new runner gets in, and that happens while it waits.
func (e *PskRejectedError) Retryable() bool {
	return e.Code == protocol.PskAuthStatus_NoIdentity || e.Code == protocol.PskAuthStatus_NotEnrolled
}

// PersistConfig configures PersistLoop.
type PersistConfig struct {
	Enabled        bool          // false → run exactly one iteration, propagate the first error
	InitialBackoff time.Duration // default 500ms
	MaxBackoff     time.Duration // default 30s
	BackoffFactor  float64       // default 2.0
	// Jitter is the ±fraction applied to each backoff sleep. Set to a positive
	// value (e.g. 0.25) for ±25% jitter; set to 0 to disable jitter
	// (deterministic backoff, useful for tests); leave negative or unset to
	// use the default 0.25.
	Jitter      float64
	StableReset time.Duration // connection alive ≥ this resets attempt counter (default 60s)
	// Kick, when non-nil, is a "retry now" signal: a receive during a backoff
	// sleep ends the sleep at once and resets the attempt counter to 0, so the
	// next failure starts the ladder over. A kick is remembered (one slot,
	// bursts coalesce) until a sleep consumes it, except that one still pending
	// when a dial succeeds is dropped. So a kick sent while connected or
	// dialling is NOT ignored: it ends the next backoff sleep. The WebUI relies
	// on that — it closes a dead connection and kicks in the same breath, and
	// the kick lands before the loop has left the connected state. nil = today's
	// behaviour; the TUI/CLI/runner leave it nil.
	Kick <-chan struct{}
	// MaxBackoffFn, when non-nil, replaces MaxBackoff on every backoff
	// computation (a page caps the ladder low while visible, high while hidden).
	// A result ≤ 0 falls back to MaxBackoff.
	MaxBackoffFn func() time.Duration
	// BeforeRedial, when non-nil, runs before every dial except the loop's
	// first: after a dial that failed and after a connection that ended. Both
	// mean whatever the last attempt rode is suspect, and a caller whose
	// transport keeps a per-peer socket must say so itself — objtrsf's
	// WebSocket transport hands a new handshake the socket it already holds
	// (transport.CloseUnderlayAt), so a dead one is reused by every retry and
	// the loop never recovers. The WebUI drops that socket here.
	BeforeRedial func()
	Logger       *slog.Logger // default slog.Default
	OnState      func(PersistState)
	Now          func() time.Time
	Sleep        func(ctx context.Context, d time.Duration) error
}

func (c *PersistConfig) defaults() {
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = 500 * time.Millisecond
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = 30 * time.Second
	}
	if c.BackoffFactor <= 1 {
		c.BackoffFactor = 2.0
	}
	if c.Jitter < 0 {
		c.Jitter = 0.25
	}
	// c.Jitter == 0 is honoured literally (no jitter, deterministic backoff).
	if c.StableReset <= 0 {
		c.StableReset = 60 * time.Second
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sleep == nil {
		c.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func (c *PersistConfig) emit(s PersistState) {
	if c.OnState != nil {
		c.OnState(s)
	}
}

// PersistLoop runs dial → onConnect → wait-for-Done in a loop until ctx is
// cancelled (returns nil), a *PSKAuthError surfaces (returns the error), or
// Enabled=false and any iteration fails (returns the error).
func PersistLoop(
	ctx context.Context,
	dial PersistDialer,
	onConnect PersistOnConnect,
	cfg PersistConfig,
) error {
	cfg.defaults()
	defer cfg.emit(PersistState{Phase: PersistPhaseClosed})

	// One pump for the whole loop: it moves external kicks into kickCh, so a
	// kick is never consumed by a sleep that has already ended.
	var kickCh chan struct{}
	if cfg.Kick != nil {
		kickCh = make(chan struct{}, 1)
		go func() {
			for {
				select {
				case <-cfg.Kick:
					select {
					case kickCh <- struct{}{}:
					default:
					}
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	attempt := 0
	// Not attempt > 1: a kick or a stable connection resets attempt, and what the
	// last connection rode is just as suspect after either.
	redial := false
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		attempt++
		cfg.emit(PersistState{Phase: PersistPhaseConnecting, Attempt: attempt})

		if redial && cfg.BeforeRedial != nil {
			cfg.BeforeRedial()
		}
		redial = true
		h, err := dial(ctx)
		if err != nil {
			var pskErr *PSKAuthError
			if errors.As(err, &pskErr) {
				cfg.Logger.Error("persist: psk auth failed", "err", err)
				return err
			}
			if !cfg.Enabled {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
			ok, kicked := sleepBackoff(ctx, &cfg, kickCh, attempt+1, err)
			if !ok {
				return nil
			}
			if kicked {
				attempt = 0
			}
			continue
		}

		cfg.Logger.Info("persist: connected", "attempt", attempt)

		runCtx, runCancel := context.WithCancel(ctx)
		connectedAt := cfg.Now()
		cfg.emit(PersistState{Phase: PersistPhaseConnected, Attempt: attempt})
		select { // a kick that arrived while we were dialling has nothing left to do
		case <-kickCh:
		default:
		}

		// peerClosed is set by the watcher when h.Done() fires first,
		// allowing Enabled=false callers to distinguish peer-drop from clean
		// cancellation.
		var peerClosed atomic.Bool

		// Run onConnect in a goroutine so we can cancel runCtx independently
		// when h.Done() fires (connection died). This lets onConnect wait on
		// runCtx.Done() to observe connection loss.
		ocErrCh := make(chan error, 1)
		go func() { ocErrCh <- onConnect(runCtx, h) }()

		// Cancel runCtx when the connection dies or the parent ctx is done.
		go func() {
			select {
			case <-h.Done():
				peerClosed.Store(true)
				runCancel()
			case <-ctx.Done():
				runCancel()
			case <-runCtx.Done():
				// onConnect returned and called runCancel already; nothing to do.
			}
		}()

		ocErr := <-ocErrCh
		// Always tear down cleanly regardless of exit path.
		runCancel()
		h.Close()

		if ctx.Err() != nil {
			return nil
		}
		if !cfg.Enabled {
			if ocErr != nil {
				return ocErr
			}
			if peerClosed.Load() {
				return ErrConnectionClosed
			}
			return nil
		}
		// Stable-connection reset: if we held the conn long enough, the next
		// failure starts backoff from scratch instead of inheriting the
		// pre-success exponential growth.
		if cfg.Now().Sub(connectedAt) >= cfg.StableReset {
			attempt = 0
		}
		ok, kicked := sleepBackoff(ctx, &cfg, kickCh, attempt+1, ocErr)
		if !ok {
			return nil
		}
		if kicked {
			attempt = 0
		}
	}
}

// sleepBackoff computes the next delay, emits Reconnecting, and sleeps.
// ok is false if ctx was cancelled during sleep; kicked is true when cfg.Kick
// ended the sleep early.
func sleepBackoff(ctx context.Context, cfg *PersistConfig, kick <-chan struct{}, attempt int, lastErr error) (ok, kicked bool) {
	maxB := cfg.MaxBackoff
	if cfg.MaxBackoffFn != nil {
		if m := cfg.MaxBackoffFn(); m > 0 {
			maxB = m
		}
	}
	d := computeBackoff(cfg.InitialBackoff, maxB, cfg.BackoffFactor, cfg.Jitter, attempt)
	cfg.emit(PersistState{
		Phase:     PersistPhaseReconnecting,
		Attempt:   attempt,
		NextRetry: d,
		LastError: lastErr,
	})
	cfg.Logger.Info("persist: reconnecting", "attempt", attempt, "next_retry", d, "err", lastErr)

	sleepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var kickedFlag atomic.Bool
	stop := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-kick: // nil kick blocks forever; stop ends it
			kickedFlag.Store(true)
			cancel()
		case <-stop:
		}
	}()
	err := cfg.Sleep(sleepCtx, d)
	// Join the watcher before deciding: a kick it took between Sleep returning
	// and now still counts, and it never outlives this call to steal the next one.
	close(stop)
	<-exited
	if kickedFlag.Load() && ctx.Err() == nil {
		return true, true
	}
	return err == nil, false
}

func computeBackoff(initial, max time.Duration, factor, jitter float64, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	base := float64(initial) * math.Pow(factor, float64(attempt-1))
	if base > float64(max) {
		base = float64(max)
	}
	// jitter: ±jitter fraction; always positive.
	delta := (rand.Float64()*2 - 1) * jitter * base
	d := time.Duration(base + delta)
	if d <= 0 {
		d = time.Duration(base)
	}
	return d
}
