package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func rkViews() ([]cli.RunnerKeyView, []cli.RunnerDialView) {
	ts := time.Date(2026, 12, 2, 11, 30, 0, 0, time.UTC).UnixMilli()
	return []cli.RunnerKeyView{{Key: strings.Repeat("0a", 32), Prefix: "0a0a0a0a0a0a0a0a", Label: "lab", EnrolledBy: "operator",
			EnrolledAtMs: ts, Bound: []string{}, Runners: []string{"aa000000 h1"}}},
		[]cli.RunnerDialView{{ID: "00000007", KeyPrefix: "0a0a0a0a0a0a0a0a", State: "waiting", Candidates: []string{"h:7001"}, LastError: "dial refused"}}
}

func TestRunnerKeysModalListsKeysAndDials(t *testing.T) {
	m := NewRunnerKeysModal()
	m.SetSize(120, 30)
	m.Open(nil, nil)
	m.SetViews(rkViews())
	v := m.View()
	for _, want := range []string{
		"Enrolled keys", "(1)",
		"lab", "0a0a0a0a0a0a0a0a", "[unbound]", "1 runner", "aa000000 h1",
		"enrolled by operator · 2026-12-02 11:30 UTC",
		"Dial records", "waiting", "00000007", "lab (0a0a0a0a0a0a0a0a)", "h:7001", "dial refused",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("modal lacks %q:\n%s", want, v)
		}
	}
}

func TestRunnerKeysModalEmptyStates(t *testing.T) {
	m := NewRunnerKeysModal()
	m.SetSize(120, 30)
	m.Open(nil, nil)
	m.SetViews(nil, nil)
	v := m.View()
	for _, want := range []string{"Enrolled keys", "(0)", "press n to enroll", "Dial records", "press a to add"} {
		if !strings.Contains(v, want) {
			t.Errorf("empty modal lacks %q:\n%s", want, v)
		}
	}
}

// Unenroll asks plainly first; force is offered only after in_use, listing
// the runners on the key; an ok answer goes back to the list.
func TestRunnerKeysModalUnenrollForcesOnlyAfterInUse(t *testing.T) {
	m := NewRunnerKeysModal()
	m.SetSize(120, 30)
	m.Open(nil, nil)
	m.SetViews(rkViews())
	m.BeginRemove()
	if m.mode != rkConfirm || !strings.Contains(m.prompt, "unenroll") || m.force {
		t.Fatalf("first ask: mode=%v prompt=%q force=%v", m.mode, m.prompt, m.force)
	}
	req := m.Confirm()
	if req.kind != "unenroll" || req.force || req.ref != strings.Repeat("0a", 32) {
		t.Fatalf("first request must not force: %+v", req)
	}
	m.ApplyOffer(cli.ForceOffer{Text: "in use", NeedsForce: true, InTheWay: []string{"aa000000 h1"}})
	if m.mode != rkConfirm || !m.force || !strings.Contains(m.prompt, "aa000000 h1") {
		t.Fatalf("force offer: mode=%v force=%v prompt=%q", m.mode, m.force, m.prompt)
	}
	if req := m.Confirm(); !req.force {
		t.Fatalf("the second request forces: %+v", req)
	}
	m.ApplyOffer(cli.ForceOffer{Text: "unenrolled", OK: true})
	if m.mode != rkList {
		t.Fatalf("ok returns to the list, mode=%v", m.mode)
	}
}

func TestRunnerKeysModalDialFormNeedsAKey(t *testing.T) {
	m := NewRunnerKeysModal()
	m.SetSize(120, 30)
	m.Open(nil, nil)
	m.SetViews(nil, nil)
	m.OpenDialForm()
	m.cands.SetValue("h:7001")
	if p := m.formProblem(); !strings.Contains(p, "key") {
		t.Fatalf("a dial record without a key must be refused: %q", p)
	}
	m.SetViews(rkViews())
	m.OpenDialForm()
	m.cands.SetValue("h:7001")
	if p := m.formProblem(); p != "" {
		t.Fatalf("with a key: %q", p)
	}
	if req := m.formRequest(); req.kind != "dial add" || req.ref != strings.Repeat("0a", 32) {
		t.Fatalf("dial add request: %+v", req)
	}
}

