package cli

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The host log's header is the result line every surface prints (CLI, TUI,
// WebUI): it carries the note when another runner answered.
func TestHostLogHeaderSaysAnotherRunnerAnswered(t *testing.T) {
	var a protocol.ReadRunnerAnswer
	if h := FormatHostLogHeader("runner x", HostLogSnapshot{Note: otherRunnerNote(a)}); strings.Contains(h, "offline") {
		t.Fatalf("own runner: header %q carries the note", h)
	}
	a.SetOtherRunner(true)
	a.SetAsked([]protocol.RunnerID{runnerIDFromByte(0xab)})
	if h := FormatHostLogHeader("runner x", HostLogSnapshot{Note: otherRunnerNote(a)}); !strings.Contains(h, "abababab answered in its place") {
		t.Fatalf("other runner: header %q lacks the note naming it", h)
	}
}

func runnerIDFromByte(b byte) protocol.RunnerID {
	var id protocol.RunnerID
	for i := range id.Id {
		id.Id[i] = b
	}
	return id
}

// The note names the runners asked, or counts them for a caller not shown
// runners; a merged row names its runner the same way.
func TestOtherRunnerNoteNamesWhoWasAsked(t *testing.T) {
	var a protocol.ReadRunnerAnswer
	a.SetOtherRunner(true)
	a.SetAsked([]protocol.RunnerID{runnerIDFromByte(0x11), runnerIDFromByte(0x22)})
	if n := otherRunnerNote(a); !strings.Contains(n, "asked 2 runners") || !strings.Contains(n, "11111111, 22222222") {
		t.Fatalf("note %q, want both runners named", n)
	}
	a.SetAsked([]protocol.RunnerID{{}, {}})
	if n := otherRunnerNote(a); !strings.Contains(n, "asked 2 runners") || strings.Contains(n, "00000000") {
		t.Fatalf("withheld note %q, want a count and no identity", n)
	}

	var s protocol.TranscriptSession
	s.SetAgent([]byte("claude"))
	s.SetId([]byte("s1"))
	if row := TranscriptSessionRow(s); strings.Contains(row, "runner=") {
		t.Fatalf("row %q from the task's own runner names one", row)
	}
	s.SetRunnerPresent(true)
	s.SetRunnerIndex(1)
	s.SetRunner(runnerIDFromByte(0x22))
	if row := TranscriptSessionRow(s); !strings.HasSuffix(row, "runner=22222222") {
		t.Fatalf("row %q, want runner=22222222", row)
	}
	s.SetRunner(protocol.RunnerID{})
	if row := TranscriptSessionRow(s); !strings.HasSuffix(row, "runner=#2") {
		t.Fatalf("withheld row %q, want runner=#2", row)
	}
}

// Every read's refusal for several candidate runners says why, not a number.
func TestRunnerAmbiguousIsExplained(t *testing.T) {
	for _, err := range []error{
		transcriptStatusError("ls", protocol.TranscriptStatus_RunnerAmbiguous, nil),
		hostLogStatusError("runner log", protocol.HostLogStatus_RunnerAmbiguous, nil),
		openFileTransferStatusError(protocol.OpenFileTransferStatus_RunnerAmbiguous, protocol.DataRoutes{}),
		listFilesStatusError(protocol.ListFilesStatus_RunnerAmbiguous, protocol.DataRoutes{}),
	} {
		if err == nil || !strings.Contains(err.Error(), runnerAmbiguousText) {
			t.Errorf("error %v does not explain runner_ambiguous", err)
		}
	}
}

func TestJoinNotes(t *testing.T) {
	if got := joinNotes("", "a", "", "b"); got != "a; b" {
		t.Fatalf("joinNotes = %q", got)
	}
}
