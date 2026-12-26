package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// TopologyRelay is what a listing says about the runner that relays another
// runner's connection to the server.
type TopologyRelay string

const (
	// RelayNone: the server and the runner hold the connection themselves.
	RelayNone TopologyRelay = "none"
	// RelayRunner: a listed runner relays it (RelayID, RelayName).
	RelayRunner TopologyRelay = "runner"
	// RelayWithheld: a runner relays it, and the caller is not shown which.
	RelayWithheld TopologyRelay = "withheld"
	// RelayMaybe: a dial record made it, and the caller's runner_view hides
	// some runners: the server leaves a hidden relay out of a record's row
	// without saying so, so "direct" cannot be told from "relay hidden".
	RelayMaybe TopologyRelay = "maybe"
	// RelayAbsent: RelayID relays it and is not in the listing.
	RelayAbsent TopologyRelay = "absent"
	// RelayLoop: following the relays never reaches the server.
	RelayLoop TopologyRelay = "loop"
)

// TopologyLink is how one runner is connected.
type TopologyLink struct {
	// Dialed is which end opened the connection: "runner" (it dialed the
	// server) or "server" (the server, or the relay for it, dialed the runner).
	Dialed string `json:"dialed"`
	// Transport is that of the last hop, the one that ends at this runner:
	// "ws", "wss", "udp", "vsock", …; "" when the listing does not say (a
	// one-shot `server dial-runner --via`, whose cid names the relay's hop).
	Transport string `json:"transport"`
	// Addr is the address of the far end of that hop, without the port: the
	// one the server sees for a direct connection (a NAT's or a proxy's, when
	// one is between), the one the dial record names behind a relay. "" when
	// the listing does not say: a relayed runner's cid is the relay's address.
	Addr    string        `json:"addr"`
	Relay   TopologyRelay `json:"relay"`
	RelayID string        `json:"relay_id"`
	// RelayName is the relay's hostname, with its short id when the hostname
	// alone does not name one runner.
	RelayName string `json:"relay_name"`
	// Label is the runner row's link= (RunnerLinkStr), Target the dial record's
	// address, "" when no record made the connection.
	Label  string `json:"label"`
	Target string `json:"target"`
}

// sameWay reports whether two runners reach the server the same way, whichever
// dial record made each connection.
func (l TopologyLink) sameWay(o TopologyLink) bool {
	return l.Dialed == o.Dialed && l.Transport == o.Transport && l.Addr == o.Addr && l.Relay == o.Relay && l.RelayID == o.RelayID
}

// Arrow is the transport and the end that dialed: "udp ←" from the runner,
// "ws →" from the server's side, "? →" when the transport is not known.
func (l TopologyLink) Arrow() string {
	t := l.Transport
	if t == "" {
		t = "?"
	}
	if l.Dialed == "runner" {
		return t + " ←"
	}
	return t + " →"
}

// AddrText is Addr for a line of text, "addr=?" when it is not known.
func (l TopologyLink) AddrText() string {
	if l.Addr == "" {
		return "addr=?"
	}
	return "addr=" + l.Addr
}

// RelayNote is the relay in words, "" for a direct connection.
func (l TopologyLink) RelayNote() string {
	switch l.Relay {
	case RelayRunner:
		return "relayed by " + l.RelayName
	case RelayWithheld:
		return "relayed by a runner you are not shown"
	case RelayMaybe:
		return "a relay you are not shown may be between"
	case RelayAbsent:
		return "relayed by " + shortHex(l.RelayID) + ", not in the list"
	case RelayLoop:
		return "relay loop through " + l.RelayName
	}
	return ""
}

// TopologyTask is one live task: running, detached, or held by its runner.
type TopologyTask struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Agent  string `json:"agent"`
	Repo   string `json:"repo"`
	Now    string `json:"now"`
	// RunnerID is the runner the task is assigned to.
	RunnerID string `json:"runner_id"`
}

