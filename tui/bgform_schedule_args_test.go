package tui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli/verb"
)

// A new schedule's agent args field becomes one --agent-arg per arg, which
// the shared `schedule new` parser reads back as the same list.
func TestScheduleArgsCarryAgentArgs(t *testing.T) {
	f := scheduleForm(t)
	f.fields[bgFieldArgs].SetValue(`--toolchain=go '--rcfile=/a b'`)
	args, err := f.ScheduleArgs(identityResolve)
	if err != nil {
		t.Fatal(err)
	}
	act, err := verb.ParseCmdScheduleNew(verb.TUI, args, nil)
	if err != nil {
		t.Fatalf("the shared parser refuses %q: %v", args, err)
	}
	if got, want := act.ExtraArgs, []string{"--toolchain=go", "--rcfile=/a b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("parsed args %q, want %q", got, want)
	}
	f.fields[bgFieldArgs].SetValue(`'unclosed`)
	if _, err := f.ScheduleArgs(identityResolve); err == nil || !strings.Contains(err.Error(), "agent args") {
		t.Errorf("an unparsable args field: %v", err)
	}
}

// An edit shows the stored args, sends nothing for them untouched, replaces
// them when changed, and empties them with --no-agent-args.
func TestScheduleEditAgentArgs(t *testing.T) {
	id := strings.Repeat("ab", 16)
	m := NewBgForm()
	m.OpenScheduleEdit(id, editForm(), editAuth(t))
	if got := m.fields[bgFieldArgs].Value(); got != "--x" {
		t.Fatalf("prefill %q, want --x", got)
	}
	inOrder := false
	for _, f := range m.order() {
		inOrder = inOrder || f == bgFieldArgs
	}
	if !inOrder {
		t.Fatal("the agent args field is not in an edit's Tab order")
	}
	if args, err := m.ScheduleEditArgs(); err != nil || !reflect.DeepEqual(args, []string{id}) {
		t.Fatalf("untouched: %q %v", args, err)
	}
	m.fields[bgFieldArgs].SetValue("--x --history-window")
	args, err := m.ScheduleEditArgs()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(args[1:], " "); got != "--agent-arg --x --agent-arg --history-window" {
		t.Errorf("changed: %q", got)
	}
	m.fields[bgFieldArgs].SetValue("")
	if args, err = m.ScheduleEditArgs(); err != nil || strings.Join(args[1:], " ") != "--no-agent-args" {
		t.Errorf("emptied: %q %v", args, err)
	}
}
