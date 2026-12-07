package connauth

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeHandle implements PersistHandle for tests.
type fakeHandle struct {
	done chan struct{}
	once sync.Once
}

func newFakeHandle() *fakeHandle            { return &fakeHandle{done: make(chan struct{})} }
func (h *fakeHandle) Done() <-chan struct{} { return h.done }
func (h *fakeHandle) Close()                { h.once.Do(func() { close(h.done) }) }

// instantSleep makes PersistLoop's backoff a no-op so tests run fast.
func instantSleep(ctx context.Context, _ time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func TestPersistLoop_HappyPath_TwoIterations(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var dialCalls int32
	var onConnectCalls int32
	handles := make(chan *fakeHandle, 2)

	dial := func(_ context.Context) (PersistHandle, error) {
		atomic.AddInt32(&dialCalls, 1)
		h := newFakeHandle()
		handles <- h
		return h, nil
	}
	onConnect := func(runCtx context.Context, h PersistHandle) error {
		atomic.AddInt32(&onConnectCalls, 1)
		<-runCtx.Done()
		return nil
	}

	done := make(chan error, 1)
	go func() {
		done <- PersistLoop(ctx, dial, onConnect, PersistConfig{
			Enabled: true,
			Sleep:   instantSleep,
		})
	}()

	// First iteration: receive the handle, close it to force reconnect.
	h1 := <-handles
	h1.Close()

	// Second iteration: receive the handle, then cancel the parent ctx.
	h2 := <-handles
	cancel()
	h2.Close()

	if err := <-done; err != nil {
		t.Fatalf("PersistLoop returned %v, want nil", err)
	}
	if got := atomic.LoadInt32(&dialCalls); got != 2 {
		t.Fatalf("dialCalls = %d, want 2", got)
	}
	if got := atomic.LoadInt32(&onConnectCalls); got != 2 {
		t.Fatalf("onConnectCalls = %d, want 2", got)
	}
}

func TestPersistLoop_OnConnectErrorTriggersReconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var attempts int32
	dial := func(_ context.Context) (PersistHandle, error) {
		return newFakeHandle(), nil
	}
	onConnect := func(_ context.Context, _ PersistHandle) error {
		n := atomic.AddInt32(&attempts, 1)
		if n >= 2 {
			cancel()
			return nil
		}
		return errors.New("transient onConnect failure")
	}

	err := PersistLoop(ctx, dial, onConnect, PersistConfig{
		Enabled: true,
		Sleep:   instantSleep,
	})
	if err != nil {
		t.Fatalf("PersistLoop returned %v, want nil", err)
	}
	if got := atomic.LoadInt32(&attempts); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
}

func TestPersistLoop_ExponentialBackoffOnDialError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var attempts int32
	var sleepDurations []time.Duration
	var sleepMu sync.Mutex

	dial := func(_ context.Context) (PersistHandle, error) {
		n := atomic.AddInt32(&attempts, 1)
		if n >= 5 {
			cancel()
			return nil, errors.New("done")
		}
		return nil, errors.New("dial fail")
	}
	onConnect := func(_ context.Context, _ PersistHandle) error { return nil }

	cfg := PersistConfig{
		Enabled:        true,
		InitialBackoff: 100 * time.Millisecond,
		MaxBackoff:     1 * time.Second,
		BackoffFactor:  2.0,
		Jitter:         0,
		Sleep: func(ctx context.Context, d time.Duration) error {
			sleepMu.Lock()
			sleepDurations = append(sleepDurations, d)
			sleepMu.Unlock()
			if err := ctx.Err(); err != nil {
				return err
			}
			return nil
		},
	}

	_ = PersistLoop(ctx, dial, onConnect, cfg)
	sleepMu.Lock()
	defer sleepMu.Unlock()
	if len(sleepDurations) < 4 {
		t.Fatalf("got %d sleeps, want >= 4: %v", len(sleepDurations), sleepDurations)
	}
	want := []time.Duration{
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1000 * time.Millisecond, // capped at MaxBackoff
	}
	for i, w := range want {
		if sleepDurations[i] != w {
			t.Errorf("sleep[%d] = %v, want %v", i, sleepDurations[i], w)
		}
	}
}