type TopologyRunner struct {
	ID          string       `json:"id"`
	KeyLabel    string       `json:"key_label"`
	Status      string       `json:"status"`
	ActiveTasks int          `json:"active_tasks"`
	MaxTasks    int          `json:"max_tasks"`
	Link        TopologyLink `json:"link"`
	// AgentsVia is where this runner's agents dial: "runner" (the runner
	// itself, HARNESS_PROXY_VIA_RUNNER) or "server". INFERRED from the link:
	// only a listening runner is dialed, and a listening runner sets the
	// variable. No row of the listing carries it, so a surface says it is
	// inferred.
	AgentsVia string `json:"agents_via_inferred"`
	// Unlisted counts the runner's active tasks the listing has no row for.
	Unlisted int            `json:"unlisted_tasks"`
	Tasks    []TopologyTask `json:"tasks"`
}

// TopologyMachine is one box: the runners that report the same hostname and OS.
type TopologyMachine struct {
	Key      string `json:"key"`
	Hostname string `json:"hostname"`
	Goos     string `json:"goos"`
	// Parent is the Key of the machine whose runner relays this one, "" for one
	// drawn under the server. Depth is the number of machines above it.
	Parent string `json:"parent"`
	Depth  int    `json:"depth"`
	// Link is the way in that placed the box. SameLink: every runner in it
	// came the same way; otherwise each runner's own Link says how.
	Link     TopologyLink `json:"link"`
	SameLink bool         `json:"same_link"`
	// Keys is the number of enrolled keys its runners use. A machine's runners
	// usually share one, so above 1 the box may be several machines that
	// report the same name.
	Keys        int              `json:"keys"`
	ActiveTasks int              `json:"active_tasks"`
	MaxTasks    int              `json:"max_tasks"`
	Runners     []TopologyRunner `json:"runners"`
}

// TopologyClient is one operator's or credential's connection to the server.
type TopologyClient struct {
	CID  string `json:"cid"`
	Role string `json:"role"` // cli | tui | webui | credential
	// Surface is the program it is (cli | tui | webui), which the role of a
	// credential does not say; "" when it did not say.
	Surface string `json:"surface"`
	// Label is the two in one, as `conns` shows it (credential/webui).
	Label     string `json:"label"`
	Transport string `json:"transport"`
	// PrincipalTask is the credential's task, "" for an operator's connection.
	PrincipalTask string `json:"principal_task"`
	ConnectedAt   uint64 `json:"connected_at"`
}

// TopologyClientAddr is the clients the server sees at one address. That is
// all it says: several machines behind one NAT share an address, and one that
// is also a runner's does not make them the same machine.
type TopologyClientAddr struct {
	Addr  string           `json:"addr"`
	Conns []TopologyClient `json:"conns"`
}

// Topology is which machine runs what, and through what each reaches the
// server. Every surface draws this and decides nothing itself.
//
// A machine here is what a runner reports about itself. A connection row
// carries no hostname, so a client (an operator's terminal) is listed under its
// address, apart from the machines. A VM is a box of its own, with no line to
// the host it runs on.
type Topology struct {
	// Machines are in drawing order: a machine, then those reached through it.
	Machines    []TopologyMachine `json:"machines"`
	RunnerCount int               `json:"runner_count"`
	// Unplaced are the live tasks whose runner the listing does not hold or
	// name: one hidden from the caller, or one that is gone (a held task).
	Unplaced []TopologyTask `json:"unplaced"`
	// Clients are the operator and credential connections in the listing, by
	// address. Agents' connections are left out (their tasks are in the boxes),
	// and so are those with no role (a handshake not completed, a data-plane
	// connection); `conns` has them all.
	Clients []TopologyClientAddr `json:"clients"`
	// ClientsErr is why Clients could not be read, "" when they were.
	ClientsErr string `json:"clients_error"`
	// RunnersWithheld / RunnersLimited are the listing's: no runner, or only
	// the ones the caller's runner_view names, were shown.
	RunnersWithheld bool `json:"runners_withheld"`
	RunnersLimited  bool `json:"runners_limited"`
}

// TopologyInput is the part of a listing the topology is built from.
type TopologyInput struct {
	Runners         []protocol.RunnerInfo
	RunnersWithheld bool
	RunnersLimited  bool
	Tasks           []protocol.TaskInfo
	Conns           []protocol.ConnInfo
	ConnsErr        error
}

