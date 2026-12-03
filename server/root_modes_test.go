package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

func helloWithRoots(paths []string, modes []protocol.TaskWorkMode) protocol.RunnerHello {
	var h protocol.RunnerHello
	roots := make([]protocol.AllowedRoot, len(paths))
	for i, p := range paths {
		roots[i].SetPath([]byte(p))
	}
	h.SetAllowedRoots(roots)
	if modes != nil {
		h.SetRootModesPresent(true)
		h.SetRootModes(modes)
	}
	return h
}

func workMode(noWorktree, inject bool) protocol.TaskWorkMode {
	var m protocol.TaskWorkMode
	m.SetNoWorktree(noWorktree)
	m.SetInject(inject)
	return m
}

func TestRegistryKeepsRootModes(t *testing.T) {
	h := helloWithRoots([]string{"/a", "/b"}, []protocol.TaskWorkMode{workMode(false, true), workMode(true, false)})
	e := runnerEntryFromHello(objproto.ConnectionID{}, h, 1, time.Now())
	if m, ok := e.rootMode("/b"); !ok || !m.NoWorktree() || m.Inject() {
		t.Fatalf("rootMode(/b) = %+v, %v", m, ok)
	}
	if _, ok := e.rootMode("/c"); ok {
		t.Fatal("a repo that is no root has a mode")
	}
}

// Roots-file spec D5: an old runner's hello registers, with no per-root modes.
func TestOldHelloHasNoRootModes(t *testing.T) {
	e := runnerEntryFromHello(objproto.ConnectionID{}, helloWithRoots([]string{"/a"}, nil), 1, time.Now())
	if e.RootModes != nil {
		t.Fatalf("RootModes = %v for a hello without them", e.RootModes)
	}
	if _, ok := e.rootMode("/a"); ok {
		t.Fatal("an old runner's root has a mode")
	}
}

func TestRunnerInfoCarriesRootModesOnlyWhenDeclared(t *testing.T) {
	e := runnerEntryFromHello(objproto.ConnectionID{}, helloWithRoots([]string{"/a"}, []protocol.TaskWorkMode{workMode(true, true)}), 1, time.Now())
	e.Conn = &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-1")}
	info := toRunnerInfo(*e)
	if m := info.RootModes(); !info.RootModesPresent() || m == nil || !(*m)[0].NoWorktree() {
		t.Fatalf("runner info root modes = %v", m)
	}
	old := runnerEntryFromHello(objproto.ConnectionID{}, helloWithRoots([]string{"/a"}, nil), 1, time.Now())
	old.Conn = e.Conn
	if info := toRunnerInfo(*old); info.RootModesPresent() {
		t.Fatal("an old runner's info declares root modes")
	}
}
