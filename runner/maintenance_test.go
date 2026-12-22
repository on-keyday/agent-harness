package runner

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Maintenance operations, the runner's half (maintenance-operations plan, Task 4).

func maintCfg(t *testing.T) RootsConfig {
	t.Helper()
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[
		{"target":"self","argv":["/bin/up"]},
		{"target":"self","name":"helpers","restarts":false,"argv":["/bin/helpers","x"]},
		{"target":"guest","argv":["/bin/guest"]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func recordSpawn(got *[]string, unit *string) func([]string, string, string) (func() (int, error), error) {
	return func(argv []string, logPath, u string) (func() (int, error), error) {
		*got, *unit = argv, u
		return func() (int, error) { return 0, nil }, nil
	}
}

func TestRunMaintenanceRunsTheNamedArgv(t *testing.T) {
	var got []string
	var unit string
	ended := runMaintenance(maintCfg(t), "self", "helpers", "operator", t.TempDir(), recordSpawn(&got, &unit), slog.Default())
	if !reflect.DeepEqual(got, []string{osRoots("/bin/helpers"), "x"}) {
		t.Fatalf("spawned %q", got)
	}
	if ended.Outcome != protocol.UpdateOutcome_Exited || string(ended.Name.Name) != "helpers" || string(ended.Target.Name) != "self" {
		t.Fatalf("ended %+v", ended)
	}
	if !strings.HasPrefix(unit, "harness-runner-maint-self-helpers-") {
		t.Fatalf("unit %q", unit)
	}
}

func TestRunMaintenanceUnknownNameNotConfigured(t *testing.T) {
	var got []string
	var unit string
	ended := runMaintenance(maintCfg(t), "guest", "helpers", "operator", t.TempDir(), recordSpawn(&got, &unit), slog.Default())
	if got != nil || ended.Outcome != protocol.UpdateOutcome_NotConfigured || string(ended.Name.Name) != "helpers" {
		t.Fatalf("spawned %q, ended %+v", got, ended)
	}
}

// `update` keeps its log name, so an operator reading the old path finds it;
// another name gets its own file.
func TestMaintenanceLogNames(t *testing.T) {
	dir := t.TempDir()
	var got []string
	var unit string
	up := runMaintenance(maintCfg(t), "self", "update", "op", dir, recordSpawn(&got, &unit), slog.Default())
	hp := runMaintenance(maintCfg(t), "self", "helpers", "op", dir, recordSpawn(&got, &unit), slog.Default())
	if string(up.LogPath) != filepath.Join(dir, "self.log") || string(hp.LogPath) != filepath.Join(dir, "self-helpers.log") {
		t.Fatalf("logs %s %s", up.LogPath, hp.LogPath)
	}
	b, err := os.ReadFile(string(hp.LogPath))
	if err != nil || !strings.Contains(string(b), "run_maintenance self helpers by op") {
		t.Fatalf("header %q %v", b, err)
	}
}

func sentMessages(t *testing.T, ms *mockSender) []protocol.RunnerMessage {
	t.Helper()
	var out []protocol.RunnerMessage
	for _, b := range ms.sent {
		var m protocol.RunnerMessage
		if err := m.DecodeExact(b[1:]); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// A server that reads only update_targets is told the "update" targets in
// that message, and nothing about the other names.
func TestOldServerGetsUpdateTargetsOnly(t *testing.T) {
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	reg.markHelloSeen(ms)
	reg.setServerReadsUpdateTargets(ms)
	if err := reg.SendMaintenanceTargets(maintCfg(t).MaintenanceEntries()); err != nil {
		t.Fatal(err)
	}
	msgs := sentMessages(t, ms)
	if len(msgs) != 1 || msgs[0].Kind != protocol.RunnerMessageType_UpdateTargets {
		t.Fatalf("sent %+v", msgs)
	}
	var got []string
	for _, n := range msgs[0].UpdateTargets().Targets {
		got = append(got, string(n.Name))
	}
	if !reflect.DeepEqual(got, []string{"self", "guest"}) {
		t.Fatalf("targets %q", got)
	}
}

func TestNewServerGetsMaintenanceTargets(t *testing.T) {
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	reg.markHelloSeen(ms)
	reg.setServerReadsUpdateTargets(ms)
	reg.setServerReadsMaintenanceTargets(ms)
	if err := reg.SendMaintenanceTargets(maintCfg(t).MaintenanceEntries()); err != nil {
		t.Fatal(err)
	}
	msgs := sentMessages(t, ms)
	if len(msgs) != 1 || msgs[0].Kind != protocol.RunnerMessageType_MaintenanceTargets {
		t.Fatalf("sent %+v", msgs)
	}
	e := msgs[0].MaintenanceTargets().Entries
	if len(e) != 3 || string(e[1].Op.Name.Name) != "helpers" || e[1].Op.Restarts() || !e[0].Op.Restarts() {
		t.Fatalf("entries %+v", e)
	}
	// Toward a server reading neither, nothing.
	next := &mockSender{}
	reg.setSender(next)
	reg.markHelloSeen(next)
	if err := reg.SendMaintenanceTargets(maintCfg(t).MaintenanceEntries()); err != nil || len(next.sent) != 0 {
		t.Fatalf("err %v sent %d", err, len(next.sent))
	}
}

// The watcher reports every entry; the registry picks the message.
func TestWatcherReportsTheEntries(t *testing.T) {
	state := NewRootsState(maintCfg(t), 1)
	var sent [][]UpdateEntry
	w := NewRootsWatcher("/nonexistent", state, func(protocol.RunnerConfig) error { return nil }, slog.Default())
	w.SendTargets = func(es []UpdateEntry) error { sent = append(sent, es); return nil }
	w.OnConnected()
	if len(sent) != 1 || len(sent[0]) != 3 || sent[0][1].Name != "helpers" {
		t.Fatalf("sent %+v", sent)
	}
}
