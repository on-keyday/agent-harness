package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// topoRunner is a runner that dialed the server over transport; mod changes it.
func topoRunner(id byte, host, goos, transport string, mod ...func(*protocol.RunnerInfo)) protocol.RunnerInfo {
	r := protocol.RunnerInfo{Status: protocol.RunnerStatus_Idle, MaxTasks: 4, Link: protocol.RunnerLink_DialedIn, ConnectedAt: uint64(id)}
	r.Id.Id[0] = id
	r.Key[0] = 1
	r.SetHostname([]byte(host))
	r.SetGoos([]byte(goos))
	r.Cid.SetTransport([]byte(transport))
	r.Cid.SetIpAddr([]byte{192, 0, 2, 1})
	for _, m := range mod {
		m(&r)
	}
	return r
}

// topoRecord: a dial record made the connection; via 0 is a direct one.
func topoRecord(target string, via byte) func(*protocol.RunnerInfo) {
	return func(r *protocol.RunnerInfo) {
		r.Link, r.LinkRecord, r.LinkVia.Id[0] = protocol.RunnerLink_DialRecord, 7, via
		r.SetLinkTarget([]byte(target))
	}
}

func topoVia(via byte) func(*protocol.RunnerInfo) {
	return func(r *protocol.RunnerInfo) { r.Link, r.LinkVia.Id[0] = protocol.RunnerLink_Via, via }
}

func topoKey(k byte) func(*protocol.RunnerInfo) {
	return func(r *protocol.RunnerInfo) { r.Key[0] = k }
}

func topoTask(id, runner byte, st protocol.TaskStatus) protocol.TaskInfo {
	t := protocol.TaskInfo{Status: st, Kind: protocol.TaskKind_Interactive, CreatedAt: uint64(id)}
	t.Id.Id[0] = id
	t.AssignedTo.Id[0] = runner
	t.SetRepoPath([]byte("/r/app"))
	return t
}

func topoActive(ids ...byte) func(*protocol.RunnerInfo) {
	return func(r *protocol.RunnerInfo) {
		var as []protocol.ActiveTaskRef
		for _, id := range ids {
			var a protocol.ActiveTaskRef
			a.TaskId.Id[0] = id
			as = append(as, a)
		}
		r.SetActiveTasks(as)
	}
}

func topoText(top Topology, rows func(string) int) string {
	var b strings.Builder
	for _, l := range TopologyLines(top, rows) {
		b.WriteString(l.Text + "\n")
	}
	return b.String()
}

func topoMachine(t *testing.T, top Topology, host string) TopologyMachine {
	t.Helper()
	for _, m := range top.Machines {
		if m.Hostname == host {
			return m
		}
	}
	t.Fatalf("no machine %q in %+v", host, top.Machines)
	return TopologyMachine{}
}

func TestTopologyTree(t *testing.T) {
	top := BuildTopology(TopologyInput{
		Runners: []protocol.RunnerInfo{
			topoRunner(1, "laptop", "windows", "udp"),
			topoRunner(2, "relay", "linux", "ws", topoRecord("ws:relay.example:1-*", 0)),
			// The cid of a relayed runner is the first relay's: ws, though the
			// relay reaches the guest over vsock.
			topoRunner(3, "guest", "linux", "ws", topoRecord("vsock:3:1-*", 2), topoActive(0xa1)),
			topoRunner(4, "inner", "linux", "ws", topoRecord("udp:10.0.0.1:1-*", 3)),
		},
		Tasks: []protocol.TaskInfo{topoTask(0xa1, 3, protocol.TaskStatus_Running)},
	})
	want := `server
├─ udp ← laptop [windows] addr=192.0.2.1 0/4  01000000 idle
└─ ws → relay [linux] addr=192.0.2.1 0/4  02000000 idle
   └─ vsock → guest [linux] addr=3 1/4  (relayed by relay)  03000000 idle
      ├─ agents reach the server through this runner (inferred)
      ├─ a1000000 Running - app  <interactive>
      └─ udp → inner [linux] addr=10.0.0.1 0/4  (relayed by guest)  04000000 idle
client connections in the list: 0
`
	if got := topoText(top, nil); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	for host, depth := range map[string]int{"laptop": 0, "relay": 0, "guest": 1, "inner": 2} {
		if m := topoMachine(t, top, host); m.Depth != depth {
			t.Errorf("%s depth %d, want %d", host, m.Depth, depth)
		}
	}
	if v := topoMachine(t, top, "laptop").Runners[0].AgentsVia; v != "server" {
		t.Errorf("agents of a runner that dialed in: via %q", v)
	}
}