func TestPersistLoop_DisabledStopsAfterFirstError(t *testing.T) {
	ctx := context.Background()
	wantErr := errors.New("nope")
	dial := func(_ context.Context) (PersistHandle, error) { return nil, wantErr }
	onConnect := func(_ context.Context, _ PersistHandle) error { return nil }

	err := PersistLoop(ctx, dial, onConnect, PersistConfig{
		Enabled: false,
		Sleep:   instantSleep,
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("PersistLoop err = %v, want %v", err, wantErr)
	}
}

func TestPersistLoop_DisabledRunsOneIterationAndReturnsOnConnectError(t *testing.T) {
	ctx := context.Background()
	wantErr := errors.New("oc nope")
	dial := func(_ context.Context) (PersistHandle, error) { return newFakeHandle(), nil }
	var calls int32
	onConnect := func(_ context.Context, _ PersistHandle) error {
		atomic.AddInt32(&calls, 1)
		return wantErr
	}

	err := PersistLoop(ctx, dial, onConnect, PersistConfig{
		Enabled: false,
		Sleep:   instantSleep,
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("PersistLoop err = %v, want %v", err, wantErr)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("onConnect calls = %d, want 1", calls)
	}
}

func TestPersistLoop_DisabledReturnsErrConnectionClosedOnPeerDrop(t *testing.T) {
	ctx := context.Background()
	dial := func(_ context.Context) (PersistHandle, error) {
		h := newFakeHandle()
		// Simulate peer dropping the connection asynchronously.
		go func() {
			time.Sleep(5 * time.Millisecond)
			h.Close()
		}()
		return h, nil
	}
	onConnect := func(runCtx context.Context, _ PersistHandle) error {
		<-runCtx.Done()
		return nil
	}

	err := PersistLoop(ctx, dial, onConnect, PersistConfig{
		Enabled: false,
		Sleep:   instantSleep,
	})
	if !errors.Is(err, ErrConnectionClosed) {
		t.Fatalf("PersistLoop err = %v, want ErrConnectionClosed", err)
	}
}

func TestPersistLoop_PSKAuthIsFatal(t *testing.T) {
	ctx := context.Background()
	pskErr := &PSKAuthError{Err: errors.New("rejected")}
	dial := func(_ context.Context) (PersistHandle, error) { return nil, pskErr }
	onConnect := func(_ context.Context, _ PersistHandle) error { return nil }

	err := PersistLoop(ctx, dial, onConnect, PersistConfig{
		Enabled: true, // even with persist on, PSK is fatal
		Sleep:   instantSleep,
	})
	var got *PSKAuthError
	if !errors.As(err, &got) {
		t.Fatalf("PersistLoop err = %v, want *PSKAuthError", err)
	}
}

func TestPersistLoop_CtxCancelDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dial := func(_ context.Context) (PersistHandle, error) {
		return nil, errors.New("transient")
	}
	onConnect := func(_ context.Context, _ PersistHandle) error { return nil }

	cfg := PersistConfig{
		Enabled:        true,
		InitialBackoff: 50 * time.Millisecond,
		Sleep: func(ctx context.Context, d time.Duration) error {
			cancel()
			return ctx.Err()
		},
	}

	if err := PersistLoop(ctx, dial, onConnect, cfg); err != nil {
		t.Fatalf("PersistLoop err = %v, want nil", err)
	}
}

func TestPersistLoop_StableResetClearsAttemptCounter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu             sync.Mutex
		sleepDurations []time.Duration
		now            = time.Unix(1_700_000_000, 0)
		dialCount      int
	)
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	handle := newFakeHandle()
	dial := func(_ context.Context) (PersistHandle, error) {
		mu.Lock()
		dialCount++
		mu.Unlock()
		switch dialCount {
		case 1:
			return handle, nil // success #1; we'll close after StableReset elapses
		case 2, 3:
			return nil, errors.New("flap")
		default:
			cancel()
			return nil, errors.New("done")
		}
	}
	onConnect := func(runCtx context.Context, h PersistHandle) error {
		// Simulate a long-stable connection: advance virtual time past
		// StableReset (60s), then close.
		advance(2 * time.Minute)
		h.Close()
		<-runCtx.Done()
		return nil
	}

	cfg := PersistConfig{
		Enabled:        true,
		InitialBackoff: 100 * time.Millisecond,
		MaxBackoff:     10 * time.Second,
		BackoffFactor:  2.0,
		Jitter:         0,
		StableReset:    60 * time.Second,
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			sleepDurations = append(sleepDurations, d)
			mu.Unlock()
			return ctx.Err()
		},
	}

	_ = PersistLoop(ctx, dial, onConnect, cfg)

	mu.Lock()
	defer mu.Unlock()
	// First post-success sleep should be at attempt=1 (counter reset),
	// i.e. == InitialBackoff, not 200ms or 400ms.
	if len(sleepDurations) == 0 {
		t.Fatalf("no sleeps recorded")
	}
	if sleepDurations[0] != 100*time.Millisecond {
		t.Errorf("first sleep after stable success = %v, want 100ms (counter reset)",
			sleepDurations[0])
	}
}