// TopologyWith reads a listing over c and builds the topology. Connections that
// cannot be read are said to be so in it; the machines are still drawn.
func (c *Client) TopologyWith(ctx context.Context) (Topology, error) {
	lr, err := c.Snapshot(ctx)
	if err != nil {
		return Topology{}, err
	}
	conns, connsErr := c.ConnListWith(ctx)
	return BuildTopology(TopologyInput{Runners: lr.Runners, RunnersWithheld: lr.RunnersWithheld(),
		RunnersLimited: lr.RunnersLimited(), Tasks: lr.Tasks, Conns: conns, ConnsErr: connsErr}), nil
}

// BuildTopology is pure: every surface calls it on the listing it holds.
func BuildTopology(in TopologyInput) Topology {
	// A runner that reconnected is listed once per connection until the old one
	// times out; the newest is the runner.
	latest := map[protocol.RunnerID]int{}
	for i, r := range in.Runners {
		if j, ok := latest[r.Id]; !ok || in.Runners[j].ConnectedAt < r.ConnectedAt {
			latest[r.Id] = i
		}
	}
	rs := make([]protocol.RunnerInfo, 0, len(latest))
	for _, i := range latest {
		rs = append(rs, in.Runners[i])
	}

	top := Topology{Machines: []TopologyMachine{}, Unplaced: []TopologyTask{},
		RunnerCount: len(rs), RunnersWithheld: in.RunnersWithheld, RunnersLimited: in.RunnersLimited,
		Clients: topologyClients(in.Conns)}
	if in.ConnsErr != nil {
		top.ClientsErr = in.ConnsErr.Error()
	}

	sort.Slice(rs, func(i, j int) bool {
		a, b := &rs[i], &rs[j]
		if h, g := string(a.Hostname), string(b.Hostname); h != g {
			return h < g
		}
		if h, g := string(a.Goos), string(b.Goos); h != g {
			return h < g
		}
		if a.ConnectedAt != b.ConnectedAt {
			return a.ConnectedAt < b.ConnectedAt
		}
		return a.Id.Hex() < b.Id.Hex()
	})
	byID := make(map[protocol.RunnerID]*protocol.RunnerInfo, len(rs))
	perHost := map[string]int{}
	for i := range rs {
		byID[rs[i].Id] = &rs[i]
		perHost[string(rs[i].Hostname)]++
	}

	tasksOf, unplaced, listed := topologyTasks(in.Tasks, rs, byID)
	top.Unplaced = append(top.Unplaced, unplaced...)

	var machines []*TopologyMachine
	byKey := map[string]*TopologyMachine{}
	keysOf := map[string]map[[32]byte]bool{}
	for i := range rs {
		r := &rs[i]
		mk := topologyMachineKey(r)
		m := byKey[mk]
		if m == nil {
			m = &TopologyMachine{Key: mk, Hostname: string(r.Hostname), Goos: RunnerGOOSStr(r.Goos)}
			byKey[mk], keysOf[mk] = m, map[[32]byte]bool{}
			machines = append(machines, m)
		}
		row := TopologyRunner{
			ID: r.Id.Hex(), KeyLabel: RunnerKeyStr(*r), Status: RunnerStatusWord(r.Status),
			ActiveTasks: len(r.ActiveTasks), MaxTasks: int(r.MaxTasks),
			Link:      topologyLink(r, byID, perHost, in.RunnersLimited),
			AgentsVia: "runner", Tasks: append([]TopologyTask{}, tasksOf[r.Id]...),
		}
		if r.Link == protocol.RunnerLink_DialedIn {
			row.AgentsVia = "server"
		}
		for _, a := range r.ActiveTasks {
			if !listed[a.TaskId] {
				row.Unlisted++
			}
		}
		m.ActiveTasks += row.ActiveTasks
		m.MaxTasks += row.MaxTasks
		m.Runners = append(m.Runners, row)
		keysOf[mk][r.Key] = true
		m.Keys = len(keysOf[mk])
	}
	top.Machines = append(top.Machines, placeTopologyMachines(machines, byKey, byID)...)
	return top
}

