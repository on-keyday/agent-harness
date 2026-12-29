package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Roots-file spec D10: the background form's worktree and inject fields,
// read as the pty field is: default sends nothing.
func TestBgFormLayoutFields(t *testing.T) {
	for _, c := range []struct {
		worktree, inject string
		want             cli.RunModeFlags
		bad              string
	}{
		{"", "default", cli.RunModeFlags{}, ""},
		{"off", "", cli.RunModeFlags{WorktreeSet: true}, ""},
		{"on", "off", cli.RunModeFlags{WorktreeSet: true, Worktree: true, InjectSet: true}, ""},
		{"maybe", "", cli.RunModeFlags{}, "worktree"},
		{"", "maybe", cli.RunModeFlags{}, "inject"},
	} {
		f := NewBgForm()
		f.OpenNew("/r", "claude")
		f.prompt.SetValue("triage")
		f.fields[bgFieldWorktree].SetValue(c.worktree)
		f.fields[bgFieldInject].SetValue(c.inject)
		flags, _, err := f.Values()
		if c.bad != "" {
			if err == nil || !strings.Contains(err.Error(), c.bad) {
				t.Fatalf("%q/%q: err %v, want a refusal naming %s", c.worktree, c.inject, err, c.bad)
			}
			continue
		}
		if err != nil || flags.WorktreeSet != c.want.WorktreeSet || flags.Worktree != c.want.Worktree ||
			flags.InjectSet != c.want.InjectSet || flags.Inject != c.want.Inject {
			t.Fatalf("%q/%q: %+v err %v", c.worktree, c.inject, flags, err)
		}
	}
}

// A resume offers the fields too; a switch of a running task does not (its
// directory is already made).
func TestBgFormLayoutFieldsInOrder(t *testing.T) {
	f := NewBgForm()
	f.OpenResume(protocol.TaskInfo{}, strings.Repeat("ab", 16), false, protocol.RunnerID{})
	if v := f.View(); !strings.Contains(v, "worktree:") || !strings.Contains(v, "inject:") {
		t.Fatalf("resume form lacks the fields:\n%s", v)
	}
	f.OpenSwitch(strings.Repeat("ab", 16))
	if v := f.View(); strings.Contains(v, "worktree:") {
		t.Fatalf("switch form offers a worktree:\n%s", v)
	}
}

func TestScheduleFormLayout(t *testing.T) {
	f := scheduleForm(t)
	f.fields[bgFieldWorktree].SetValue("off")
	args, err := f.ScheduleArgs(identityResolve)
	if err != nil {
		t.Fatal(err)
	}
	if j := strings.Join(args, " "); !strings.Contains(j, "--no-worktree") || strings.Contains(j, "inject") {
		t.Fatalf("args %q", args)
	}
	if _, err := verb.ParseCmdScheduleNew(verb.TUI, args, nil); err != nil {
		t.Fatalf("the shared parser refuses %q: %v", args, err)
	}
	// An edit prefills the stored choice and sends only a change.
	e := NewBgForm()
	e.OpenScheduleEdit(strings.Repeat("cd", 16), cli.ScheduleForm{Cron: "@daily", Kind: "interactive", Worktree: "off"}, Authority{})
	if got := e.fields[bgFieldWorktree].Value(); got != "off" {
		t.Fatalf("worktree prefill %q", got)
	}
	if got := e.fields[bgFieldInject].Value(); got != "default" {
		t.Fatalf("inject prefill %q", got)
	}
	e.fields[bgFieldInject].SetValue("off")
	ea, err := e.ScheduleEditArgs()
	if err != nil || !strings.Contains(strings.Join(ea, " "), "--no-inject") || strings.Contains(strings.Join(ea, " "), "worktree") {
		t.Fatalf("edit args %q err %v", ea, err)
	}
}

func modedRunner(t *testing.T) protocol.RunnerInfo {
	t.Helper()
	var r protocol.RunnerInfo
	roots := []protocol.AllowedRoot{{}, {}}
	roots[0].SetPath([]byte("/a"))
	roots[1].SetPath([]byte("/b"))
	r.AllowedRoots = roots
	r.AllowedRootsLen = 2
	var w, n protocol.TaskWorkMode
	w.SetInject(true)
	n.SetNoWorktree(true)
	r.SetRootModesPresent(true)
	if !r.SetRootModes([]protocol.TaskWorkMode{w, n}) {
		t.Fatal("SetRootModes refused")
	}
	return r
}

func TestRunnerRootsMarked(t *testing.T) {
	r := modedRunner(t)
	if d := formatRunnerDetail(r, nil); !strings.Contains(d, "/b [no-worktree]") || !strings.Contains(d, "/a [skills]") {
		t.Fatalf("detail roots:\n%s", d)
	}
	r.AllowedRoots = r.AllowedRoots[1:]
	r.AllowedRootsLen = 1
	modes := (*r.RootModes())[1:]
	r.SetRootModes(modes)
	if got := runnerRootsCell(r); got != "/b [no-worktree]" {
		t.Fatalf("roots cell %q", got)
	}
}