// What the listing does not say is said to be unknown, never drawn as direct.
func TestTopologyRelayUnknown(t *testing.T) {
	for _, c := range []struct {
		name      string
		r         protocol.RunnerInfo
		limited   bool
		relay     TopologyRelay
		transport string
		note      string
	}{
		{"one-shot via, relay not shown", topoRunner(1, "g", "linux", "ws", topoVia(0)), false, RelayWithheld, "", "not shown"},
		{"relay not in the list", topoRunner(1, "g", "linux", "ws", topoRecord("udp:h:1-*", 9)), false, RelayAbsent, "udp", "09000000"},
		{"record, some runners hidden", topoRunner(1, "g", "linux", "ws", topoRecord("ws:h:1-*", 0)), true, RelayMaybe, "ws", "may be between"},
		{"record, all runners shown", topoRunner(1, "g", "linux", "ws", topoRecord("ws:h:1-*", 0)), false, RelayNone, "ws", ""},
		{"dialed in, some runners hidden", topoRunner(1, "g", "linux", "ws"), true, RelayNone, "ws", ""},
	} {
		l := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{c.r}, RunnersLimited: c.limited}).Machines[0].Link
		if l.Relay != c.relay || l.Transport != c.transport {
			t.Errorf("%s: relay %q transport %q, want %q %q", c.name, l.Relay, l.Transport, c.relay, c.transport)
		}
		if n := l.RelayNote(); !strings.Contains(n, c.note) || (c.note == "") != (n == "") {
			t.Errorf("%s: note %q, want %q", c.name, n, c.note)
		}
	}
	// A one-shot --via through a listed relay: the relay is known, its hop's transport not.
	top := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{topoRunner(2, "relay", "linux", "ws"), topoRunner(3, "g", "linux", "ws", topoVia(2))}})
	if s := topoText(top, nil); !strings.Contains(s, "└─ ? → g [linux] addr=? 0/4  (relayed by relay)") {
		t.Errorf("one-shot via:\n%s", s)
	}
}

// Every machine is drawn exactly once, loops included.
func TestTopologyLoop(t *testing.T) {
	top := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{
		topoRunner(1, "a", "linux", "ws", topoRecord("ws:a:1-*", 2)),
		topoRunner(2, "b", "linux", "ws", topoRecord("ws:b:1-*", 1)),
		topoRunner(3, "self", "linux", "ws", topoRecord("ws:s:1-*", 3)),
	}})
	if len(top.Machines) != 3 {
		t.Fatalf("machines: %+v", top.Machines)
	}
	for _, m := range top.Machines {
		if m.Link.Relay != RelayLoop {
			t.Errorf("%s: relay %q", m.Hostname, m.Link.Relay)
		}
	}
	if s := topoText(top, nil); strings.Count(s, "relay loop") != 3 {
		t.Errorf("text:\n%s", s)
	}
	// Two machines whose runners relay each other, neither runner in a loop:
	// both have a direct way in, so both hang off the server.
	top = BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{
		topoRunner(1, "a", "linux", "ws"), topoRunner(2, "b", "linux", "ws"),
		topoRunner(3, "a", "linux", "ws", topoRecord("ws:a:1-*", 2)), topoRunner(4, "b", "linux", "ws", topoRecord("ws:b:1-*", 1)),
	}})
	for _, m := range top.Machines {
		if m.Parent != "" || m.SameLink || m.Link.Relay != RelayNone {
			t.Errorf("%s: parent %q same %v link %+v", m.Hostname, m.Parent, m.SameLink, m.Link)
		}
	}
}