// topologyMachineKey groups runners into boxes: by reported hostname and OS. A
// runner that reports no hostname is a box of its own.
func topologyMachineKey(r *protocol.RunnerInfo) string {
	if len(r.Hostname) == 0 {
		return "runner:" + r.Id.Hex()
	}
	if !utf8.Valid(r.Hostname) || !utf8.Valid(r.Goos) {
		// JSON would turn two different names into one key.
		return fmt.Sprintf("%q/%q", r.Hostname, r.Goos)
	}
	return string(r.Hostname) + "/" + string(r.Goos)
}

// topologyTasks sorts the live tasks by runner, newest first; unplaced are
// those whose runner byID does not hold. listed is every task with a row. A row
// may leave its runner out (a parent shown to its child, a task still being
// started); the runner's own active list then says where it is.
func topologyTasks(ts []protocol.TaskInfo, rs []protocol.RunnerInfo, byID map[protocol.RunnerID]*protocol.RunnerInfo) (of map[protocol.RunnerID][]TopologyTask, unplaced []TopologyTask, listed map[protocol.TaskID]bool) {
	of, listed = map[protocol.RunnerID][]TopologyTask{}, make(map[protocol.TaskID]bool, len(ts))
	repos := repoLabels(ts)
	live := make([]protocol.TaskInfo, 0, len(ts))
	activeOn := map[protocol.TaskID]protocol.RunnerID{}
	for _, r := range rs {
		for _, a := range r.ActiveTasks {
			activeOn[a.TaskId] = r.Id
		}
	}
	for _, t := range ts {
		listed[t.Id] = true
		switch t.Status {
		case protocol.TaskStatus_Queued:
			if _, starting := activeOn[t.Id]; !starting {
				continue
			}
		case protocol.TaskStatus_Running, protocol.TaskStatus_Detached, protocol.TaskStatus_Held:
		default:
			continue
		}
		if t.AssignedTo.IsZero() {
			t.AssignedTo = activeOn[t.Id]
		}
		live = append(live, t)
	}
	sort.Slice(live, func(i, j int) bool {
		if live[i].CreatedAt != live[j].CreatedAt {
			return live[i].CreatedAt > live[j].CreatedAt
		}
		return taskIDStr(live[i].Id.Id[:]) < taskIDStr(live[j].Id.Id[:])
	})
	for _, t := range live {
		row := TopologyTask{ID: hex.EncodeToString(t.Id.Id[:]), Status: strings.TrimSpace(taskStatusStr(t.Status)),
			Agent: string(t.AgentProfile), Repo: repos[string(t.RepoPath)], Now: TaskNowText(t), RunnerID: t.AssignedTo.Hex()}
		if byID[t.AssignedTo] == nil {
			unplaced = append(unplaced, row)
			continue
		}
		of[t.AssignedTo] = append(of[t.AssignedTo], row)
	}
	return of, unplaced, listed
}

func topologyLink(r *protocol.RunnerInfo, byID map[protocol.RunnerID]*protocol.RunnerInfo, perHost map[string]int, limited bool) TopologyLink {
	l := TopologyLink{Dialed: "server", Relay: RelayNone, Label: RunnerLinkStr(*r), Target: string(r.LinkTarget)}
	if r.Link == protocol.RunnerLink_DialedIn {
		l.Dialed = "runner"
	}
	relay, relayed := RunnerRelay(*r)
	switch {
	case relayed:
		l.RelayID, l.Relay = relay.Hex(), RelayAbsent
		if via := byID[relay]; via != nil {
			l.Relay = RelayRunner
			l.RelayName = topologyHostname(string(via.Hostname))
			if len(via.Hostname) == 0 || perHost[string(via.Hostname)] > 1 {
				l.RelayName += "/" + shortHex(relay.Hex())
			}
			if topologyRelayLoops(r, byID) {
				l.Relay = RelayLoop
			}
		}
	case r.Link == protocol.RunnerLink_Via:
		l.Relay = RelayWithheld
	case r.Link == protocol.RunnerLink_DialRecord && limited:
		l.Relay = RelayMaybe
	}
	// A relayed runner's cid is the address of the first relay, as is its
	// transport; the record's address is what the last relay dialed.
	switch {
	case len(r.LinkTarget) > 0:
		l.Transport, _, _ = strings.Cut(string(r.LinkTarget), ":")
	case l.Relay == RelayNone && r.Cid.TransportLen > 0:
		l.Transport = string(r.Cid.Transport)
	}
	if l.Relay != RelayNone {
		l.Addr = topologyAddr(string(r.LinkTarget))
	} else if r.Cid.IpAddrLen > 0 {
		l.Addr = topologyAddr(RunnerCIDStr(r.Cid))
	}
	return l
}

