package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

type attachCall struct {
	id     string
	mode   protocol.AttachMode
	render bool
}

// recordAttaches swaps attachSession for one that records its arguments.
func recordAttaches(t *testing.T) *[]attachCall {
	t.Helper()
	var got []attachCall
	old := attachSession
	t.Cleanup(func() { attachSession = old })
	attachSession = func(c *cli.Client, id string, mode protocol.AttachMode, r cli.Replay, render bool) tea.Cmd {
		got = append(got, attachCall{id, mode, render})
		return func() tea.Msg { return nil }
	}
	return &got
}

func renderGrid(p gridPane) GridModel {
	m := NewGridModel()
	m.panes = []gridPane{p}
	m.open = true
	m.client = &cli.Client{}
	m.SetSize(300, 30)
	return m
}

// `a` in the grid is a control attach drawn through vtgrid (rendered-attach
// spec §6); Enter and v stay the raw attach.
func TestGridAKeyAttachesRendered(t *testing.T) {
	got := recordAttaches(t)
	id := "aaaaaaaa"
	m, cmd := renderGrid(NewPaneStreamer(id, 24, 80)).Update(keyMsg("a"))
	if m.open || cmd == nil {
		t.Fatalf("a: grid open %v, cmd %v; want it closed with an attach", m.open, cmd)
	}
	_, _ = renderGrid(NewPaneStreamer(id, 24, 80)).Update(keyMsg("enter"))
	_, _ = renderGrid(NewPaneStreamer(id, 24, 80)).Update(keyMsg("v"))
	want := []attachCall{
		{id, protocol.AttachMode_Control, true},
		{id, protocol.AttachMode_Control, false},
		{id, protocol.AttachMode_View, false},
	}
	if len(*got) != len(want) {
		t.Fatalf("attaches %+v, want %+v", *got, want)
	}
	for i := range want {
		if (*got)[i] != want[i] {
			t.Fatalf("attach %d = %+v, want %+v", i, (*got)[i], want[i])
		}
	}
	// An event-stream pane has no terminal: a opens its chat, as Enter does.
	*got = nil
	_, cmd = renderGrid(NewStreamPane("bbbbbbbb")).Update(keyMsg("a"))
	if len(*got) != 0 || cmd == nil {
		t.Fatalf("a on a stream pane attached %+v", *got)
	}
	if _, ok := cmd().(GridOpenChatMsg); !ok {
		t.Fatal("a on a stream pane does not open its chat")
	}
}

func TestGridHintNamesRenderedAttach(t *testing.T) {
	v := renderGrid(NewPaneStreamer("aaaaaaaa", 24, 80)).View()
	if !strings.Contains(v, "a:attach (rendered)") {
		t.Fatalf("the grid's key line does not name a:\n%s", v)
	}
}

// The command line's session attach and attached session new carry --render.
func TestCmdlineCarriesRender(t *testing.T) {
	got := recordAttaches(t)
	a := New(Config{DefaultRepo: "/r"})
	a.client = &cli.Client{}
	id := strings.Repeat("ab", 16)
	a.tasksByID[id] = protocol.TaskInfo{}
	_ = (tuiVerbs{a}).SessionAttach(verb.SessionAction{TaskID: id, Render: true})
	_ = (tuiVerbs{a}).SessionAttach(verb.SessionAction{TaskID: id})
	if len(*got) != 2 || !(*got)[0].render || (*got)[1].render {
		t.Fatalf("session attach renders %+v, want true then false", *got)
	}

	var opens []bool
	oldA, oldX := openAttachedSession, openX11Session
	t.Cleanup(func() { openAttachedSession, openX11Session = oldA, oldX })
	openAttachedSession = func(c *cli.Client, repo string, sel cli.SelectorOpts, extraArgs []string, resumeTaskID string, auth Authority, capsOverride, conv, exact bool, agent string, rm cli.RunModeFlags, render bool) tea.Cmd {
		opens = append(opens, render)
		return nil
	}
	openX11Session = func(c *cli.Client, repo string, sel cli.SelectorOpts, retryUnpinned bool, extraArgs []string, resumeTaskID string, displayN int, forwardID int, program *tea.Program, auth Authority, capsOverride, conv, exact bool, agent string, rm cli.RunModeFlags, render bool) tea.Cmd {
		opens = append(opens, render)
		return nil
	}
	_ = (tuiVerbs{a}).SessionNew(verb.SpawnAction{Repo: "/r", Render: true})
	_ = (tuiVerbs{a}).SessionNew(verb.SpawnAction{Repo: "/r", Render: true, X11: true})
	_ = (tuiVerbs{a}).SessionNew(verb.SpawnAction{Repo: "/r"})
	if len(opens) != 3 || !opens[0] || !opens[1] || opens[2] {
		t.Fatalf("session new renders %v, want true, true, false", opens)
	}
}

// The handover runs the splice the Ready message asks for.
func TestReadyMessageCarriesRenderToTheSplice(t *testing.T) {
	a := New(Config{})
	ex := a.interactiveExecFor(InteractiveReadyMsg{Render: true})
	if !ex.render {
		t.Fatal("the splice does not render although the open asked")
	}
	if a.interactiveExecFor(InteractiveReadyMsg{}).render {
		t.Fatal("a raw open renders")
	}
}
