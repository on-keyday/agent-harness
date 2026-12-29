package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Caps nil is "not named", which the server reads as no capabilities on a new
// task and as the recorded ones on a resume: a SessionOpts nobody filled in
// fails closed, and never rewrites a resumed task. An explicit none is named.
func TestSessionOptsCapsResolution(t *testing.T) {
	narrow := protocol.Capability_Spawn | protocol.Capability_FileRead

	tests := []struct {
		name string
		caps *protocol.Capability
	}{
		{"zero value names nothing", nil},
		{"explicit none is named", new(protocol.Capability_None)},
		{"explicit narrow mask preserved", &narrow},
		{"explicit all is all", new(protocol.Capability_All)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oi := buildOpenInteractiveRequest("/repo", SessionOpts{GrantOpts: GrantOpts{Caps: tc.caps}})
			if got := oi.Grant.Caps(); oi.Grant.CapsPresent() != (tc.caps != nil) || (tc.caps != nil && *got != *tc.caps) {
				t.Errorf("caps on the request = %v, want %v", got, tc.caps)
			}
		})
	}
}

// A detached open carries its size in the request (there is no stream to carry
// it); an attached one does not, because its client sends the size itself.
func TestBuildOpenInteractiveRequestDetached(t *testing.T) {
	det := buildOpenInteractiveRequest("/r", SessionOpts{Detached: true, RunOpts: RunOpts{SizeSet: true, Rows: 40, Cols: 150}})
	if !det.Detached() {
		t.Fatal("Detached not set on the request")
	}
	if r, c := det.Run.InitialRows(), det.Run.InitialCols(); r == nil || c == nil || *r != 40 || *c != 150 {
		t.Fatalf("initial size %v x %v, want 40 x 150", r, c)
	}
	if _, err := det.Append(nil); err != nil {
		t.Fatalf("detached request does not encode: %v", err)
	}
	att := buildOpenInteractiveRequest("/r", SessionOpts{RunOpts: RunOpts{SizeSet: true, Rows: 40, Cols: 150}})
	if att.Detached() || att.Run.InitialRows() != nil {
		t.Fatal("an attached open carries a size block")
	}
}

func TestBuildRequestsCarryResumeExact(t *testing.T) {
	opts := SessionOpts{ResumeExact: true}
	oi := buildOpenInteractiveRequest("/r", opts)
	if !oi.ResumeExact() {
		t.Error("buildOpenInteractiveRequest dropped ResumeExact")
	}
}

// The two new refusals name what to do about them.
func TestStatusErrorsNameTheFix(t *testing.T) {
	if err := openInteractiveStatusError("/r", "", protocol.OpenInteractiveStatus_ResumeExactMismatch, nil); err == nil || !strings.Contains(err.Error(), "--exact") {
		t.Errorf("open mismatch: %v, want it to name --exact", err)
	}
	if err := openInteractiveStatusError("/r", "", protocol.OpenInteractiveStatus_ScopeNotPermitted, nil); err == nil || !strings.Contains(err.Error(), "scope_not_permitted") || !strings.Contains(err.Error(), "resume") {
		t.Errorf("scope_not_permitted: %v, want it named, with the spawn-override hint naming resume", err)
	}
	if err := openInteractiveStatusError("/r", "", protocol.OpenInteractiveStatus_DetachRequired, nil); err == nil || !strings.Contains(err.Error(), "-d") {
		t.Errorf("detach_required: %v, want it to name -d", err)
	}
}

// caps set's invalid-scope answer covers the spawn override too, which is not
// an overlap or an empty mask.
func TestSetCapsInvalidScopeNamesSpawn(t *testing.T) {
	if err := setCapsStatusError(protocol.SetCapsStatus_InvalidScope, ""); err == nil || !strings.Contains(err.Error(), "spawn") {
		t.Fatalf("invalid_scope: %v, want it to name the spawn override", err)
	}
}

// A resume that races the previous run's teardown is refused resume_not_terminal
// with the server's "still stopping; retry in a few seconds". A caller that
// retries (the TUI's D) must recognise it without matching the text, and the
// text must stay what the server said.
func TestResumeNotTerminalIsRecognisable(t *testing.T) {
	msg := []byte("task 0123abcd's previous run is still stopping on its runner; retry in a few seconds")
	err := openInteractiveStatusError("/r", "", protocol.OpenInteractiveStatus_ResumeNotTerminal, msg)
	if !errors.Is(err, ErrResumeNotTerminal) {
		t.Fatalf("server-worded refusal: %v is not ErrResumeNotTerminal", err)
	}
	if !strings.Contains(err.Error(), string(msg)) {
		t.Fatalf("the server's words were lost: %v", err)
	}
	if err := openInteractiveStatusError("/r", "", protocol.OpenInteractiveStatus_ResumeNotTerminal, nil); !errors.Is(err, ErrResumeNotTerminal) {
		t.Fatalf("fixed-sentence refusal: %v is not ErrResumeNotTerminal", err)
	}
	if err := openInteractiveStatusError("/r", "", protocol.OpenInteractiveStatus_RunnerBusy, []byte("x")); errors.Is(err, ErrResumeNotTerminal) {
		t.Fatalf("runner_busy reads as ErrResumeNotTerminal: %v", err)
	}
}

// Roots-file spec D10: --no-worktree names one half of the layout; naming
// neither leaves the layout out.
func TestOpenOptsLayout(t *testing.T) {
	var o SessionOpts
	RunModeFlags{WorktreeSet: true, Worktree: false}.Apply(&o)
	oi := buildOpenInteractiveRequest("/r", o)
	if !oi.Run.LayoutPresent() {
		t.Fatal("--no-worktree sent no layout")
	}
	if l := oi.Run.Layout(); l == nil || !l.WorktreeSet() || l.Worktree() || l.InjectSet() {
		t.Fatalf("layout %+v", l)
	}
	if _, err := oi.Append(nil); err != nil {
		t.Fatalf("encode: %v", err)
	}
	var inj SessionOpts
	RunModeFlags{InjectSet: true, Inject: true}.Apply(&inj)
	injReq := buildOpenInteractiveRequest("/r", inj)
	if l := injReq.Run.Layout(); l == nil || l.WorktreeSet() || !l.InjectSet() || !l.Inject() {
		t.Fatalf("--inject layout %+v", l)
	}
	if none := buildOpenInteractiveRequest("/r", SessionOpts{RunOpts: RunOpts{Pty: new(false)}}); none.Run.LayoutPresent() {
		t.Fatal("no layout named, yet the request carries one")
	}
}