// topologyAddr is the host of an address as a cid ("ws:192.0.2.1:80-7") or a
// dial record ("udp:host:1-*", "wss://host/path") writes it, "" for none. For
// vsock it is the VM's context id.
func topologyAddr(s string) string {
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
	_, addr, _ := strings.Cut(s, ":")
	if i := strings.LastIndexByte(addr, '-'); i >= 0 {
		addr = addr[:i]
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	// A dual-stack listener sees an IPv4 peer as ::ffff:192.0.2.1.
	if ip, err := netip.ParseAddr(addr); err == nil {
		return ip.Unmap().String()
	}
	return addr
}

// topologyClients groups the clients' connections by address, both in order.
func topologyClients(conns []protocol.ConnInfo) []TopologyClientAddr {
	by := map[string][]TopologyClient{}
	for i := range conns {
		ci := &conns[i]
		switch ci.Role {
		case protocol.ConnRole_Cli, protocol.ConnRole_Tui, protocol.ConnRole_Webui, protocol.ConnRole_Credential:
		default:
			continue
		}
		c := TopologyClient{CID: string(ci.Cid), Role: ci.Role.Word(), Surface: ci.Surface.Word(), Label: ci.RoleLabel(), ConnectedAt: ci.ConnectedAt}
		c.Transport, _, _ = strings.Cut(c.CID, ":")
		if ci.PrincipalTask.Id != ([16]byte{}) {
			c.PrincipalTask = hex.EncodeToString(ci.PrincipalTask.Id[:])
		}
		addr := topologyAddr(c.CID)
		by[addr] = append(by[addr], c)
	}
	out := make([]TopologyClientAddr, 0, len(by))
	for addr, cs := range by {
		sort.Slice(cs, func(i, j int) bool {
			if cs[i].ConnectedAt != cs[j].ConnectedAt {
				return cs[i].ConnectedAt < cs[j].ConnectedAt
			}
			return cs[i].CID < cs[j].CID
		})
		out = append(out, TopologyClientAddr{Addr: addr, Conns: cs})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Addr < out[j].Addr })
	return out
}

func topologyHostname(h string) string {
	if h == "" {
		return "(no hostname)"
	}
	return h
}

// topologyRelayLoops follows r's relays. The server builds no loop; a listing
// that holds one must still be drawn, and once.
func topologyRelayLoops(r *protocol.RunnerInfo, byID map[protocol.RunnerID]*protocol.RunnerInfo) bool {
	seen := map[protocol.RunnerID]bool{}
	for r != nil {
		if seen[r.Id] {
			return true
		}
		seen[r.Id] = true
		relay, ok := RunnerRelay(*r)
		if !ok {
			return false
		}
		r = byID[relay]
	}
	return false
}