func TestTopologySameHostname(t *testing.T) {
	top := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{
		topoRunner(1, "h", "linux", "ws"), topoRunner(2, "h", "linux", "ws"),
		topoRunner(3, "h", "windows", "ws"),
		topoRunner(4, "", "linux", "ws"), topoRunner(5, "", "linux", "ws"),
	}})
	if len(top.Machines) != 4 {
		t.Fatalf("want h/linux, h/windows and one box per nameless runner: %+v", top.Machines)
	}
	s := topoText(top, nil)
	if !strings.Contains(s, "h [linux] addr=192.0.2.1 0/8  2 runners") || strings.Contains(s, "maybe") {
		t.Errorf("one key:\n%s", s)
	}
	top = BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{
		topoRunner(1, "h", "linux", "ws"), topoRunner(2, "h", "linux", "udp", topoKey(2)),
		topoRunner(3, "g", "linux", "ws", topoRecord("ws:g:1-*", 2)),
	}})
	s = topoText(top, nil)
	for _, want := range []string{"2 keys: maybe 2 machines", "ws ← runner 01000000", "udp ← runner 02000000", "relayed by h/02000000"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in:\n%s", want, s)
		}
	}
}

func TestTopologyNoRunners(t *testing.T) {
	task := []protocol.TaskInfo{topoTask(0xa1, 1, protocol.TaskStatus_Held)}
	none := topoText(BuildTopology(TopologyInput{}), nil)
	withheld := topoText(BuildTopology(TopologyInput{RunnersWithheld: true, Tasks: task}), nil)
	limited := topoText(BuildTopology(TopologyInput{RunnersLimited: true}), nil)
	if !strings.Contains(none, "no runner is connected") {
		t.Errorf("none:\n%s", none)
	}
	if !strings.Contains(withheld, RunnersWithheldNote) || strings.Contains(withheld, "no runner is connected") ||
		!strings.Contains(withheld, "runner not in the list: 1") || !strings.Contains(withheld, "└─ a1000000 Held") {
		t.Errorf("withheld:\n%s", withheld)
	}
	if !strings.Contains(limited, RunnersLimitedNote) || strings.Contains(limited, "no runner is connected") {
		t.Errorf("limited:\n%s", limited)
	}
	b, err := json.Marshal(BuildTopology(TopologyInput{}))
	if err != nil || strings.Contains(string(b), "null") {
		t.Errorf("an empty list is [] in the JSON: %s %v", b, err)
	}
}

func TestTopologyTasks(t *testing.T) {
	ts := []protocol.TaskInfo{
		topoTask(0xb1, 1, protocol.TaskStatus_Succeeded), topoTask(0xb2, 0, protocol.TaskStatus_Queued),
		topoTask(0xb3, 0, protocol.TaskStatus_Active), topoTask(0xb4, 9, protocol.TaskStatus_Held),
	}
	active := []byte{0xee} // one the listing has no row for
	for i := byte(1); i <= 8; i++ {
		ts = append(ts, topoTask(i, 1, protocol.TaskStatus_Running))
		active = append(active, i)
	}
	top := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{topoRunner(1, "h", "linux", "ws", topoActive(active...))}, Tasks: ts})
	r := top.Machines[0].Runners[0]
	if len(r.Tasks) != 8 || r.Tasks[0].ID[:2] != "08" || r.Unlisted != 1 || r.ActiveTasks != 9 {
		t.Errorf("runner: %+v", r)
	}
	if len(top.Unplaced) != 1 || top.Unplaced[0].ID[:2] != "b4" {
		t.Errorf("unplaced: %+v", top.Unplaced)
	}
	s := topoText(top, func(string) int { return TopologyTaskRows })
	if !strings.Contains(s, "├─ … 3 more tasks") || !strings.Contains(s, "└─ active tasks not in your list: 1") || strings.Contains(s, "03000000") {
		t.Errorf("folded:\n%s", s)
	}
	if s := topoText(top, nil); strings.Contains(s, "more tasks") || !strings.Contains(s, "03000000") {
		t.Errorf("unfolded:\n%s", s)
	}
}

