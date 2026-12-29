package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Maintenance operations from the TUI (maintenance-operations spec §4.7): u on
// a runner row or the server row lists the machine's operations; only a
// restarting one asks, once, listing the tasks that end, then sends force.

type maintCall struct {
	server    bool
	ref, name string
	force     bool
}

func recordMaint(t *testing.T) *[]maintCall {
	t.Helper()
	var got []maintCall
	old := maintCmd
	t.Cleanup(func() { maintCmd = old })
	maintCmd = func(c *cli.Client, server bool, ref, name string, force bool) tea.Cmd {
		got = append(got, maintCall{server, ref, name, force})
		return func() tea.Msg { return nil }
	}
	return &got
}

func maintOp(name string, restarts bool) protocol.MaintenanceOp {
	var op protocol.MaintenanceOp
	op.Name.SetName([]byte(name))
	op.SetRestarts(restarts)
	return op
}

// mRunner is a runner of key with tasks; updater "" carries no maintenance.
func mRunner(id byte, host string, key byte, updater string, ops []protocol.MaintenanceOp, tasks ...byte) protocol.RunnerInfo {
	r := protocol.RunnerInfo{Id: protocol.RunnerID{Id: [16]byte{id}}}
	r.SetHostname([]byte(host))
	r.Key[0] = key
	for _, tb := range tasks {
		var ref protocol.ActiveTaskRef
		ref.TaskId.Id[0] = tb
		r.ActiveTasks = append(r.ActiveTasks, ref)
	}
	r.ActiveTasksLen = uint16(len(r.ActiveTasks))
	if updater != "" {
		var info protocol.MaintenanceInfo
		var u protocol.RunnerKeyUser
		u.SetHostname([]byte(updater))
		info.SetUpdaterPresent(true)
		info.SetUpdater(u)
		info.SetOps(ops)
		r.SetMaintenancePresent(true)
		r.SetMaintenance(info)
	}
	return r
}

var twoOps = []protocol.MaintenanceOp{maintOp("update", true), maintOp("helpers", false)}

func maintApp() *App {
	return &App{cmdresult: NewCmdResult(), client: &cli.Client{}}
}

func TestMaintListOnRunnerRow(t *testing.T) {
	recordMaint(t)
	a := maintApp()
	target := mRunner(0xaa, "lab", 7, "gmk", twoOps)
	sibling := mRunner(0xab, "lab", 7, "gmk", twoOps, 0xcd) // the same key: the same machine
	if cmd := a.startMaint(false, &target, []protocol.RunnerInfo{target, sibling}); cmd != nil {
		t.Fatal("two operations: something was sent before a choice")
	}
	if !a.maintModal.IsOpen() {
		t.Fatal("no list")
	}
	v := a.maintModal.View()
	if !strings.Contains(v, "update") || !strings.Contains(v, "restarts — 1 task ends") || !strings.Contains(v, "helpers") || !strings.Contains(v, "no restart") {
		t.Fatalf("list:\n%s", v)
	}
}

func TestMaintNonRestartingRunsWithoutConfirm(t *testing.T) {
	got := recordMaint(t)
	a := maintApp()
	target := mRunner(0xaa, "lab", 7, "gmk", twoOps, 0xcd)
	a.startMaint(false, &target, []protocol.RunnerInfo{target})
	if cmd := a.inMaintModal(keyMsg("j")); cmd != nil {
		t.Fatal("moving sent something")
	}
	a.inMaintModal(tea.KeyMsg{Type: tea.KeyEnter})
	if len(*got) != 1 || (*got)[0].name != "helpers" || (*got)[0].force || (*got)[0].server || !strings.HasPrefix((*got)[0].ref, "aa") {
		t.Fatalf("sent %+v, want helpers of aa…, unforced", *got)
	}
	if a.maintAsk != nil || a.maintModal.IsOpen() {
		t.Fatalf("question %+v / list open %v after a non-restarting choice", a.maintAsk, a.maintModal.IsOpen())
	}
}