// placeTopologyMachines gives every machine one place and returns them in
// drawing order. A machine with a runner no listed runner relays goes under the
// server; one reached only through others goes under the first placed machine
// that relays one of its runners. What is left is a loop and what hangs off
// it: a machine of the loop goes under the server and the rest follow from it.
func placeTopologyMachines(machines []*TopologyMachine, byKey map[string]*TopologyMachine, byID map[protocol.RunnerID]*protocol.RunnerInfo) []TopologyMachine {
	relayMachine := func(l TopologyLink) *TopologyMachine {
		for id, r := range byID {
			if l.RelayID != "" && id.Hex() == l.RelayID {
				return byKey[topologyMachineKey(r)]
			}
		}
		return nil
	}
	children := map[string][]*TopologyMachine{}
	placed := map[string]bool{}
	var queue []*TopologyMachine
	put := func(m *TopologyMachine, parent string, l TopologyLink) {
		m.Parent, m.Link, m.SameLink = parent, l, true
		for _, r := range m.Runners {
			m.SameLink = m.SameLink && r.Link.sameWay(l)
		}
		placed[m.Key] = true
		children[parent] = append(children[parent], m)
		queue = append(queue, m)
	}
	spread := func() {
		for ; len(queue) > 0; queue = queue[1:] {
			for _, m := range machines {
				if placed[m.Key] {
					continue
				}
				for _, r := range m.Runners {
					if relayMachine(r.Link) == queue[0] {
						put(m, queue[0].Key, r.Link)
						break
					}
				}
			}
		}
	}
	// A connection known to be direct says more than one through a relay that
	// cannot be named, so it is the one that places the box.
	for _, want := range [][]TopologyRelay{{RelayNone}, {RelayMaybe, RelayWithheld, RelayAbsent}} {
		for _, m := range machines {
			for _, r := range m.Runners {
				if !placed[m.Key] && (r.Link.Relay == want[0] || len(want) > 1 && (r.Link.Relay == want[1] || r.Link.Relay == want[2])) {
					put(m, "", r.Link)
				}
			}
		}
	}
	spread()
	for _, m := range machines {
		if placed[m.Key] {
			continue
		}
		// Every runner of an unplaced machine is relayed by one, so following
		// the relays comes back to a machine of the loop.
		for seen := map[string]bool{}; !seen[m.Key]; m = relayMachine(m.Runners[0].Link) {
			seen[m.Key] = true
		}
		put(m, "", m.Runners[0].Link)
		spread()
	}

	var out []TopologyMachine
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		for _, m := range children[parent] {
			m.Depth = depth
			out = append(out, *m)
			walk(m.Key, depth+1)
		}
	}
	walk("", 0)
	return out
}

// TopologyLine is one line of the text form. Key names what the line is about:
// a machine's Key, a runner's or a task's id, a client's cid; "" for text.
type TopologyLine struct {
	Kind string // server | machine | runner | agents | task | more | client | note
	Key  string
	Text string
}

// TopologyTaskRows is how many of a runner's tasks a screen shows before the
// rest are folded.
const TopologyTaskRows = 5

