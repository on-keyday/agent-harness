package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The server's warning on a resume reaches the result pane on both results an
// open comes back as: started detached, and ready to attach.
func TestOpenWarningIsShown(t *testing.T) {
	id := "ab" + strings.Repeat("0", 30)
	for name, msg := range map[string]any{
		"detached": SessionStartedMsg{TaskID: id},
		"attached": InteractiveReadyMsg{TaskID: id},
	} {
		a := New(Config{})
		a.client = &cli.Client{}
		a.termReleased = true // the attached open then stops at "terminal is busy"
		r := protocol.OpenInteractiveResponse{Status: protocol.OpenInteractiveStatus_Ok}
		r.TaskId.Id[0] = 0xab
		r.SetErrorMsg([]byte("cannot undo this"))
		a.client.KeepOpenWarning(&r)
		m, _ := a.Update(msg)
		if got := strings.Join(m.(*App).cmdresult.lines, "\n"); !strings.Contains(got, "resume ab000000: cannot undo this") {
			t.Errorf("%s: %q", name, got)
		}
	}
}
