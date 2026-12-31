package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// ForwardListQuery is what a listing may ask for. A struct rather than a
// parameter per option, and rather than a named variant per option: the second
// spelling was PortForwardListWithEndpointDrops, which overloads a suffix this
// package already spends on something else -- `XWith` means "using the caller's
// own *Client", from when that client was an argument rather than a receiver.
// An option added here is a field; it is never another name.
type ForwardListQuery struct {
	// Task filters to one task id. Empty lists every forward the caller may
	// see.
	Task string

	// AskEndpoints also asks each endpoint of a udp forward what IT dropped,
	// reported under per-hop keys.
	//
	// Off by default because the cost is different in kind: a plain listing is
	// a map walk on the server, this is a telemetry round trip to the client
	// and to the runner for every udp forward. An endpoint that does not answer
	// leaves its keys absent rather than zero.
	AskEndpoints bool
}

// PortForwardListWith queries the server for the forwards this caller may see.
// Reuses the caller's existing *Client — no extra dial. Wire path is the same
// three steps as ConnListWith (cli/conns.go:28): round-trip, pick up the
// server-initiated send-stream by id, read to EOF, decode.
func (c *Client) PortForwardListWith(ctx context.Context, q ForwardListQuery) ([]protocol.PortForwardInfo, error) {
	var wq protocol.PortForwardListQuery
	if q.AskEndpoints {
		wq.AskEndpoints = 1
	}
	if q.Task != "" {
		tid, err := parseTaskIDHex(q.Task)
		if err != nil {
			return nil, fmt.Errorf("forward ls: parse task id: %w", err)
		}
		wq.TaskId = tid
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ListPortForwards}}
	req.SetListPortForwards(wq)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, err
	}
	lr := resp.ListPortForwards()
	if lr == nil {
		return nil, fmt.Errorf("expected ListPortForwards response, got kind=%v", resp.Kind)
	}
	if lr.StreamId == 0 {
		return nil, fmt.Errorf("server returned no stream id (could not allocate)")
	}
	st := waitForReceiveStream(ctx, c.Transport(), trsf.StreamID(lr.StreamId))
	if st == nil {
		return nil, fmt.Errorf("forward-list stream %d not visible after response", lr.StreamId)
	}
	var raw []byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, eof, err := st.ReadDirect(64 * 1024)
		if err != nil {
			return nil, fmt.Errorf("forward-list stream read: %w", err)
		}
		if len(data) > 0 {
			raw = append(raw, data...)
		}
		if eof {
			break
		}
	}
	body := &protocol.PortForwardListResultBody{}
	if err := body.DecodeExact(raw); err != nil {
		return nil, fmt.Errorf("decode PortForwardListResultBody (%d bytes): %w", len(raw), err)
	}
	return body.Forwards, nil
}

// PortForwardList opens a fresh Client, lists, and closes it. For short-lived
// harness-cli invocations only — TUI/WebUI hold a *Client and call the With form.
func PortForwardList(ctx context.Context, peerCID objproto.ConnectionID, q ForwardListQuery) ([]protocol.PortForwardInfo, error) {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.PortForwardListWith(ctx, q)
}

// KillPortForwardWith closes one registered forward by id.
func (c *Client) KillPortForwardWith(ctx context.Context, id uint64) error {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_KillPortForward}}
	req.SetKillPortForward(protocol.KillPortForwardRequest{ForwardId: id})
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return err
	}
	kr := resp.KillPortForward()
	if kr == nil {
		return fmt.Errorf("expected KillPortForward response, got kind=%v", resp.Kind)
	}
	return killStatusError(kr.Status, id)
}

// killStatusError maps a kill answer to the error a caller prints; nil for Ok.
func killStatusError(s protocol.KillPortForwardStatus, id uint64) error {
	switch s {
	case protocol.KillPortForwardStatus_Ok:
		return nil
	case protocol.KillPortForwardStatus_NoSuchForward:
		return fmt.Errorf("forward kill: no such forward %d (unknown, or not in the scope of a forward bit you hold for its direction and place)", id)
	case protocol.KillPortForwardStatus_OutsideCondition:
		return fmt.Errorf("forward kill: forward %d's host and port are outside the grant condition on your forward bit (whoami: conditions=)", id)
	}
	return fmt.Errorf("forward kill: server error (status=%d)", s)
}