// TopologyLines is the tree the CLI prints and the TUI scrolls: server →
// machine → runner → task. A machine with one runner carries it on its own
// line. rows says how many of a runner's tasks to list (nil: all); the rest are
// counted on a "more" line whose Key is the runner. The key of the unplaced
// tasks, which have no runner line, is "". The clients follow the tree.
func TopologyLines(top Topology, rows func(runnerID string) int) []TopologyLine {
	var out []TopologyLine
	add := func(kind, key, gutter, format string, args ...any) {
		out = append(out, TopologyLine{Kind: kind, Key: key, Text: gutter + OverviewText(fmt.Sprintf(format, args...))})
	}
	add("server", "", "", "server")
	if top.RunnersWithheld {
		add("note", "", "", "(runners %s)", RunnersWithheldNote)
	} else if len(top.Machines) == 0 && !top.RunnersLimited {
		add("note", "", "", "(no runner is connected)")
	}
	if top.RunnersLimited {
		add("note", "", "", "(%s)", RunnersLimitedNote)
	}

	children := map[string][]TopologyMachine{}
	for _, m := range top.Machines {
		children[m.Parent] = append(children[m.Parent], m)
	}
	// taskLines has no gutter yet; key is the runner whose tasks ts are.
	taskLines := func(key string, ts []TopologyTask) []TopologyLine {
		n := len(ts)
		if rows != nil {
			n = min(n, max(rows(key), 0))
		}
		lines := make([]TopologyLine, 0, n+1)
		for _, t := range ts[:n] {
			lines = append(lines, TopologyLine{"task", t.ID, topologyTaskText(t)})
		}
		if n < len(ts) {
			lines = append(lines, TopologyLine{"more", key, fmt.Sprintf("… %d more tasks", len(ts)-n)})
		}
		return lines
	}
	var walk func(parent string, last []bool)
	walk = func(parent string, last []bool) {
		for i, m := range children[parent] {
			at := append(append([]bool(nil), last...), i == len(children[parent])-1)
			kids := len(children[m.Key])
			// runner draws what hangs off r at the given level; after says
			// something else follows at that level.
			runner := func(r TopologyRunner, at []bool, after bool) {
				var lines []TopologyLine
				if r.AgentsVia == "runner" && (len(r.Tasks) > 0 || r.Unlisted > 0) {
					lines = append(lines, TopologyLine{"agents", r.ID, "agents reach the server through this runner (inferred)"})
				}
				lines = append(lines, taskLines(r.ID, r.Tasks)...)
				if r.Unlisted > 0 {
					lines = append(lines, TopologyLine{"note", "", fmt.Sprintf("active tasks not in your list: %d", r.Unlisted)})
				}
				for j, l := range lines {
					sub := append(append([]bool(nil), at...), j == len(lines)-1 && !after)
					add(l.Kind, l.Key, TreePrefix(sub), "%s", l.Text)
				}
			}
			head := fmt.Sprintf("%s %s [%s]", m.Link.Arrow(), topologyHostname(m.Hostname), m.Goos)
			if m.SameLink {
				head += " " + m.Link.AddrText()
			}
			head += fmt.Sprintf(" %d/%d", m.ActiveTasks, m.MaxTasks)
			if len(m.Runners) > 1 {
				head += fmt.Sprintf("  %d runners", len(m.Runners))
			}
			if n := m.Link.RelayNote(); n != "" {
				head += "  (" + n + ")"
			}
			if m.Keys > 1 {
				head += fmt.Sprintf("  (%d keys: maybe %d machines)", m.Keys, m.Keys)
			}
			if len(m.Runners) == 1 {
				r := m.Runners[0]
				add("machine", m.Key, TreePrefix(at), "%s  %s %s", head, shortHex(r.ID), strings.ToLower(r.Status))
				runner(r, at, kids > 0)
			} else {
				add("machine", m.Key, TreePrefix(at), "%s", head)
				for j, r := range m.Runners {
					rAt := append(append([]bool(nil), at...), j == len(m.Runners)-1 && kids == 0)
					text := fmt.Sprintf("runner %s %d/%d %s", shortHex(r.ID), r.ActiveTasks, r.MaxTasks, strings.ToLower(r.Status))
					if !m.SameLink {
						text = r.Link.Arrow() + " " + text + " " + r.Link.AddrText()
						if n := r.Link.RelayNote(); n != "" {
							text += "  (" + n + ")"
						}
					}
					add("runner", r.ID, TreePrefix(rAt), "%s", text)
					runner(r, rAt, false)
				}
			}
			walk(m.Key, at)
		}
	}
	walk("", nil)

	if n := len(top.Unplaced); n > 0 {
		add("note", "", "", "live tasks on a runner not in the list: %d", n)
		lines := taskLines("", top.Unplaced)
		for i, l := range lines {
			add(l.Kind, l.Key, TreePrefix([]bool{i == len(lines)-1}), "%s", l.Text)
		}
	}

	total := 0
	for _, a := range top.Clients {
		total += len(a.Conns)
	}
	if top.ClientsErr != "" {
		add("note", "", "", "clients: %s", top.ClientsErr)
	} else {
		add("note", "", "", "client connections in the list: %d", total)
	}
	for _, a := range top.Clients {
		for _, c := range a.Conns {
			total--
			text := fmt.Sprintf("%s ← %s addr=%s", c.Transport, c.Label, a.Addr)
			if c.PrincipalTask != "" {
				text += "  task " + shortHex(c.PrincipalTask)
			}
			add("client", c.CID, TreePrefix([]bool{total == 0}), "%s", text)
		}
	}
	return out
}

func topologyTaskText(t TopologyTask) string {
	agent := t.Agent
	if agent == "" {
		agent = "-"
	}
	return fmt.Sprintf("%s %s %s %s  %s", shortHex(t.ID), t.Status, agent, t.Repo, t.Now)
}

// TopologyLegend explains the arrows of the text form.
const TopologyLegend = "← the runner dialed, → the server side dialed; agents of a ← runner dial the server themselves (inferred); addr is what the server sees, or the dial record's behind a relay"

// WriteTopology prints top as `harness-cli topology` shows it.
func WriteTopology(w io.Writer, top Topology) {
	for _, l := range TopologyLines(top, nil) {
		fmt.Fprintln(w, l.Text)
	}
	if len(top.Machines) > 0 {
		fmt.Fprintln(w, TopologyLegend)
	}
}
