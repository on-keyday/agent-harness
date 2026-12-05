//go:build linux

package main

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

func TestHangupScansAfterTheAgentStops(t *testing.T) { // review 3, I2
	m := manifest(t, `trap 'sleep 0.1; echo late > late.txt; exit 0' HUP; while :; do sleep 0.05; done`)
	c, _ := guest(t, m)
	time.Sleep(300 * time.Millisecond)
	go sandboxvm.WriteFrame(c, sandboxvm.FrameHangup, nil)
	fs := collect(t, c)
	found := false
	for _, f := range fs {
		if f.t == sandboxvm.FrameSyncFile {
			var s sandboxvm.SyncFile
			s.Decode(f.p)
			found = found || s.Path == "late.txt"
		}
	}
	if !found {
		t.Fatal("a file the agent wrote in its hangup handler was not synced")
	}
}