// KillPortForward is the short-lived-CLI form of KillPortForwardWith.
func KillPortForward(ctx context.Context, peerCID objproto.ConnectionID, id uint64) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.KillPortForwardWith(ctx, id)
}

// PortForwardSpecString renders the forward's endpoints as one column. An
// in-process client endpoint has no address to show on the client side, so it
// says so instead of printing the empty bind pair as ":0".
func PortForwardSpecString(fi *protocol.PortForwardInfo) string {
	if fi.Direction == protocol.PortForwardDirection_Link {
		// A link has no listener and no target; its two addresses are the spec.
		if l := fi.Link(); l != nil {
			return IPLinkSpecString(l)
		}
		// Reached only from a peer whose link shape this build does not know.
		return "ip (no link config)"
	}
	listen := fmt.Sprintf("%s:%d", fi.BindAddr, fi.BindPort)
	switch {
	case fi.Direction == protocol.PortForwardDirection_Remote:
		listen = "runner:" + listen
	case fi.ClientEndpoint.IsInProcess():
		listen = inProcessLabel(fi.ClientEndpoint)
	}
	return fmt.Sprintf("%s -> %s:%d%s", listen, fi.TargetHost, fi.TargetPort,
		protocolSuffix(fi.Protocol))
}

// protocolSuffix is the "/udp" a udp row carries and a tcp row does not.
//
// Asymmetric on purpose, and it is the same asymmetry the parser has: no suffix
// MEANS tcp, so printing "/tcp" would make every row that existed before this
// axis render differently under a reader who had not changed anything. It also
// keeps PortForwardConfigSpec's output identical to what an operator would have
// typed, which is what makes a saved workspace round-trip.
func protocolSuffix(p protocol.ForwardProtocol) string {
	if p == protocol.ForwardProtocol_Udp {
		return "/udp"
	}
	return ""
}

// PortForwardDirFlag renders the direction as the CLI flag that creates it.
func PortForwardDirFlag(d protocol.PortForwardDirection) string {
	switch d {
	case protocol.PortForwardDirection_Remote:
		return "-R"
	case protocol.PortForwardDirection_Link:
		return "--ip"
	}
	return "-L"
}

// PortForwardPlace names where the runner's end of a forward is: "task", where
// the task's agent runs, or "host", the runner's host. An ip link's end is
// always the host's (it has a bit of its own, forward_link). Every row has one,
// and every surface prints it. One implementation for the CLI, the TUI and the
// browser.
func PortForwardPlace(fi *protocol.PortForwardInfo) string {
	return forwardPlaceWord(fi.Host() || fi.Direction == protocol.PortForwardDirection_Link)
}

func forwardPlaceWord(host bool) string {
	if host {
		return "host"
	}
	return "task"
}

// PortForwardInfoLines returns the header plus one line per forward, matching
// the shape of ConnInfoLines.
func PortForwardInfoLines(fs []protocol.PortForwardInfo) []string {
	lines := []string{"PORT FORWARDS"}
	if len(fs) == 0 {
		return append(lines, "  (none)")
	}
	lines = append(lines, fmt.Sprintf("  %-6s  %-4s  %-12s  %-40s  %s", "ID", "DIR", "TASK", "SPEC", "ORIGIN"))
	for i := range fs {
		fi := &fs[i]
		lines = append(lines, fmt.Sprintf("  %-6d  %-4s  %-12s  %-40s  %s",
			fi.ForwardId, PortForwardDirFlag(fi.Direction), PrincipalShort(fi.TaskId.Id[:]),
			PortForwardSpecString(fi), PortForwardOrigin(fi)))
		// A second line rather than five more columns: the spec and origin
		// columns are already 40 and open-ended, and a row that wraps in a
		// normal terminal is worse than one that takes two lines on purpose.
		lines = append(lines, "          "+PortForwardTrafficLine(fi))
	}
	return lines
}