// A Kick during a backoff sleep ends the sleep at once (the next dial does not
// wait out the climbed delay) and restarts the backoff ladder: the sleep after
// the kicked dial fails is the same length as the very first one.
func TestPersistLoop_KickEndsBackoffAndResetsAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var sleeps []time.Duration
	blocked := make(chan struct{}, 1)
	sleep := func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		sleeps = append(sleeps, d)
		n := len(sleeps)
		mu.Unlock()
		if n == 4 {
			blocked <- struct{}{}
			<-ctx.Done() // a long backoff: only the kick (or ctx) ends it
			return ctx.Err()
		}
		return nil
	}
	var dials int32
	dial := func(context.Context) (PersistHandle, error) {
		atomic.AddInt32(&dials, 1)
		return nil, errors.New("network down")
	}
	kick := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- PersistLoop(ctx, dial,
			func(context.Context, PersistHandle) error { return nil },
			PersistConfig{Enabled: true, Jitter: 0, Sleep: sleep, Kick: kick})
	}()

	<-blocked
	before := atomic.LoadInt32(&dials) // 4 failed dials, parked in sleep #4
	kick <- struct{}{}
	deadline := time.After(2 * time.Second)
	for atomic.LoadInt32(&dials) == before {
		select {
		case <-deadline:
			t.Fatal("kick did not end the backoff sleep")
		case <-time.After(time.Millisecond):
		}
	}
	// Wait for the sleep that follows the kicked dial.
	for {
		mu.Lock()
		n := len(sleeps)
		mu.Unlock()
		if n >= 5 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("no sleep after the kicked dial")
		case <-time.After(time.Millisecond):
		}
	}
	mu.Lock()
	first, after := sleeps[0], sleeps[4]
	mu.Unlock()
	if after != first {
		t.Fatalf("attempt not reset by kick: sleep after kick %v, first sleep %v", after, first)
	}
	cancel()
	<-done
}

// MaxBackoffFn overrides MaxBackoff per computation, so a page can cap the
// ladder low while visible and let it grow while hidden.
func TestPersistLoop_MaxBackoffFnCapsEachSleep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var sleeps []time.Duration
	sleep := func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		sleeps = append(sleeps, d)
		n := len(sleeps)
		mu.Unlock()
		if n >= 8 {
			cancel()
		}
		return ctx.Err()
	}
	_ = PersistLoop(ctx,
		func(context.Context) (PersistHandle, error) { return nil, errors.New("down") },
		func(context.Context, PersistHandle) error { return nil },
		PersistConfig{Enabled: true, Jitter: 0, Sleep: sleep,
			MaxBackoffFn: func() time.Duration { return 2 * time.Second }})
	mu.Lock()
	defer mu.Unlock()
	for i, d := range sleeps {
		if d > 2*time.Second {
			t.Fatalf("sleep %d = %v exceeds the MaxBackoffFn cap", i, d)
		}
	}
}

// BeforeRedial runs before every dial but the loop's first — after a failed
// dial and after a connection that ended alike — and never before the first,
// where there is nothing a previous attempt could have left behind.
func TestPersistLoop_BeforeRedialPrecedesEveryDialButTheFirst(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var events []string
	record := func(e string) { mu.Lock(); events = append(events, e); mu.Unlock() }

	dials := 0
	dial := func(context.Context) (PersistHandle, error) {
		dials++
		record("dial")
		switch dials {
		case 1, 2:
			return nil, errors.New("no answer")
		case 3:
			h := newFakeHandle()
			h.Close() // the connection ends at once: the loop redials
			return h, nil
		default:
			cancel()
			return nil, errors.New("stop")
		}
	}
	_ = PersistLoop(ctx, dial,
		func(runCtx context.Context, _ PersistHandle) error { <-runCtx.Done(); return nil },
		PersistConfig{Enabled: true, Jitter: 0, Sleep: instantSleep,
			BeforeRedial: func() { record("redial") }})

	mu.Lock()
	defer mu.Unlock()
	want := []string{"dial", "redial", "dial", "redial", "dial", "redial", "dial"}
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("events = %v, want %v", events, want)
		}
	}
}
