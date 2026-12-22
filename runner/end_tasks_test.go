package runner

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestEndTasksWaitsForTheGoroutineAndRefusesNewOnes(t *testing.T) {
	r := NewTaskRegistry()
	if _, ok := r.startTask(); !ok {
		t.Fatal("a task was refused before EndTasks")
	}
	cancelled := make(chan struct{})
	r.put("aa", &taskEntry{cancel: func() { close(cancelled) }})
	if left := r.EndTasks(10 * time.Millisecond); left != 1 {
		t.Fatalf("left = %d with the task's goroutine running, want 1", left)
	}
	select {
	case <-cancelled:
	default:
		t.Error("EndTasks did not cancel the task")
	}
	if _, ok := r.startTask(); ok {
		t.Error("a task started after EndTasks")
	}
	if r.putUnlessCancelled("bb", &taskEntry{cancel: func() {}}) {
		t.Error("a task already on its way in was registered after EndTasks")
	}

	r = NewTaskRegistry()
	done, _ := r.startTask()
	result := make(chan int, 1)
	go func() { result <- r.EndTasks(time.Minute) }()
	select {
	case left := <-result:
		t.Fatalf("EndTasks returned %d before the goroutine did", left)
	case <-time.After(50 * time.Millisecond):
	}
	done()
	select {
	case left := <-result:
		if left != 0 {
			t.Errorf("left = %d after the goroutine returned, want 0", left)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("EndTasks did not notice the goroutine's end")
	}
}

// A held task's goroutine waits on its detached relay, which only a rebind used
// to wake once the hold was gone.
func TestEndTasksWakesARelayParkedByAHold(t *testing.T) {
	r := NewTaskRegistry()
	done, _ := r.startTask()
	rl := newSessionRelay(nil, r.holdArmed)
	e := &taskEntry{cancel: func() {}}
	r.put("aa", e)
	r.setRelay(e, rl)
	r.arm(protocol.HoldID{}, time.Minute, []string{"aa"}, func() {})
	readErr := make(chan error, 1)
	go func() {
		defer done()
		_, err := rl.Read(make([]byte, 1))
		readErr <- err
	}()
	select {
	case err := <-readErr:
		t.Fatalf("the relay did not park under a hold: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if left := r.EndTasks(10 * time.Second); left != 0 {
		t.Fatalf("left = %d, want 0", left)
	}
	if err := <-readErr; err != io.EOF {
		t.Errorf("Read = %v, want EOF", err)
	}
}

// The three ends of a hold that kill the child must wake its relay as well, or
// the task's goroutine never returns and its worktree is never cleaned up.
func TestEveryHoldKillWakesTheParkedRelay(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for name, kill := range map[string]func(*TaskRegistry){
		"window expired":  func(r *TaskRegistry) { r.killAllHeld(log) },
		"not re-adopted":  func(r *TaskRegistry) { r.killHeldExcept(nil, log) },
		"rebind failed":   func(r *TaskRegistry) { r.killHeldTask("aa", "test", log) },
		"runner stopping": func(r *TaskRegistry) { r.EndTasks(time.Millisecond) },
	} {
		t.Run(name, func(t *testing.T) {
			r := NewTaskRegistry()
			rl := newSessionRelay(nil, r.holdArmed)
			e := &taskEntry{cancel: func() {}}
			r.put("aa", e)
			r.setRelay(e, rl)
			r.arm(protocol.HoldID{}, time.Minute, []string{"aa"}, func() {})
			defer r.disarm()
			woken := make(chan struct{}, 2)
			go func() { rl.Read(make([]byte, 1)); woken <- struct{}{} }()
			go func() { rl.Write([]byte("x")); woken <- struct{}{} }()
			time.Sleep(50 * time.Millisecond)
			if n := len(woken); n != 0 {
				t.Fatalf("%d of 2 relay calls did not park under a hold", n)
			}
			kill(r)
			for range 2 {
				select {
				case <-woken:
				case <-time.After(5 * time.Second):
					t.Fatal("the relay is still parked")
				}
			}
		})
	}
}

// A child writing while EndTasks runs takes the relay's lock and then the
// registry's; EndTasks must not hold the registry's while taking the relay's.
func TestEndTasksDoesNotDeadlockWithARelayWrite(t *testing.T) {
	for range 200 {
		r := NewTaskRegistry()
		rl := newSessionRelay(nil, r.holdArmed)
		e := &taskEntry{cancel: func() {}}
		r.put("aa", e)
		r.setRelay(e, rl)
		stop, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case <-stop:
					return
				default:
					rl.Write([]byte("x"))
				}
			}
		}()
		ended := make(chan struct{})
		go func() { r.EndTasks(time.Second); close(ended) }()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			t.Fatal("EndTasks and a relay write deadlocked")
		}
		close(stop)
		<-stopped
	}
}
