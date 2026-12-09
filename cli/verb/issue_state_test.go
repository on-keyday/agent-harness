package verb

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestIssueStateFilterWords(t *testing.T) {
	// Every word the state column can print parses, and admits exactly the
	// issues printed with it: the filter and the column cannot spell a state
	// differently.
	for _, s := range issueStates() {
		for _, r := range issueCloseReasons() {
			if s != protocol.IssueState_Closed && r != protocol.IssueCloseReason_None {
				continue
			}
			w := IssueStateWord(s, r)
			f, err := ParseIssueStateFilter(w)
			if err != nil {
				t.Fatalf("%q: %v", w, err)
			}
			if !f.Admits(s, r) || f.String() != w {
				t.Errorf("%q: admits %v, String %q", w, f.Admits(s, r), f.String())
			}
		}
	}
	want := "all open running closed closed:none closed:task_succeeded closed:task_failed closed:task_cancelled closed:dropped closed:unfinished"
	if got := strings.Join(IssueStateWords(), " "); got != want {
		t.Errorf("words = %q, want %q", got, want)
	}
}

func TestIssueStateFilterAdmits(t *testing.T) {
	cases := []struct {
		filter string
		state  protocol.IssueState
		reason protocol.IssueCloseReason
		want   bool
	}{
		{"all", protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped, true},
		{"open", protocol.IssueState_Open, protocol.IssueCloseReason_None, true},
		{"open", protocol.IssueState_Running, protocol.IssueCloseReason_None, false},
		{"closed", protocol.IssueState_Closed, protocol.IssueCloseReason_TaskFailed, true},
		{"closed:task_failed", protocol.IssueState_Closed, protocol.IssueCloseReason_TaskFailed, true},
		{"closed:task_failed", protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped, false},
		{"open,running", protocol.IssueState_Running, protocol.IssueCloseReason_None, true},
		{"open, closed:dropped", protocol.IssueState_Closed, protocol.IssueCloseReason_Dropped, true},
		{"open, closed:dropped", protocol.IssueState_Closed, protocol.IssueCloseReason_TaskSucceeded, false},
	}
	for _, c := range cases {
		f, err := ParseIssueStateFilter(c.filter)
		if err != nil {
			t.Fatalf("%q: %v", c.filter, err)
		}
		if got := f.Admits(c.state, c.reason); got != c.want {
			t.Errorf("%q admits %v/%v = %v, want %v", c.filter, c.state, c.reason, got, c.want)
		}
	}
}

func TestIssueStateFilterRefuses(t *testing.T) {
	for _, bad := range []string{"", "Open", "done", "closed:", "closed:exploded", "running:dropped", "all,open", "open,"} {
		if _, err := ParseIssueStateFilter(bad); err == nil {
			t.Errorf("%q parsed, want an error", bad)
		}
	}
	_, err := ParseIssueStateFilter("done")
	if err == nil || !strings.Contains(err.Error(), "closed:dropped") {
		t.Errorf("the error lists the words: %v", err)
	}
}

func TestIssueStateChoicesCycle(t *testing.T) {
	var got []string
	f := IssueStateFilter{}
	for i := 0; i < 5; i++ {
		got = append(got, f.String())
		f = f.Next()
	}
	if strings.Join(got, " ") != "all open running closed all" {
		t.Errorf("cycle = %v", got)
	}
	odd, _ := ParseIssueStateFilter("open,running")
	if !odd.Next().IsAll() {
		t.Errorf("a filter that is no choice steps to all, got %s", odd.Next())
	}
}

func TestIssueLsStateFlag(t *testing.T) {
	// The flag reaches the action on every surface's parser, and a bad word is
	// refused at the parse.
	for _, sf := range []Surface{CLI, TUI, WebUI} {
		a, err := ParseCmdIssueLs(sf, []string{"--state", "closed:dropped"}, nil)
		if err != nil {
			t.Fatalf("%v: %v", sf, err)
		}
		if a.State.String() != "closed:dropped" {
			t.Errorf("%v: State = %s", sf, a.State)
		}
		if _, err := ParseCmdIssueLs(sf, []string{"--state", "done"}, nil); err == nil {
			t.Errorf("%v: --state done parsed", sf)
		}
		a, err = ParseCmdIssueLs(sf, nil, nil)
		if err != nil || !a.State.IsAll() {
			t.Errorf("%v: no --state = %s, %v; want all", sf, a.State, err)
		}
	}
}
