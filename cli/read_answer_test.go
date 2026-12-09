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
	if h := FormatHostLogHeader("runner x", HostLogSnapshot{Note: otherRunnerNote(a)}); strings.Contains(h, OtherRunnerNote) {
		t.Fatalf("own runner: header %q carries the note", h)
	}
	a.SetOtherRunner(true)
	if h := FormatHostLogHeader("runner x", HostLogSnapshot{Note: otherRunnerNote(a)}); !strings.Contains(h, OtherRunnerNote) {
		t.Fatalf("other runner: header %q lacks the note", h)
	}
}

// Every read's refusal for several candidate runners says why, not a number.
func TestRunnerAmbiguousIsExplained(t *testing.T) {
	for _, err := range []error{
		transcriptStatusError("ls", protocol.TranscriptStatus_RunnerAmbiguous, nil),
		hostLogStatusError("runner log", protocol.HostLogStatus_RunnerAmbiguous, nil),
		openFileTransferStatusError(protocol.OpenFileTransferStatus_RunnerAmbiguous),
		listFilesStatusError(protocol.ListFilesStatus_RunnerAmbiguous),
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
