package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func workMode(noWorktree, inject bool) *protocol.TaskWorkMode {
	var m protocol.TaskWorkMode
	m.SetNoWorktree(noWorktree)
	m.SetInject(inject)
	return &m
}

// Each root says whether it injects the skills ("skills", the runner row no
// longer carries a runner-wide +skills) and whether it lacks a worktree; a
// runner that declared no modes marks nothing here (RunnerRootLabels gives it
// its runner-wide flag).
func TestRootLabel(t *testing.T) {
	for _, c := range []struct {
		mode *protocol.TaskWorkMode
		want string
	}{
		{nil, "/r"},
		{workMode(false, true), "/r [skills]"},
		{workMode(true, false), "/r [no-worktree]"},
		{workMode(false, false), "/r"},
		{workMode(true, true), "/r [no-worktree+skills]"},
	} {
		if got := RootLabel("/r", c.mode); got != c.want {
			t.Errorf("RootLabel(%+v) = %q, want %q", c.mode, got, c.want)
		}
	}
}

func runnerWithModes(t *testing.T, roots []string, modes []protocol.TaskWorkMode) protocol.RunnerInfo {
	t.Helper()
	r := makeRunnerInfo("h", protocol.RunnerStatus_Idle, 1, roots, 0)
	if modes != nil {
		r.SetRootModesPresent(true)
		if !r.SetRootModes(modes) {
			t.Fatal("SetRootModes refused")
		}
	}
	return r
}

func TestLsTextMarksRoots(t *testing.T) {
	r := runnerWithModes(t, []string{"/a", "/b"}, []protocol.TaskWorkMode{*workMode(false, true), *workMode(true, false)})
	var out strings.Builder
	renderList(&protocol.ListResultBody{Runners: []protocol.RunnerInfo{r}, RunnersLen: 1}, listWanted{}, &out)
	if !strings.Contains(out.String(), "roots=/a [skills],/b [no-worktree]") {
		t.Fatalf("roots not marked:\n%s", out.String())
	}
}

func TestLsJSONRootModes(t *testing.T) {
	decode := func(r protocol.RunnerInfo) map[string]any {
		var buf bytes.Buffer
		renderListJSON(&protocol.ListResultBody{Runners: []protocol.RunnerInfo{r}, RunnersLen: 1}, listWanted{}, &buf)
		var doc struct {
			Runners []map[string]any `json:"runners"`
		}
		if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Runners[0]
	}
	with := decode(runnerWithModes(t, []string{"/a"}, []protocol.TaskWorkMode{*workMode(true, false)}))
	got, _ := json.Marshal(with["root_modes"])
	if string(got) != `[{"inject":false,"path":"/a","worktree":false}]` {
		t.Fatalf("root_modes = %s", got)
	}
	if _, ok := decode(runnerWithModes(t, []string{"/a"}, nil))["root_modes"]; ok {
		t.Fatal("a runner that declared no modes has root_modes")
	}
}

// roots= is a comma-separated list; a mark must not contain its separator.
func TestRootLabelHasNoListSeparator(t *testing.T) {
	for _, m := range []*protocol.TaskWorkMode{workMode(true, true), workMode(true, false), workMode(false, false)} {
		if strings.Contains(RootLabel("/r", m), ",") {
			t.Errorf("RootLabel(%+v) = %q contains ','", m, RootLabel("/r", m))
		}
	}
}