// PortForwardTrafficLine renders what a forward has carried. Exported because
// all three operator surfaces show the same values, and the browser reaches
// this function over the wasm bridge rather than re-deriving the format in JS.
//
// Every field prints, including zeros: `conns=0/0 to-target=0` says the forward
// is idle, while a blank would say the row does not report traffic. `last` is
// the one field that reads as a word — it has no measurement to show until the
// first byte, which is different from a zero duration.
//
// A forward whose bytes do not come to the server has none of these values.
// It says so: the zeros on the wire would read as an idle forward.
func PortForwardTrafficLine(fi *protocol.PortForwardInfo) string {
	if !PortForwardReadHere(fi) {
		return fmt.Sprintf("place=%s  route=%s  traffic=unknown (%s: the server does not see it, and cannot tap it)",
			PortForwardPlace(fi), fi.Route, fi.Route) + forwardPathText(fi) + forwardDropsText(fi)
	}
	last := "never"
	if fi.LastActivityUnixMs != 0 {
		last = time.Since(time.UnixMilli(int64(fi.LastActivityUnixMs))).Truncate(time.Second).String() + " ago"
	}
	line := fmt.Sprintf("place=%s  route=%s  to-target=%s  from-target=%s  last=%s  taps=%d",
		PortForwardPlace(fi), fi.Route, FormatByteCount(fi.BytesToTarget), FormatByteCount(fi.BytesFromTarget),
		last, fi.Taps)
	// A link has no connections and no flows, so it has no conns to report --
	// gated on the direction, which is whether the subject exists, never on
	// the value. Every other row prints conns=0/0 when idle.
	if fi.Direction != protocol.PortForwardDirection_Link {
		line = fmt.Sprintf("conns=%d/%d  ", fi.ConnsOpen, fi.ConnsTotal) + line
	}
	// Gated on the KEY being present, not on protocol and not on the values.
	// A tcp forward reports no datagram counters at all — a different statement
	// from zero — while a udp row that has dropped nothing still prints
	// `oversize=0`, because "nothing has overflowed yet" is the answer an
	// operator needs and a blank there would read as "this row does not report
	// it". The existence condition now lives in the row rather than in a
	// protocol test each surface repeats.
	mtu, ok := fi.Counter(protocol.ForwardCounterKey_MaxDatagramSize)
	if !ok {
		return line
	}
	// mtu is printed beside the drops because neither says much alone: it is
	// the size that explains them, and it MOVES with PLPMTUD, so what a listing
	// shows is the value that applied to the most recent packet.
	return line + fmt.Sprintf("  mtu=%d", mtu) + forwardDropsText(fi)
}

// PortForwardReadHere reports whether the server carries the forward's bytes in
// the clear, and so counts them. Every surface asks it before showing a count.
func PortForwardReadHere(fi *protocol.PortForwardInfo) bool {
	return fi.Route == protocol.DataPlaneRoute_Splice
}

// forwardPathText is the path a direct forward took: which of the runner's
// addresses answered, and the round trip when it was found. unknown while it is
// looked for, when the client's word of it was lost, and for a client from before
// the checks.
func forwardPathText(fi *protocol.PortForwardInfo) string {
	if fi.Route != protocol.DataPlaneRoute_Direct {
		return ""
	}
	kind, ok := fi.Counter(protocol.ForwardCounterKey_DirectPathKind)
	if !ok {
		return "  path=unknown"
	}
	rtt, _ := fi.Counter(protocol.ForwardCounterKey_DirectPathRttUs)
	return fmt.Sprintf("  path=%s(%s)", protocol.CandidateKind(kind), protocol.PathRTT(time.Duration(rtt)*time.Microsecond))
}

// forwardDropsText is what each hop that reported has dropped.
func forwardDropsText(fi *protocol.PortForwardInfo) string {
	line := ""
	// One group per hop that reported. The relay always does; the endpoints do
	// only when the listing asked them, so their absence here means "not asked"
	// rather than "nothing dropped".
	for _, hop := range []protocol.ForwardHop{protocol.ForwardHopRelay, protocol.ForwardHopClient, protocol.ForwardHopRunner} {
		k := protocol.ForwardDropKeys(hop)
		over, ok := fi.Counter(k[0])
		if !ok {
			continue
		}
		cong, _ := fi.Counter(k[1])
		queue, _ := fi.Counter(k[2])
		line += fmt.Sprintf("  %s: oversize=%d congested=%d queued=%d", hop, over, cong, queue)
	}
	return line
}