// A row that names no runner is placed by the runner's active list; without
// that it is still drawn, apart.
func TestTopologyTaskWithoutRunner(t *testing.T) {
	top := BuildTopology(TopologyInput{
		Runners: []protocol.RunnerInfo{topoRunner(1, "h", "linux", "ws", topoActive(0xa1, 0xa2))},
		Tasks: []protocol.TaskInfo{topoTask(0xa1, 0, protocol.TaskStatus_Running), topoTask(0xa2, 0, protocol.TaskStatus_Queued),
			topoTask(0xa3, 0, protocol.TaskStatus_Running), topoTask(0xa4, 0, protocol.TaskStatus_Queued)},
	})
	if r := top.Machines[0].Runners[0]; len(r.Tasks) != 2 || r.Unlisted != 0 {
		t.Errorf("runner: %+v", r)
	}
	if len(top.Unplaced) != 1 || top.Unplaced[0].ID[:2] != "a3" {
		t.Errorf("unplaced: %+v", top.Unplaced)
	}
}

func TestTopologyReconnectedRunnerIsOne(t *testing.T) {
	old := topoRunner(1, "h", "linux", "ws")
	now := topoRunner(1, "h", "linux", "udp")
	now.ConnectedAt = old.ConnectedAt + 5
	for _, rs := range [][]protocol.RunnerInfo{{old, now}, {now, old}} {
		top := BuildTopology(TopologyInput{Runners: rs, Tasks: []protocol.TaskInfo{topoTask(0xa1, 1, protocol.TaskStatus_Running)}})
		if m := top.Machines[0]; top.RunnerCount != 1 || len(m.Runners) != 1 || m.MaxTasks != 4 || m.Link.Transport != "udp" {
			t.Errorf("%+v", top)
		}
	}
}

func TestTopologyRelayNameIsOneRunner(t *testing.T) {
	for _, c := range []struct{ host1, os1, host2, os2, want string }{
		{"h", "linux", "h", "windows", "h/01000000"},
		{"", "linux", "", "linux", "(no hostname)/01000000"},
		{"h", "linux", "g", "linux", "h"},
	} {
		top := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{
			topoRunner(1, c.host1, c.os1, "ws"), topoRunner(2, c.host2, c.os2, "ws"), topoRunner(3, "guest", "linux", "ws", topoVia(1))}})
		if n := topoMachine(t, top, "guest").Link.RelayName; n != c.want {
			t.Errorf("%+v: %q", c, n)
		}
	}
}

// a hangs off the loop b-c: b's box holds it, wherever a sorts.
func TestTopologyBehindALoop(t *testing.T) {
	top := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{
		topoRunner(1, "a", "linux", "ws", topoVia(2)), topoRunner(2, "b", "linux", "ws", topoVia(3)), topoRunner(3, "c", "linux", "ws", topoVia(2)),
	}})
	if m := topoMachine(t, top, "a"); len(top.Machines) != 3 || m.Parent != "b/linux" {
		t.Errorf("%+v", top.Machines)
	}
}

// Two names JSON writes alike keep two keys in it.
func TestTopologyKeysSurviveJSON(t *testing.T) {
	b, err := json.Marshal(BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{topoRunner(1, "\xff", "linux", "ws"), topoRunner(2, "\xfe", "linux", "ws")}}))
	var top Topology
	if err != nil || json.Unmarshal(b, &top) != nil || len(top.Machines) != 2 || top.Machines[0].Key == top.Machines[1].Key {
		t.Errorf("%s %v", b, err)
	}
}