func TestMaintRestartingConfirmsOnceThenForce(t *testing.T) {
	got := recordMaint(t)
	a := maintApp()
	target := mRunner(0xaa, "lab", 7, "gmk", twoOps)
	sibling := mRunner(0xab, "lab", 7, "gmk", twoOps, 0xcd)
	other := mRunner(0xac, "gmk", 8, "", nil, 0xee)
	relayed := mRunner(0xad, "guest", 9, "", nil, 0xdd) // reached through the sibling: ends with it
	relayed.LinkVia = sibling.Id
	a.startMaint(false, &target, []protocol.RunnerInfo{target, sibling, other, relayed})
	a.inMaintModal(tea.KeyMsg{Type: tea.KeyEnter}) // update, the first
	if len(*got) != 0 || a.maintAsk == nil {
		t.Fatalf("sent %+v before y / question %+v", *got, a.maintAsk)
	}
	p := a.maintAsk.prompt
	if !strings.Contains(p, "cd000000") || !strings.Contains(p, "dd000000") || strings.Contains(p, "ee000000") || !strings.Contains(p, "update") {
		t.Fatalf("question %q", p)
	}
	a.inMaintConfirm(keyMsg("y"))
	if len(*got) != 1 || !(*got)[0].force || (*got)[0].name != "update" {
		t.Fatalf("sent %+v, want one forced update", *got)
	}
	// n sends nothing.
	*got = nil
	a.startMaint(false, &target, []protocol.RunnerInfo{target})
	a.inMaintModal(tea.KeyMsg{Type: tea.KeyEnter})
	a.inMaintConfirm(keyMsg("n"))
	if len(*got) != 0 || a.maintAsk != nil {
		t.Fatalf("n sent %+v / kept %+v", *got, a.maintAsk)
	}
}

func TestMaintSingleOpSkipsList(t *testing.T) {
	got := recordMaint(t)
	a := maintApp()
	only := mRunner(0xaa, "lab", 7, "gmk", []protocol.MaintenanceOp{maintOp("helpers", false)})
	a.startMaint(false, &only, []protocol.RunnerInfo{only})
	if a.maintModal.IsOpen() || len(*got) != 1 || (*got)[0].name != "helpers" {
		t.Fatalf("one non-restarting op: list %v, sent %+v", a.maintModal.IsOpen(), *got)
	}
	*got = nil
	up := mRunner(0xaa, "lab", 7, "gmk", []protocol.MaintenanceOp{maintOp("update", true)})
	a.startMaint(false, &up, []protocol.RunnerInfo{up})
	if a.maintModal.IsOpen() || a.maintAsk == nil || len(*got) != 0 {
		t.Fatalf("one restarting op: list %v, question %+v, sent %+v", a.maintModal.IsOpen(), a.maintAsk, *got)
	}
}

func TestMaintOnServerRow(t *testing.T) {
	got := recordMaint(t)
	a := maintApp()
	var info protocol.MaintenanceInfo
	info.SetOps([]protocol.MaintenanceOp{maintOp("update", true)})
	a.serverMaint = &info
	r1 := mRunner(0xaa, "lab", 7, "", nil, 0xc1)
	r2 := mRunner(0xab, "gmk", 8, "", nil, 0xc2)
	a.startMaint(true, nil, []protocol.RunnerInfo{r1, r2})
	if a.maintAsk == nil || !strings.Contains(a.maintAsk.prompt, "c1000000") || !strings.Contains(a.maintAsk.prompt, "c2000000") || !strings.Contains(a.maintAsk.prompt, "server") {
		t.Fatalf("question %+v", a.maintAsk)
	}
	a.inMaintConfirm(keyMsg("y"))
	if len(*got) != 1 || !(*got)[0].server || (*got)[0].name != "update" || !(*got)[0].force {
		t.Fatalf("sent %+v", *got)
	}
}

func TestMaintNoneOfferedSaysWhy(t *testing.T) {
	got := recordMaint(t)
	a := maintApp()
	bare := mRunner(0xaa, "lab", 7, "", nil)
	// The snapshot can be stale: the server is asked what it offers.
	if cmd := a.startMaint(false, &bare, []protocol.RunnerInfo{bare}); cmd == nil || len(*got) != 1 || (*got)[0].name != "" {
		t.Fatalf("sent %+v", *got)
	}
	if !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "none offered") {
		t.Fatalf("result:\n%s", strings.Join(a.cmdresult.lines, "\n"))
	}
	// The server's maintenance.json that does not read: said, nothing sent.
	*got = nil
	var bad protocol.MaintenanceInfo
	bad.SetErrorPresent(true)
	bad.SetError([]byte("maintenance.json: unexpected EOF"))
	a.serverMaint = &bad
	if cmd := a.startMaint(true, nil, nil); cmd != nil || len(*got) != 0 || !strings.Contains(strings.Join(a.cmdresult.lines, "\n"), "unexpected EOF") {
		t.Fatalf("sent %+v, result:\n%s", *got, strings.Join(a.cmdresult.lines, "\n"))
	}
}