// portForwardJSON is the single source of truth for the JSON shape of a
// PortForwardInfo. A struct (not map[string]any) keeps field order stable
// across JSON Lines output.
type portForwardJSON struct {
	ForwardID      uint64 `json:"forward_id"`
	Dir            string `json:"dir"`
	Task           string `json:"task"`
	BindAddr       string `json:"bind_addr"`
	BindPort       uint16 `json:"bind_port"`
	TargetHost     string `json:"target_host"`
	TargetPort     uint16 `json:"target_port"`
	ClientEndpoint string `json:"client_endpoint"`
	OriginKind     string `json:"origin_kind"`
	OriginSurface  string `json:"origin_surface"`
	OriginCid      string `json:"origin_cid"`
	// What this forward carries and how. On EVERY row: a consumer scripting
	// against JSON reads a key's absence as a different shape, not as a
	// default, so these cannot be omitted for tcp the way the rendered line
	// omits the datagram columns.
	Protocol string `json:"protocol"`
	Route    string `json:"route"`
	// "task" or "host" (PortForwardPlace), on every row.
	Place string `json:"place"`
	// Traffic. Always emitted, zeros included — the JSON form carries
	// everything, with no elision.
	// null, never 0, on a row the server does not carry (route is not splice).
	BytesToTarget      *uint64 `json:"bytes_to_target"`
	BytesFromTarget    *uint64 `json:"bytes_from_target"`
	ConnsTotal         *uint64 `json:"conns_total"`
	ConnsOpen          *uint32 `json:"conns_open"`
	Taps               uint16  `json:"taps"`
	LastActivityUnixMs *uint64 `json:"last_activity_unix_ms"`
	// Every counter the server sent, by its own name. Nothing here enumerates
	// them, the way TrsfSampler.ObserveJSON does not: a counter added to a
	// forward reaches this output with no edit here. Absent on a row that
	// carries none — a tcp forward — which is the same existence statement the
	// rendered line makes.
	Counters map[string]uint64 `json:"counters,omitempty"`
	// The link of an ip row, present exactly when protocol is ip.
	Link *ipLinkJSON `json:"link,omitempty"`
}

// ipLinkJSON is a link's configuration in the JSON forms. Addresses as text,
// not bytes: a consumer compares them with what it typed into --ip.
type ipLinkJSON struct {
	ClientAddr string `json:"client_addr"`
	RunnerAddr string `json:"runner_addr"`
	PrefixLen  uint8  `json:"prefix_len"`
	// null when the ends follow the path: each knows only its own.
	Mtu *uint16 `json:"mtu"`
}

func linkJSON(fi *protocol.PortForwardInfo) *ipLinkJSON {
	l := fi.Link()
	if l == nil {
		return nil
	}
	j := &ipLinkJSON{ClientAddr: l.ClientPrefix().Addr().String(), RunnerAddr: l.RunnerPrefix().Addr().String(),
		PrefixLen: l.PrefixLen}
	if l.Mtu != protocol.IpLinkFollowPath {
		j.Mtu = &l.Mtu
	}
	return j
}

// clientEndpointJSON renders the JSON contract's own spelling for the enum:
// "os_socket" / "in_process". Deliberately not
// strings.ToLower(fi.ClientEndpoint.String()) — the generated String() produces
// "OsSocket" / "InProcess", which lowercases to "ossocket" / "inprocess". The
// JSON key names and values are the wire contract a consumer scripts against,
// not the generator's label spelling.
func clientEndpointJSON(k protocol.ClientEndpointKind) string {
	// The PREDICATE, not a member list: this used to switch on the single
	// in_process member with `default: os_socket`, so every kind added to the
	// enum would have been reported here as a socket — a lie about the one
	// property this field exists to carry, in the form consumers script
	// against. The specific kind is not exposed in JSON: `in_process` is the
	// contract that already shipped, and narrowing it per kind would change
	// what an existing consumer reads.
	if k.IsInProcess() {
		return "in_process"
	}
	return "os_socket"
}

