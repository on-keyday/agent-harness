package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcript"
)

// transcriptHelperSelf, set in a child's environment, makes this test binary
// the transcript helper: it runs exactly what cmd/harness-transcript runs
// (transcript.Serve on its stdio), so the runner's tests go through a real
// helper process — the pipe, the exit, the body that follows the line —
// without building one.
const transcriptHelperSelf = "HARNESS_TEST_TRANSCRIPT_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(transcriptHelperSelf) == "1" {
		if err := transcript.Serve(os.Stdin, os.Stdout, os.Getenv); err != nil {
			fmt.Fprintf(os.Stderr, "harness-transcript: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// selfHelper is this test binary as a transcript helper path.
func selfHelper(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// fakeHelper installs a shell script as the transcript helper.
func fakeHelper(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake")
	}
	p := filepath.Join(t.TempDir(), "harness-transcript")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A helper that cannot be found, that dies before answering, or that speaks
// another protocol version is a store_error that says which and why — never
// an empty list.
func TestTranscriptHelperFailuresAreStoreErrors(t *testing.T) {
	for _, tc := range []struct {
		name, helper string
		want         []string
	}{
		{"missing", "/nonexistent/harness-transcript", []string{"transcript helper not found", "make build"}},
		{"dies", fakeHelper(t, "echo 'boom: no such thing' >&2\nexit 3\n"), []string{"no answer", "exit status 3", "boom: no such thing"}},
		{"not json", fakeHelper(t, "echo hello\n"), []string{"not JSON"}},
		{"another version", fakeHelper(t, `echo '{"v":99,"status":"ok"}'`+"\n"), []string{"protocol version 99"}},
	} {
		f := newTranscriptFixture(t)
		f.s.TranscriptHelper = tc.helper
		res, rest := f.answer(t, f.req(protocol.TranscriptOp_Sessions, "", "", false))
		if res.Status != protocol.TranscriptStatus_StoreError || len(rest) != 0 {
			t.Errorf("%s: status %v, %d bytes; want store_error", tc.name, res.Status, len(rest))
		}
		for _, w := range tc.want {
			if !strings.Contains(string(res.Message), w) {
				t.Errorf("%s: message %q lacks %q", tc.name, res.Message, w)
			}
		}
	}
}

// A status this runner does not know is the helper's fault, not the store's.
func TestTranscriptHelperUnknownStatusIsInternalError(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.TranscriptHelper = fakeHelper(t, `echo '{"v":1,"status":"sideways","message":"m"}'`+"\n")
	res, _ := f.answer(t, f.req(protocol.TranscriptOp_Files, "s1", "", false))
	if res.Status != protocol.TranscriptStatus_InternalError || !strings.Contains(string(res.Message), "sideways") {
		t.Fatalf("status %v %q", res.Status, res.Message)
	}
}

// A get whose bytes end before the size the helper announced fails the
// transfer: the header already said ok, so a short stream is the only signal
// left, and the copy must not report success.
func TestTranscriptHelperShortBodyFailsTheTransfer(t *testing.T) {
	f := newTranscriptFixture(t)
	f.s.TranscriptHelper = fakeHelper(t, `printf '{"v":1,"status":"ok","size":10}\nabc'`+"\n")
	var buf bytes.Buffer
	err := f.s.writeTranscriptAnswer(context.Background(), f.req(protocol.TranscriptOp_Get, "s1", "f", false), &buf)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err %v, want io.ErrUnexpectedEOF", err)
	}
}

// Profiles that name only kinds the helper does not know answer as a runner
// with no store at all did when the stores were its own.
func TestTranscriptOnlyUnknownKindsNamesTheRestart(t *testing.T) {
	f := newTranscriptFixture(t)
	ps, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude", TranscriptStore: "nope"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.s.Profiles = ps
	res, _ := f.answer(t, f.req(protocol.TranscriptOp_Sessions, "", "", false))
	if res.Status != protocol.TranscriptStatus_StoreError || string(res.Message) != noTranscriptStoreMsg {
		t.Fatalf("status %v %q", res.Status, res.Message)
	}
}

// The startup check asks the helper which kinds it knows.
func TestTranscriptHelperKinds(t *testing.T) {
	t.Setenv(transcriptHelperSelf, "1") // the child inherits this process's environment
	got, err := TranscriptHelperKinds(context.Background(), selfHelper(t))
	if err != nil || strings.Join(got, ",") != strings.Join(transcript.Kinds, ",") {
		t.Fatalf("kinds %v err %v, want %v", got, err, transcript.Kinds)
	}
}

// An empty --transcript-helper is harness-transcript beside agent-runner.
func TestResolveTranscriptHelperDefaultIsBesideTheRunner(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(filepath.Dir(exe), TranscriptHelperName)
	if _, err := ResolveTranscriptHelper(""); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err %v, want one naming %s (no helper sits beside the test binary)", err, want)
	}
	if got, err := ResolveTranscriptHelper(exe); err != nil || got != exe {
		t.Fatalf("configured: %q %v", got, err)
	}
}
