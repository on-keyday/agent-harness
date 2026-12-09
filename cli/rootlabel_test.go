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

// Roots-file spec: a root that differs from the defaults (a worktree,
// injecting) is marked; a runner that declared no modes marks nothing.
func TestRootLabel(t *testing.T) {
	for _, c := range []struct {
		mode *protocol.TaskWorkMode
		want string
	}{
		{nil, "/r"},
		{workMode(false, true), "/r"},
		{workMode(true, false), "/r [no-worktree]"},
		{workMode(false, false), "/r [no-skills]"},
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
	if !strings.Contains(out.String(), "roots=/a,/b [no-worktree]") {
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
