package protocol

import (
	"bytes"
	"testing"
)

// Roots-file spec D5: a hello from a runner built before per-root modes (the
// presence bit clear, nothing after held) decodes exactly.
func TestRunnerHelloWithoutRootModesDecodes(t *testing.T) {
	var h RunnerHello
	var ar AllowedRoot
	ar.SetPath([]byte("/a"))
	h.SetAllowedRoots([]AllowedRoot{ar})
	buf := h.MustAppend(nil)
	var got RunnerHello
	if err := got.DecodeExact(buf); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.RootModesPresent() {
		t.Fatal("root_modes_present set on a hello that carried none")
	}
}

func TestRunnerHelloRootModesRoundTrip(t *testing.T) {
	var h RunnerHello
	var a, b AllowedRoot
	a.SetPath([]byte("/a"))
	b.SetPath([]byte("/b"))
	h.SetAllowedRoots([]AllowedRoot{a, b})
	var m1, m2 TaskWorkMode
	m1.SetNoWorktree(true)
	m2.SetInject(true)
	h.SetRootModesPresent(true)
	if !h.SetRootModes([]TaskWorkMode{m1, m2}) {
		t.Fatal("SetRootModes refused two modes for two roots")
	}
	buf := h.MustAppend(nil)
	var got RunnerHello
	if err := got.DecodeExact(buf); err != nil {
		t.Fatalf("decode: %v", err)
	}
	modes := got.RootModes()
	if !got.RootModesPresent() || modes == nil || len(*modes) != 2 {
		t.Fatalf("root modes = %v, want two", modes)
	}
	if !(*modes)[0].NoWorktree() || (*modes)[0].Inject() || (*modes)[1].NoWorktree() || !(*modes)[1].Inject() {
		t.Fatalf("root modes = %+v", *modes)
	}
}

// The open request to a runner from before per-root modes must be byte for
// byte what it was: mode_present clear adds nothing.
func TestOpenExecModeOnlyWhenPresent(t *testing.T) {
	base := OpenExecRunnerRequest{StreamId: 7}
	before := base.MustAppend(nil)
	withClear := base
	withClear.SetModePresent(false)
	if got := withClear.MustAppend(nil); !bytes.Equal(got, before) {
		t.Fatalf("mode_present = 0 changed the encoding: %x vs %x", got, before)
	}
	with := base
	var m TaskWorkMode
	m.SetNoWorktree(true)
	m.SetInject(true)
	with.SetModePresent(true)
	if !with.SetMode(m) {
		t.Fatal("SetMode refused with mode_present set")
	}
	buf := with.MustAppend(nil)
	var got OpenExecRunnerRequest
	if err := got.DecodeExact(buf); err != nil {
		t.Fatalf("decode: %v", err)
	}
	gm := got.Mode()
	if !got.ModePresent() || gm == nil || !gm.NoWorktree() || !gm.Inject() {
		t.Fatalf("mode = %+v present=%v", gm, got.ModePresent())
	}
}

func TestCapabilityWorktreeModeInAll(t *testing.T) {
	if Capability_WorktreeMode != 0x400000000 {
		t.Fatalf("worktree_mode = %#x", uint64(Capability_WorktreeMode))
	}
	if Capability_All&Capability_WorktreeMode == 0 {
		t.Fatal("all does not include worktree_mode")
	}
}
