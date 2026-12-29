package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli/workspace"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Roots-reload spec R9: runner_updated refreshes the runners without taking
// the workspace retry, which belongs to a runner coming back.
func TestRunnerUpdatedRefreshesWithoutConsumingRetry(t *testing.T) {
	a := New(Config{})
	a.SetWorkspace(&workspace.Workspace{Name: "default"})
	a.Update(SessionStartedMsg{Err: errNoRunnerForTest})
	if !a.workspaceRetryOnRunner {
		t.Fatal("setup: retry not armed")
	}
	_, cmd := a.Update(RunnerEventMsg{Event: protocol.RunnerStatusEvent{Kind: protocol.StatusEventKind_RunnerUpdated}})
	if cmd == nil {
		t.Error("runner_updated did not refresh the snapshot")
	}
	if !a.workspaceRetryOnRunner {
		t.Error("runner_updated consumed the workspace retry")
	}
}

func erroredRunner(t *testing.T) protocol.RunnerInfo {
	t.Helper()
	r := modedRunner(t)
	r.SetRootsFileErrorPresent(true)
	r.SetRootsFileError([]byte("roots file: unexpected EOF"))
	return r
}

// R4: the reason in the runner detail, a mark on the runner row; neither
// without one.
func TestRunnerRootsFileErrorShown(t *testing.T) {
	r := erroredRunner(t)
	if d := formatRunnerDetail(r, nil); !strings.Contains(d, "roots file:") || !strings.Contains(d, "unexpected EOF") {
		t.Fatalf("detail:\n%s", d)
	}
	if c := runnerRootsCell(r); !strings.HasPrefix(c, "! ") {
		t.Fatalf("roots cell %q, want the mark", c)
	}
	clean := modedRunner(t)
	if d := formatRunnerDetail(clean, nil); strings.Contains(d, "roots file:") {
		t.Fatalf("a runner without an error shows one:\n%s", d)
	}
	if c := runnerRootsCell(clean); strings.HasPrefix(c, "!") {
		t.Fatalf("a runner without an error is marked: %q", c)
	}
}

// Agents-reload spec §5.5: the agents file's reason, and the same mark.
func TestRunnerAgentsFileErrorShown(t *testing.T) {
	r := modedRunner(t)
	r.SetAgentsFileErrorPresent(true)
	r.SetAgentsFileError([]byte("agents file: unexpected EOF"))
	if d := formatRunnerDetail(r, nil); !strings.Contains(d, "agents file:   not reread — agents file: unexpected EOF") || strings.Contains(d, "roots file:") {
		t.Fatalf("detail:\n%s", d)
	}
	if c := runnerRootsCell(r); !strings.HasPrefix(c, "! ") {
		t.Fatalf("roots cell %q, want the mark", c)
	}
	if d := formatRunnerDetail(modedRunner(t), nil); strings.Contains(d, "agents file:") {
		t.Fatalf("a runner without an error shows one:\n%s", d)
	}
}
