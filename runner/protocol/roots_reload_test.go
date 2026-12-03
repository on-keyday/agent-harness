package protocol

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func reloadRoots(n, pathLen int) ([]AllowedRoot, []TaskWorkMode) {
	var roots []AllowedRoot
	var modes []TaskWorkMode
	for i := 0; i < n; i++ {
		var r AllowedRoot
		p := fmt.Sprintf("/home/someone/workspace/r%02d-", i)
		r.SetPath([]byte(p + strings.Repeat("x", pathLen-len(p))))
		roots = append(roots, r)
		var m TaskWorkMode
		m.SetNoWorktree(i%2 == 1)
		m.SetInject(true)
		modes = append(modes, m)
	}
	return roots, modes
}

func runnerConfigMsg(t *testing.T, c RunnerConfig) []byte {
	t.Helper()
	var m RunnerMessage
	m.Kind = RunnerMessageType_RunnerConfig
	if !m.SetRunnerConfig(c) {
		t.Fatal("SetRunnerConfig refused")
	}
	b, err := m.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Reload spec §5.3: the runner's reread configuration, with and without the
// reason of a failed reread.
func TestRunnerConfigRoundTrip(t *testing.T) {
	roots, modes := reloadRoots(2, 30)
	for _, errText := range []string{"", strings.Repeat("e", 256)} {
		var c RunnerConfig
		c.MaxTasks = 24
		c.SetSkillsInjected(true)
		if !c.SetAllowedRoots(roots) || !c.SetRootModes(modes) {
			t.Fatal("setters refused")
		}
		if errText != "" {
			c.SetErrorPresent(true)
			c.SetError([]byte(errText))
		}
		var got RunnerMessage
		if err := got.DecodeExact(runnerConfigMsg(t, c)); err != nil {
			t.Fatal(err)
		}
		g := got.RunnerConfig()
		if g == nil || g.MaxTasks != 24 || !g.SkillsInjected() || len(g.AllowedRoots) != 2 || len(g.RootModes) != 2 ||
			!g.RootModes[1].NoWorktree() || g.ErrorPresent() != (errText != "") {
			t.Fatalf("decoded %+v", g)
		}
		if e := g.Error(); errText != "" && (e == nil || !bytes.Equal(*e, []byte(errText))) {
			t.Fatalf("error %v", e)
		}
	}
}

func TestRunnerInfoRootsFileError(t *testing.T) {
	var r RunnerInfo
	enc := func(r RunnerInfo) RunnerInfo {
		b, err := r.Append(nil)
		if err != nil {
			t.Fatal(err)
		}
		var out RunnerInfo
		if err := out.DecodeExact(b); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if e := enc(r); e.RootsFileErrorPresent() {
		t.Fatal("an absent error decodes present")
	}
	r.SetRootsFileErrorPresent(true)
	r.SetRootsFileError([]byte("roots file: bad"))
	g := enc(r)
	if !g.RootsFileErrorPresent() || g.RootsFileError() == nil || string(*g.RootsFileError()) != "roots file: bad" {
		t.Fatalf("decoded %+v", g.RootsFileError())
	}
}

// One datagram: the reread configuration for the roots the hello budget test
// registers with (TestPskAuthRequestRunnerAuthFitsDatagram), plus the longest
// reason, fits the udp floor the hello does.
func TestRunnerConfigFitsDatagram(t *testing.T) {
	roots, modes := reloadRoots(4, 56)
	var c RunnerConfig
	c.MaxTasks = 64
	c.SetAllowedRoots(roots)
	c.SetRootModes(modes)
	c.SetErrorPresent(true)
	c.SetError([]byte(strings.Repeat("e", 256)))
	if err := CheckControlMessage("udp", 1170, len(runnerConfigMsg(t, c))+1); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerUpdatedKindExists(t *testing.T) {
	if StatusEventKind_RunnerUpdated.String() == "" {
		t.Fatal("no runner_updated kind")
	}
}