// A fast jj arrives as ONE KeyRunes message: it moves two.
func TestMaintListBatchedKeys(t *testing.T) {
	recordMaint(t)
	a := maintApp()
	three := mRunner(0xaa, "lab", 7, "gmk", []protocol.MaintenanceOp{maintOp("a", false), maintOp("b", false), maintOp("c", false)})
	a.startMaint(false, &three, []protocol.RunnerInfo{three})
	a.inMaintModal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("jj")})
	if a.maintModal.cursor != 2 {
		t.Fatalf("cursor %d after jj", a.maintModal.cursor)
	}
}

func TestRunnerDetailShowsMaintRecords(t *testing.T) {
	r := mRunner(0xaa, "lab", 7, "gmk", twoOps)
	if s := formatRunnerDetail(r, nil); !strings.Contains(s, "maint:         update,helpers@gmk") || !strings.Contains(s, "last:          none since the server started") {
		t.Fatalf("detail:\n%s", s)
	}
	info := r.Maintenance()
	var rec protocol.MaintenanceRecord
	rec.Name.SetName([]byte("helpers"))
	rec.Command, rec.ExitCode = protocol.UpdateCommandState_Exited, 3
	info.SetRecords([]protocol.MaintenanceRecord{rec})
	r.SetMaintenance(*info)
	if s := formatRunnerDetail(r, nil); !strings.Contains(s, "last helpers:  ") || !strings.Contains(s, "exit 3") {
		t.Fatalf("detail:\n%s", s)
	}
	if s := formatRunnerDetail(mRunner(0xaa, "lab", 7, "", nil), nil); !strings.Contains(s, "maint:         none") {
		t.Fatalf("detail:\n%s", s)
	}
}

func TestCmdlineRunnerMaint(t *testing.T) {
	got := recordMaint(t)
	a := New(Config{})
	a.client = &cli.Client{}
	_ = (tuiVerbs{a}).RunnerMaint(verb.RunnerMaintAction{RunnerID: "aabbccdd", Name: "helpers"})
	_ = (tuiVerbs{a}).ServerMaint(verb.ServerMaintAction{Name: "update", Force: true})
	if len(*got) != 2 || (*got)[0] != (maintCall{false, "aabbccdd", "helpers", false}) || (*got)[1] != (maintCall{true, "", "update", true}) {
		t.Fatalf("sent %+v", *got)
	}
}

func TestServerDetailShowsMaint(t *testing.T) {
	var info protocol.MaintenanceInfo
	info.SetOps([]protocol.MaintenanceOp{maintOp("update", true)})
	if s := formatServerHostDetail(cli.HostReading{}, "", "", &info); !strings.Contains(s, "maint:         update") {
		t.Fatalf("detail:\n%s", s)
	}
	if s := formatServerHostDetail(cli.HostReading{}, "", "", nil); !strings.Contains(s, "maint:         none") {
		t.Fatalf("detail without:\n%s", s)
	}
}

// The server's tasks pause and are re-adopted; a runner machine's end.
func TestMaintListSaysPauseForTheServer(t *testing.T) {
	if s := maintEffect(cli.MaintOpView{Name: "update", Restarts: true}, []string{"a"}, true); s != "restarts — 1 task pauses" {
		t.Fatalf("%q", s)
	}
	if s := maintEffect(cli.MaintOpView{Name: "update", Restarts: true}, []string{"a", "b"}, false); s != "restarts — 2 tasks end" {
		t.Fatalf("%q", s)
	}
}

// A relay chain may be several hops long; every runner on it goes down with the
// machine, whatever the order of the rows.
func TestMachineTasksFollowsEveryRelay(t *testing.T) {
	target := mRunner(1, "lab", 7, "gmk", twoOps, 0x11)
	hop := mRunner(2, "hop", 8, "", nil, 0x22)
	far := mRunner(3, "far", 9, "", nil, 0x33)
	other := mRunner(4, "other", 10, "", nil, 0x44)
	hop.LinkVia, far.LinkVia = target.Id, hop.Id
	got := machineTasks(false, &target, []protocol.RunnerInfo{far, hop, other, target})
	if strings.Join(got, " ") != "33000000 22000000 11000000" {
		t.Errorf("tasks = %v", got)
	}
}
