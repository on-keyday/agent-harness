package tui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func taskWithArgs(profile string, args ...string) *protocol.TaskInfo {
	t := &protocol.TaskInfo{Status: protocol.TaskStatus_Succeeded}
	t.SetAgentProfile([]byte(profile))
	t.ExtraArgs = protocol.AgentArgsFromStrings(args)
	return t
}

// r resumes with the args the task's run was opened with, but only under the
// task's own agent: a sandbox wrapper flag is an unknown option to another.
func TestResumeArgsFollowTheTasksOwnAgent(t *testing.T) {
	task := taskWithArgs("sandbox-claude", "--toolchain=go", "--history-window")
	want := []string{"--toolchain=go", "--history-window"}
	for _, agent := range []string{"", "sandbox-claude"} {
		if got := resumeArgs(task, agent); !reflect.DeepEqual(got, want) {
			t.Errorf("resumeArgs(agent=%q) = %q, want %q", agent, got, want)
		}
	}
	if got := resumeArgs(task, "claude"); got != nil {
		t.Errorf("resumeArgs under another agent = %q, want none", got)
	}
	if got := resumeArgs(nil, ""); got != nil {
		t.Errorf("resumeArgs(nil) = %q", got)
	}
}

// y's line must parse, through the TUI's own command line, back into the
// resume r sends: same task, agent, runner, conversation and args — including
// an arg the splitter would otherwise break apart.
func TestResumeEditLineParsesBackToTheResume(t *testing.T) {
	task := taskWithArgs("sandbox-claude", "--toolchain=go", "--add-dir", "/a dir/it's")
	id := strings.Repeat("ab", 16)
	pin, err := protocol.RunnerIDFromHex(strings.Repeat("cd", 16))
	if err != nil {
		t.Fatal(err)
	}
	line := resumeEditLine(task, id, pin)
	act, err := ParseCommand(line, "repo")
	if err != nil {
		t.Fatalf("ParseCommand(%q): %v", line, err)
	}
	sa := act.(verb.SpawnAction)
	if sa.ResumeTaskID != id || !sa.ResumeConversation || sa.Agent != "sandbox-claude" || sa.Runner != pin.Hex() {
		t.Errorf("line %q parsed to resume=%q conv=%v agent=%q runner=%q", line, sa.ResumeTaskID, sa.ResumeConversation, sa.Agent, sa.Runner)
	}
	if want := task.ExtraArgs.AsStrings(); !reflect.DeepEqual(sa.ExtraArgs, want) {
		t.Errorf("line %q parsed args %q, want %q", line, sa.ExtraArgs, want)
	}
	// No connected runner: no pin, so the server places it.
	if line := resumeEditLine(task, id, protocol.RunnerID{}); strings.Contains(line, "--runner") {
		t.Errorf("an unpinned line names a runner: %q", line)
	}
}

// The background form's resume shows the task's args, and sends what the
// field holds after the operator edits it.
func TestBgFormResumePrefillsAgentArgs(t *testing.T) {
	m := NewBgForm()
	task := taskWithArgs("sandbox-pi", "--toolchain=go", "--memory-seed=/m e")
	m.OpenResume(*task, strings.Repeat("ab", 16), true, protocol.RunnerID{})
	got, err := m.ExtraArgs()
	if err != nil {
		t.Fatal(err)
	}
	if want := task.ExtraArgs.AsStrings(); !reflect.DeepEqual(got, want) {
		t.Errorf("prefilled args = %q, want %q", got, want)
	}
	m.fields[bgFieldArgs].SetValue(m.fields[bgFieldArgs].Value() + " --history-window")
	if got, _ := m.ExtraArgs(); len(got) != 3 || got[2] != "--history-window" {
		t.Errorf("edited args = %q", got)
	}
	m.OpenNew("repo", "claude")
	if got, _ := m.ExtraArgs(); got != nil {
		t.Errorf("a new open starts with args %q", got)
	}
}

// The detail popup names the args, none included.
func TestDetailShowsExtraArgs(t *testing.T) {
	task := taskWithArgs("sandbox-claude", "--toolchain=go")
	if s := formatTaskDetail(*task, nil, nil); !strings.Contains(s, `extra args:    "--toolchain=go"`) {
		t.Errorf("detail lacks the args line:\n%s", s)
	}
	if s := formatTaskDetail(*taskWithArgs("claude"), nil, nil); !strings.Contains(s, "extra args:    none") {
		t.Errorf("detail lacks the none line:\n%s", s)
	}
}