// A hostname is runner-written, so it cannot carry an escape to the terminal.
func TestTopologyTextIsEscaped(t *testing.T) {
	s := topoText(BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{topoRunner(1, "h\x1b[31m\nx", "linux", "ws")}}), nil)
	if strings.Contains(s, "\x1b") || strings.Count(s, "\n") != 3 {
		t.Errorf("%q", s)
	}
}

func TestTopologyAddr(t *testing.T) {
	for in, want := range map[string]string{
		"ws:192.0.2.1:80-7": "192.0.2.1", "ws:[::ffff:192.0.2.1]:80-7": "192.0.2.1", "udp:[2001:db8::1]:80-7": "2001:db8::1",
		"udp:ec2-1-2.example:1-*": "ec2-1-2.example", "wss://h.example:8/ws": "h.example", "vsock:3:1-*": "3", "": "",
	} {
		if got := topologyAddr(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	// Behind a relay the cid is the relay's, so it is never the runner's address.
	for name, mod := range map[string]func(*protocol.RunnerInfo){"via": topoVia(9), "withheld": topoVia(0)} {
		if l := BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{topoRunner(1, "g", "linux", "ws", mod)}}).Machines[0].Link; l.Addr != "" {
			t.Errorf("%s: addr %q", name, l.Addr)
		}
	}
	// One machine seen at two addresses says which runner is at which.
	other := topoRunner(2, "h", "linux", "ws")
	other.Cid.SetIpAddr([]byte{127, 0, 0, 1})
	s := topoText(BuildTopology(TopologyInput{Runners: []protocol.RunnerInfo{topoRunner(1, "h", "linux", "ws"), other}}), nil)
	if !strings.Contains(s, "runner 01000000 0/4 idle addr=192.0.2.1") || !strings.Contains(s, "runner 02000000 0/4 idle addr=127.0.0.1") {
		t.Errorf("two addresses:\n%s", s)
	}
}

func TestTopologyClients(t *testing.T) {
	conn := func(cid string, role protocol.ConnRole, at uint64) protocol.ConnInfo {
		ci := protocol.ConnInfo{Role: role, ConnectedAt: at}
		ci.SetCid([]byte(cid))
		return ci
	}
	cred := conn("ws:192.0.2.9:3-3", protocol.ConnRole_Credential, 3)
	cred.PrincipalTask.Id[0] = 0xc1
	top := BuildTopology(TopologyInput{Conns: []protocol.ConnInfo{
		cred, conn("udp:192.0.2.9:2-2", protocol.ConnRole_Tui, 2), conn("ws:192.0.2.5:1-1", protocol.ConnRole_Webui, 1),
		conn("ws:192.0.2.7:4-4", protocol.ConnRole_Runner, 1), conn("ws:192.0.2.7:5-5", protocol.ConnRole_Agent, 1),
		conn("ws:192.0.2.7:6-6", protocol.ConnRole_Unspecified, 1),
	}})
	want := `client connections in the list: 3
├─ ws ← webui addr=192.0.2.5
├─ udp ← tui addr=192.0.2.9
└─ ws ← credential addr=192.0.2.9  task c1000000
`
	if s := topoText(top, nil); !strings.HasSuffix(s, want) {
		t.Errorf("got:\n%s\nwant the end:\n%s", s, want)
	}
	if len(top.Clients) != 2 || len(top.Clients[1].Conns) != 2 {
		t.Errorf("clients: %+v", top.Clients)
	}
	// A failed read is not "no clients", and the machines are still drawn.
	s := topoText(BuildTopology(TopologyInput{ConnsErr: errors.New("boom"), Runners: []protocol.RunnerInfo{topoRunner(1, "h", "linux", "ws")}}), nil)
	if !strings.Contains(s, "clients: boom") || strings.Contains(s, "in the list: 0") || !strings.Contains(s, "h [linux]") {
		t.Errorf("error:\n%s", s)
	}
}