// inProcessLabel names WHAT the in-process client is, for the one place the
// three UIs render a forward's client side.
//
// `(in-process)` alone said four different things at once, and the operator's
// question was the reasonable one: a row nobody recognises gives no basis for
// deciding whether killing it is safe. The ssh gateway's row holds a remote
// editor's entire session open and read exactly like a preview pin.
//
// The bare member keeps the old label rather than gaining a new one: it is what
// a client older than the split sends, and "in-process, kind unsaid" is exactly
// what it means.
func inProcessLabel(k protocol.ClientEndpointKind) string {
	switch k {
	case protocol.ClientEndpointKind_InProcessStdio:
		return "(stdio)"
	case protocol.ClientEndpointKind_InProcessHttp:
		return "(http)"
	case protocol.ClientEndpointKind_InProcessPane:
		return "(pane)"
	case protocol.ClientEndpointKind_InProcessPreview:
		return "(preview)"
	case protocol.ClientEndpointKind_InProcessSshGateway:
		return "(ssh-gateway)"
	}
	// Reached by the bare member AND by a kind a NEWER peer knows and this
	// build does not — the wire round-trips an unknown enum value unchanged,
	// so this is a live path, not a defensive default.
	return "(in-process)"
}

// PortForwardInfoJSONLine returns one JSON object (single line, no trailing
// newline) for a PortForwardInfo.
func PortForwardInfoJSONLine(fi *protocol.PortForwardInfo) string {
	b, _ := json.Marshal(portForwardJSON{
		ForwardID:      fi.ForwardId,
		Dir:            PortForwardDirFlag(fi.Direction),
		Task:           taskIDStr(fi.TaskId.Id[:]),
		BindAddr:       string(fi.BindAddr),
		BindPort:       fi.BindPort,
		TargetHost:     string(fi.TargetHost),
		TargetPort:     fi.TargetPort,
		ClientEndpoint: clientEndpointJSON(fi.ClientEndpoint),
		OriginKind:     fi.Origin.Kind.Word(),
		OriginSurface:  fi.Origin.Surface.Word(),
		OriginCid:      string(fi.OriginCid),

		// The schema's own string tags ("tcp"/"udp", "splice"/…), which are the
		// spelling the operator types and the wire carries. Not
		// strings.ToLower(String()) — that is the generator's label, and the
		// JSON contract is not the generator's to name (see clientEndpointJSON
		// for where relying on it went wrong).
		Protocol: fi.Protocol.String(),
		Route:    fi.Route.String(),
		Place:    PortForwardPlace(fi),

		BytesToTarget:      ifReadHere(fi, &fi.BytesToTarget),
		BytesFromTarget:    ifReadHere(fi, &fi.BytesFromTarget),
		ConnsTotal:         ifReadHere(fi, &fi.ConnsTotal),
		ConnsOpen:          ifReadHere(fi, &fi.ConnsOpen),
		Taps:               fi.Taps,
		LastActivityUnixMs: ifReadHere(fi, &fi.LastActivityUnixMs),

		Counters: forwardCountersMap(fi),
		Link:     linkJSON(fi),
	})
	return string(b)
}

// ifReadHere is v, or nil when the server does not see what v counts.
func ifReadHere[T any](fi *protocol.PortForwardInfo, v *T) *T {
	if !PortForwardReadHere(fi) {
		return nil
	}
	return v
}

// PortForwardOrigin renders "caller cid" for the ORIGIN column, e.g.
// "cli ws:…-ab". Exported so every operator surface (harness-cli's `forward
// ls`, the TUI's forwards modal) renders "origin" identically — the CID half
// is what actually distinguishes two forwards with an identical spec started
// by different clients, which is the whole point of a shared registry.
func PortForwardOrigin(fi *protocol.PortForwardInfo) string {
	return fi.Origin.Label() + " " + string(fi.OriginCid)
}

// ForwardOptions are what follows the spec in a workspace `forward` value and
// in the TUI's forward line, spelled as the command line spells them:
// `-L 3000 --host --route direct`.
type ForwardOptions struct {
	Host  bool
	Route protocol.DataPlaneRoute
}

// Suffix is what a value ends in: a flag for each option that is not the
// default, and the leading space.
func (o ForwardOptions) Suffix() string {
	s := ""
	if o.Host {
		s += " --host"
	}
	if o.Route != protocol.DataPlaneRoute_Splice {
		s += " --route " + o.Route.String()
	}
	return s
}