// Agents-reload spec §5.5: the same for its agents file, and both at once.
func TestLsAgentsFileError(t *testing.T) {
	r := runnerWithModes(t, []string{"/a"}, nil)
	r.SetAgentsFileErrorPresent(true)
	r.SetAgentsFileError([]byte(`agents file: unknown field "x"`))
	show := func(r protocol.RunnerInfo) string {
		lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{r}, RunnersLen: 1}
		var out strings.Builder
		renderList(lr, listWanted{}, &out)
		renderListTree(lr, listWanted{}, &out)
		renderListJSON(lr, listWanted{}, &out)
		return out.String()
	}
	got := show(r)
	if strings.Count(got, `agents_file_error="agents file: unknown field \"x\""`) != 2 ||
		!strings.Contains(got, `"agents_file_error":"agents file: unknown field \"x\""`) || strings.Contains(got, "roots_file_error") {
		t.Fatalf("got:\n%s", got)
	}
	r.SetRootsFileErrorPresent(true)
	r.SetRootsFileError([]byte("roots file: bad"))
	if got := show(r); !strings.Contains(got, "roots_file_error") || !strings.Contains(got, "agents_file_error") {
		t.Fatalf("both:\n%s", got)
	}
	if got := show(runnerWithModes(t, []string{"/a"}, nil)); strings.Contains(got, "agents_file_error") {
		t.Fatalf("shown for a runner without one:\n%s", got)
	}
}

// Roots-reload spec R4: a runner's failed reread shows on its row and in
// --json, and nothing shows without one.
func TestLsRootsFileError(t *testing.T) {
	r := runnerWithModes(t, []string{"/a"}, []protocol.TaskWorkMode{*workMode(false, true)})
	r.SetRootsFileErrorPresent(true)
	r.SetRootsFileError([]byte("roots file: unexpected EOF"))
	lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{r}, RunnersLen: 1}
	for _, render := range []func(*protocol.ListResultBody, io.Writer){func(l *protocol.ListResultBody, w io.Writer) { renderList(l, listWanted{}, w) }, func(l *protocol.ListResultBody, w io.Writer) { renderListTree(l, listWanted{}, w) }} {
		var out strings.Builder
		render(lr, &out)
		if !strings.Contains(out.String(), `roots_file_error="roots file: unexpected EOF"`) {
			t.Fatalf("row lacks the error:\n%s", out.String())
		}
	}
	var buf bytes.Buffer
	renderListJSON(lr, listWanted{}, &buf)
	if !strings.Contains(buf.String(), `"roots_file_error":"roots file: unexpected EOF"`) {
		t.Fatalf("json lacks the error: %s", buf.String())
	}
	clean := runnerWithModes(t, []string{"/a"}, nil)
	var out strings.Builder
	renderList(&protocol.ListResultBody{Runners: []protocol.RunnerInfo{clean}, RunnersLen: 1}, listWanted{}, &out)
	buf.Reset()
	renderListJSON(&protocol.ListResultBody{Runners: []protocol.RunnerInfo{clean}, RunnersLen: 1}, listWanted{}, &buf)
	if strings.Contains(out.String()+buf.String(), "roots_file_error") {
		t.Fatal("an error shown for a runner without one")
	}
}

// A runner from before per-root modes injects on every root or none: its
// runner-wide flag goes on each root, since its row no longer carries it.
func TestRunnerRootLabelsOfAnOldRunner(t *testing.T) {
	r := runnerWithModes(t, []string{"/a", "/b"}, nil)
	if got := RunnerRootLabels(r); got[0] != "/a" || got[1] != "/b" {
		t.Errorf("not injecting: %q", got)
	}
	r.SetSkillsInjected(true)
	if got := RunnerRootLabels(r); got[0] != "/a [skills]" || got[1] != "/b [skills]" {
		t.Errorf("injecting: %q", got)
	}
}

// The runner row's agent= no longer carries +skills: whether a task gets the
// skills depends on its root, which the roots say.
func TestLsRunnerRowAgentHasNoSkillsMark(t *testing.T) {
	r := runnerWithModes(t, []string{"/a"}, []protocol.TaskWorkMode{*workMode(false, true)})
	r.SetSkillsInjected(true)
	r.SetAgentBin([]byte("claude"))
	var out strings.Builder
	renderList(&protocol.ListResultBody{Runners: []protocol.RunnerInfo{r}, RunnersLen: 1}, listWanted{}, &out)
	if strings.Contains(out.String(), "+skills") || !strings.Contains(out.String(), "agent=claude ") {
		t.Fatalf("runner row:\n%s", out.String())
	}
}
