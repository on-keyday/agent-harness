package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The listing cuts a long prompt for one table row. A cut by bytes landed inside
// a Japanese character and printed invalid UTF-8.
func TestWriteRestorableCutsAPromptByCharacters(t *testing.T) {
	long := strings.Repeat("あ", 60)
	var out bytes.Buffer
	WriteRestorable([]RestorableTask{{TaskID: "a", PrunedAt: time.Unix(1, 0), CreatedAt: time.Unix(0, 0), RepoPath: "/r", Prompt: long}},
		protocol.RestoreWALStatus_Ok, &out)
	if !utf8.Valid(out.Bytes()) {
		t.Fatalf("invalid UTF-8 in the listing: %q", out.String())
	}
	if want := strings.Repeat("あ", 48) + "…"; !strings.Contains(out.String(), want) {
		t.Fatalf("want the first 48 characters then an ellipsis, got %q", out.String())
	}
	short := strings.Repeat("あ", 48)
	out.Reset()
	WriteRestorable([]RestorableTask{{TaskID: "a", PrunedAt: time.Unix(1, 0), CreatedAt: time.Unix(0, 0), RepoPath: "/r", Prompt: short}},
		protocol.RestoreWALStatus_Ok, &out)
	if strings.Contains(out.String(), "…") {
		t.Fatalf("a 48-character prompt must not be cut: %q", out.String())
	}
}