// SplitForwardOptions takes the options off the end of a value's spec part.
func SplitForwardOptions(spec string) (string, ForwardOptions, error) {
	var o ForwardOptions
	f := strings.Fields(spec)
	for n := len(f); n > 0; n = len(f) {
		word, route := "", false
		switch {
		case f[n-1] == "--host":
			o.Host = true
			f = f[:n-1]
			continue
		case strings.HasPrefix(f[n-1], "--route="):
			word, route = strings.TrimPrefix(f[n-1], "--route="), true
			f = f[:n-1]
		case n > 1 && f[n-2] == "--route":
			word, route = f[n-1], true
			f = f[:n-2]
		}
		if !route {
			break
		}
		r, err := verb.ParseDataPlaneRoute(word)
		if err != nil {
			return "", o, fmt.Errorf("--route: %w", err)
		}
		o.Route = r
	}
	return strings.Join(f, " "), o, nil
}

// PortForwardConfigSpec renders a registered forward as the `-L …` / `-R …`
// value a workspace config holds, and reports whether it can be rendered at
// all. It is a SECOND renderer on purpose: PortForwardSpecString above writes
// `bind -> target` for a person reading `forward ls`, which is not a spec any
// parser accepts.
//
// ok is false for an in-process client endpoint. Per the schema
// (runner/protocol/message.bgn, ClientEndpointKind), such a forward's
// client-side address pair is EMPTY — a raw TUI pane, a WebUI preview pin, a -W
// stdio splice — so there is no local port to write down and nothing an apply
// could re-establish. That test lives here, once, rather than at each caller.
//
// The four-field [bind:]port:host:port form is used rather than the three-field
// short form so a non-default bind address survives a save/apply round trip.
//
// ok is also false for a link. Its endpoint IS os_socket -- the tun is an OS
// device -- so the refusal is on the direction: rendered here it would come out
// as `-L :0::0` and re-apply as a tcp forward.
func PortForwardConfigSpec(fi *protocol.PortForwardInfo) (string, bool) {
	if fi.Direction == protocol.PortForwardDirection_Link {
		return "", false
	}
	if fi.ClientEndpoint != protocol.ClientEndpointKind_OsSocket {
		return "", false
	}
	// The protocol suffix is part of the SPEC, so it has to survive here or a
	// saved workspace re-applies a udp forward as a tcp one — silently, and
	// with the wrong thing listening on the port.
	spec := fmt.Sprintf("%s %s:%d:%s:%d%s", PortForwardDirFlag(fi.Direction),
		fi.BindAddr, fi.BindPort, fi.TargetHost, fi.TargetPort,
		protocolSuffix(fi.Protocol))
	// The place and the route survive for the same reason: without them a
	// forward to the runner's host would be saved as one into the task's
	// environment, and one the server cannot read as one it can.
	return spec + ForwardOptions{Host: fi.Host(), Route: fi.Route}.Suffix(), true
}

// PortForwardDatagramCell renders a datagram row's (udp, ip) accounting
// compactly enough for a table cell, and an EMPTY string for a tcp row.
//
// Empty is an existence gate, not a value gate: a tcp forward has no max
// datagram size and cannot drop a datagram, so there is nothing to report. A
// udp row with nothing dropped renders `1169 0/0/0` — the zeros are the answer
// to "is anything being dropped", and a blank there would read as "this row
// does not report it".
//
// The drop order is oversize/congested/queued, matching PortForwardTrafficLine
// so an operator reading both surfaces does not have to learn two orders. It is
// the terse form on purpose: the traffic line names each one, and this is the
// cell that has to fit beside eight others.
func PortForwardDatagramCell(fi *protocol.PortForwardInfo) string {
	if !fi.Protocol.CarriesDatagrams() {
		return ""
	}
	mtu, ok := fi.Counter(protocol.ForwardCounterKey_MaxDatagramSize)
	if !ok {
		return ""
	}
	k := protocol.ForwardDropKeys(protocol.ForwardHopRelay)
	over, _ := fi.Counter(k[0])
	cong, _ := fi.Counter(k[1])
	queue, _ := fi.Counter(k[2])
	return fmt.Sprintf("%d %d/%d/%d", mtu, over, cong, queue)
}

// forwardCountersMap is the counter list as a name-keyed object, for the JSON
// surfaces. A key this build does not know still appears, under the enum's
// numeric fallback name, rather than being silently dropped.
func forwardCountersMap(fi *protocol.PortForwardInfo) map[string]uint64 {
	if len(fi.Counters) == 0 {
		return nil
	}
	m := make(map[string]uint64, len(fi.Counters))
	for _, c := range fi.Counters {
		m[c.Key.String()] = c.Value
	}
	return m
}
