package server

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func manyRestorables(n int, prompt string) []Restorable {
	out := make([]Restorable, 0, n)
	for i := 0; i < n; i++ {
		id := hex.EncodeToString([]byte(fmt.Sprintf("%016d", i)))
		out = append(out, Restorable{TaskID: id, PrunedAt: time.Unix(int64(1000-i), 0), CreatedAt: time.Unix(1, 0), RepoPath: "/r", Prompt: prompt})
	}
	return out
}

// An operator reaches every pruned task in the WAL; the answer is one control
// message, so it is bounded, and a bound that could not be met stayed silent.
func TestRestorableRowsAreBounded(t *testing.T) {
	cands := manyRestorables(500, strings.Repeat("あ", 5000))
	rows := restorableRows(cands, nil)
	if len(rows) != protocol.RestoreListMax {
		t.Fatalf("%d rows, want %d", len(rows), protocol.RestoreListMax)
	}
	resp := protocol.RestoreTasksResponse{}
	resp.SetCandidates(rows)
	n := len(resp.MustAppend(nil))
	if n > 32<<10 {
		t.Fatalf("the answer is %d bytes, over the 32 KiB a browser websocket reads", n)
	}
	for _, r := range rows {
		if !utf8.Valid(r.Prompt) || utf8.RuneCount(r.Prompt) != protocol.RestoreListPromptRunes {
			t.Fatalf("prompt cut wrongly: %d runes, valid=%v", utf8.RuneCount(r.Prompt), utf8.Valid(r.Prompt))
		}
	}
}

// The bound is applied after the caller's scope, so a scoped caller still gets
// its own newest rows when others' prunes are newer.
func TestRestorableRowsBoundFollowsScope(t *testing.T) {
	cands := manyRestorables(100, "p")
	mine := map[string]bool{cands[99].TaskID: true, cands[98].TaskID: true}
	rows := restorableRows(cands, mine)
	if len(rows) != 2 {
		t.Fatalf("a scoped caller got %d rows, want its 2", len(rows))
	}
}