// Kick, from the runners table: a plain ask, then force only after in_use,
// listing the runner's tasks.
func TestRunnerKickAsksForceOnlyAfterInUse(t *testing.T) {
	a := &App{cmdresult: NewCmdResult()}
	r := protocol.RunnerInfo{Id: protocol.RunnerID{Id: [16]byte{0xaa}}}
	r.SetHostname([]byte("h1"))
	a.askKick(r)
	if a.kickAsk == nil || a.kickAsk.force || !strings.Contains(a.kickAsk.prompt, "h1") {
		t.Fatalf("first ask: %+v", a.kickAsk)
	}
	a.applyKickOffer(RunnerOfferMsg{Kind: "kick", Ref: a.kickAsk.ref, Offer: cli.ForceOffer{Text: "in use", NeedsForce: true, InTheWay: []string{"bb00"}}})
	if a.kickAsk == nil || !a.kickAsk.force || !strings.Contains(a.kickAsk.prompt, "bb00") {
		t.Fatalf("force ask: %+v", a.kickAsk)
	}
	a.applyKickOffer(RunnerOfferMsg{Kind: "kick", Offer: cli.ForceOffer{Text: "left", OK: true}})
	if a.kickAsk != nil {
		t.Fatalf("an answer that needs no force ends the question: %+v", a.kickAsk)
	}
}

// The dial form chooses the relay from the records that exist, as the dial-once form chooses a
// route from the runners: nothing to type. Every record is offered, a relayed one too (a
// chain), and that choice says which record it goes through itself.
func TestRunnerKeysModalDialFormChoosesTheRelayRecord(t *testing.T) {
	m := NewRunnerKeysModal()
	m.SetSize(120, 30)
	m.Open(nil, nil)
	keys, _ := rkViews()
	dials := []cli.RunnerDialView{
		{ID: "0000000a", Label: "lab-host", KeyPrefix: "0a0a0a0a0a0a0a0a", State: "connected", Candidates: []string{"h:7001"}},
		{ID: "0000000b", KeyPrefix: "0a0a0a0a0a0a0a0a", State: "waiting", Candidates: []string{"g:7541"}, ViaRecord: "0000000a"},
		{ID: "0000000c", Label: "other", KeyPrefix: "0a0a0a0a0a0a0a0a", State: "connected", Candidates: []string{"o:7001"}},
	}
	m.SetViews(keys, dials)
	m.OpenDialForm()
	m.cands.SetValue("192.0.2.5:7541")
	if r := m.formRequest(); r.viaRecord != "" {
		t.Fatalf("default is direct, got relay %q", r.viaRecord)
	}
	if !strings.Contains(m.View(), "relay") || !strings.Contains(m.View(), "direct") {
		t.Fatalf("the form does not show the relay row:\n%s", m.View())
	}
	m.row = 3 // the relay row
	var seen []string
	for i := 0; i < 4; i++ {
		m.UpdateForm(tea.KeyMsg{Type: tea.KeyRight})
		seen = append(seen, m.formRequest().viaRecord)
		if v := m.View(); i == 1 && !strings.Contains(v, "through the runner of 0000000b, itself via 0000000a") {
			t.Fatalf("the relayed record's choice does not say what it goes through:\n%s", v)
		}
	}
	if strings.Join(seen, ",") != "0000000a,0000000b,0000000c," {
		t.Fatalf("right cycles %v, want all three records (the relayed 0000000b too) then back to direct", seen)
	}
	m.UpdateForm(tea.KeyMsg{Type: tea.KeyRight})
	if v := m.View(); !strings.Contains(v, "lab-host") {
		t.Fatalf("the chosen relay is not named:\n%s", v)
	}
	if m.formRows() != 5 {
		t.Fatalf("rows = %d, want candidates, key, label, relay, send", m.formRows())
	}
}

// A record through another record's runner names that record in the list, under its key; a
// direct record has no such line.
func TestRunnerKeysModalListShowsTheRelayRecord(t *testing.T) {
	m := NewRunnerKeysModal()
	m.SetSize(120, 40)
	m.Open(nil, nil)
	keys, _ := rkViews()
	m.SetViews(keys, []cli.RunnerDialView{
		{ID: "0000000a", KeyPrefix: "0a0a0a0a0a0a0a0a", State: "connected", Candidates: []string{"h:7001"}},
		{ID: "0000000b", KeyPrefix: "0a0a0a0a0a0a0a0a", State: "waiting", Candidates: []string{"g:7541"}, ViaRecord: "0000000a",
			LastError: "waiting for relay record 0000000a"},
	})
	v := m.View()
	if !strings.Contains(v, "via record: 0000000a") {
		t.Errorf("the relayed record does not name its relay record:\n%s", v)
	}
	if strings.Count(v, "via record:") != 1 {
		t.Errorf("a direct record shows a relay line:\n%s", v)
	}
}
