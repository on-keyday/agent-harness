package server

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// RunnerEntry holds the current state of a connected runner.
//
// Read methods (Get, List, Candidates) return value snapshots; callers
// may freely read the returned values. All mutations go through the
// Add / Remove / BindTask / UnbindTask / NoteTaskActivity methods.
//
// Conn is set by the server when registering and is the path through which
// every runner request reaches the runner. The value-snapshot semantics still hold
// (the field is a copy of an interface value). Conn may be nil if the entry
// was constructed without an active connection (e.g. in tests).
//
// ActiveTasks is a set of task IDs (hex strings) currently bound to this
// runner. len(ActiveTasks) is the current load; capacity is MaxTasks.
type RunnerEntry struct {
	// ID is the CONNECTION this entry describes, and it is the registry's key.
	//
	// A typed ConnectionID rather than its String(), which is what this field
	// held while its own comment read `// = objproto.ConnectionID.String()`.
	// Beside it sits Identity, a protocol.RunnerID — a different thing whose
	// hex is also a string — and the two were interchangeable to the compiler.
	// readopt.go duly passed an identity hex to BindTask, which keys on THIS,
	// so the lookup missed, the bool was discarded, and a re-adopted task was
	// bound to nothing: invisible to failAndRevokeTasksOf, its row stuck
	// non-terminal for good. TaskEntry.AssignedTo was typed for this exact
	// confusion one change earlier; the registry is where it came back.
	//
	// Typed, an identity cannot be passed here at all — there is no conversion
	// from a hex string to a ConnectionID that does not go through a parse
	// that would fail.
	ID objproto.ConnectionID
	// Identity is the runner PROCESS behind this connection, from
	// RunnerHello.runner_id. Unlike ID it survives that process's reconnects,
	// which is the whole reason it exists: a credential keyed on it then
	// outlives a connection. Zero for a runner that predates the field.
	Identity protocol.RunnerID
	Hostname string // from RunnerHello.hostname
	// GOOS is runtime.GOOS on the runner's host, from RunnerHello.goos. Empty
	// for a runner that predates the field — reported as "unknown" rather than
	// guessed, because guessing it is what this exists to stop.
	GOOS string
	// Build is the commit the runner process was built from
	// (RunnerHello.build); nil for a runner whose hello predates it, which a
	// client shows as unreported. Fixed for the process's life, never mutated
	// after Add, so snapshot shares it.
	Build *protocol.RunnerBuild
	// BuildOrder is where that commit sits in the history
	// (RunnerHello.build_order); nil for a runner whose hello predates it. As
	// Build, never mutated after Add.
	BuildOrder   *protocol.BuildOrder
	AllowedRoots []string // POSIX '/'-paths, path.Clean'd at Hello receipt (wire-format)
	MaxTasks     int      // from RunnerHello.max_tasks (>=1)
	AgentBin     string   // from RunnerHello.agent_bin (basename of --agent-bin)
	// AgentProfiles is the ordered list of agent profile names advertised in
	// RunnerHello.AgentProfiles. The first entry is this runner's default
	// (see DefaultProfile). Empty for legacy runners that don't advertise any
	// profiles — HasProfile/DefaultProfile fall back to AgentBin in that case.
	AgentProfiles  []string
	SkillsInjected bool // from RunnerHello.skills_injected
	// RootModes are the per-root modes the hello declared, one per
	// AllowedRoots entry in the same order (roots-file spec D4); nil for a
	// runner from before them, which is never sent a task's recorded mode on
	// an open (§5.4) and whose tasks get no recorded mode at assignment.
	RootModes []protocol.TaskWorkMode
	// RootsFileError is the reason the runner's last reread of its roots
	// file failed ("" = it read well, or was never reread); its roots above
	// are then the ones still in use (roots-reload spec R4).
	RootsFileError string
	// AgentsFileError is RootsFileError for the runner's agents file
	// (RunnerAgents.error).
	AgentsFileError string
	// Transcripts: the runner answers transcript requests (RunnerHello's
	// transcripts bit, pillar B). One without it is never sent one: an unknown
	// request type makes it drop the connection.
	Transcripts bool
	// TranscriptMessages: the runner answers TranscriptOp.messages
	// (RunnerHello.features, version 3). One without it answers that op with
	// a header a client cannot tell from a cut stream, so it is never sent one.
	TranscriptMessages bool
	// TranscriptTiming: the same for TranscriptOp.timing.
	TranscriptTiming bool
	// TranscriptUsage: the same for TranscriptOp.usage.
	TranscriptUsage bool
	// TranscriptStores: it reads only the stores a transcript request names
	// (RunnerTranscriptRequest.stores). One without it would read them all.
	TranscriptStores bool
	// UsageSamples: it answers RunnerRequestType.sample_usage.
	UsageSamples bool
	// RunnerUpdate: the runner answers run_update (RunnerHello.features); one
	// without it is never sent one, whatever it advertised.
	RunnerUpdate bool
	// UpdateTargets: the targets its roots file can update, as it last sent
	// them (update_targets); replaced whole, never mutated in place.
	UpdateTargets []string
	// RunnerMaintenance: the runner answers run_maintenance
	// (RunnerHello.features); one without it is sent run_update only, and
	// only for "update" (maintenance operations).
	RunnerMaintenance bool
	// EditRoots: the runner answers edit_roots (RunnerHello.features); one
	// without it is never sent one. RemoteEdit: its roots file in use agrees
	// to be changed that way (RunnerConfig.remote_edit).
	EditRoots  bool
	RemoteEdit bool
	// DataRoutes: its file_and_forward_routes setting, as it last sent it
	// (RunnerConfig). DataRoutesKnown: it has one, and takes a port forward's
	// grant. The runner is what refuses; this copy answers sooner and names
	// the routes that are left.
	DataRoutes      protocol.DataRoutePolicy
	DataRoutesKnown bool
	// DirectSocket: it sent direct_socket, so it takes part in direct attempts
	// with a socket of its own; one that did not is sent no request about them.
	// Observer is its roots file's observer, "" for none.
	DirectSocket bool
	Observer     string
	// Maintenance: the entries it last sent in maintenance_targets; nil =
	// none sent (maintTargets then reads UpdateTargets). Replaced whole.
	Maintenance []MaintTarget
	// OneshotSessions: the runner honours OpenExec's oneshot bit (A3, A-D29).
	// A --oneshot task is never placed on one without it: it would ignore the
	// bit and start the interactive argv.
	OneshotSessions bool
	// HostLogs: the runner answers RunnerRequestType.host_log (pillar C, C-D5).
	// One without it is never sent one: an unknown request type makes it drop
	// the connection.
	HostLogs bool
	// IsolatedState: a profile of this runner passes --isolated-state to its
	// agent wrapper (RunnerHello.isolated_state), so its agents' state is not
	// the host's. Part of Host(): it keeps a read about a task that ran
	// without isolation off a runner whose agents' stores are elsewhere.
	IsolatedState bool
	// Key is the enrolled Ed25519 key this connection authenticated with
	// (AuthRole.runner). The gate admits no runner without one; nil only in
	// test wiring that leaves RunnerHandler.AuthOf unset.
	Key ed25519.PublicKey
	// Bound is the binding of Key at registration (bound enrollment, C2): the
	// task ids (hex) this runner may take; nil = unbound, any task. Read once
	// from the key store: a binding is fixed at enroll, and unenrolling a key
	// in use closes the runners on it, so it cannot go stale under a live
	// entry. Never mutated after Add, so snapshot shares it.
	Bound            map[string]struct{}
	ActiveTasks      map[string]struct{} // task_id (hex) set; len() = current load
	ConnectedAt      time.Time
	LastTaskActivity time.Time
	Conn             ConnHandle // set by server.go on registration; nil in zero-value / test stubs

	// Via, when non-nil, is the proxy_runner this runner was registered
	// through via Phase C (--via). nil for Phase A direct and reverse-dial
	// (runner.Connect) registrations. Walking Via.Via.Via... terminates at an
	// entry whose Via is nil (= a hop reachable from server without any proxy).
	// It is the proxy's entry as it was at that registration: the proxy may be
	// on another connection since, so send to it only through the registry's
	// current entry for its Identity (walkAndDispatchUpstreamHops).
	Via *RunnerEntry

	// ViaDialAddr = protocol.RunnerIDToConnID(target) captured at Phase C
	// HandleWithVia time. Only Transport + Addr are load-bearing — the ID
	// portion happens to carry admin's UniqueNumber but no consumer reads it.
	// Zero for Phase A direct + reverse-dial registrations.
	//
	// For chained relay setup, this is the addr each upstream hop uses for its
	// SetProxy.allocate when forwarding traffic to this runner.
	ViaDialAddr objproto.ConnectionID

	// Link is how this runner is connected (RunnerInfo.link): dialed_in for an
	// accepted connection, else the DialOrigin's. LinkRecord is the dial
	// record's id for dial_record; LinkVia the relay runner for via.
	// LinkTarget is the record's candidate that answered (dial_record only).
	Link       protocol.RunnerLink
	LinkRecord uint32
	LinkVia    protocol.RunnerID
	LinkTarget string

	// HostStats is the latest reading of the runner's machine
	// (RunnerMessageType.host_stats), received at HostStatsAt on the server's
	// clock; nil until the first. Replaced whole on each reading, never
	// mutated, so snapshot shares it.
	HostStats   *protocol.HostStats
	HostStatsAt time.Time
	// HostCPU is the latest usage of its logical CPUs
	// (RunnerMessageType.host_cpu_usage), kept the same way.
	HostCPU   *protocol.HostCpuUsage
	HostCPUAt time.Time
	// Machine is what kind of machine it runs on
	// (RunnerMessageType.host_machine); nil: the runner sent none.
	Machine *protocol.MachineKind

	// Draining: the runner is given no new task (runner drain). Set from
	// Registry.drained, which is what outlives this connection.
	Draining bool
}

// snapshot copies e for a caller outside r.mu. ActiveTasks is cloned: a plain
// *e copies the map header, so the "snapshot" kept reading — and a range over
// it kept iterating — the live set BindTask/UnbindTask write under r.mu.
// Every value copy of a registry entry goes through here. Caller holds r.mu.
func (e *RunnerEntry) snapshot() RunnerEntry {
	c := *e
	c.ActiveTasks = maps.Clone(e.ActiveTasks)
	return c
}

// RunnerHost is what a runner keeps across its own restarts, where its
// Identity does not: the enrolled key it authenticates with, the hostname it
// reports, and whether its agents' state is isolated. Two runners with equal
// hosts read the same files for a task — the agent stores under their home,
// the repo and its worktrees, their log — so either may answer a READ-ONLY
// query about a task the other ran (ReadRunner). Nothing that writes or runs
// anything is ever routed by it.
type RunnerHost struct {
	Key           ed25519.PublicKey
	Hostname      string
	IsolatedState bool
}

// Known reports whether h can match another runner at all: a runner without
// an enrolled key (test wiring) or without a hostname matches none.
func (h RunnerHost) Known() bool {
	return len(h.Key) == ed25519.PublicKeySize && h.Hostname != ""
}

// Same reports whether o is a runner on the same host as h, by every field.
func (h RunnerHost) Same(o RunnerHost) bool {
	return h.Known() && o.Known() && h.Key.Equal(o.Key) && h.Hostname == o.Hostname && h.IsolatedState == o.IsolatedState
}

// hostKeyToWAL is h's key as a WAL record holds it; "" for none.
func hostKeyToWAL(h RunnerHost) string {
	if len(h.Key) == 0 {
		return ""
	}
	return hex.EncodeToString(h.Key)
}

// hostFromWAL is the RunnerHost a task_assigned record holds. A key that does
// not decode to a public key replays as none, which matches no runner.
func hostFromWAL(ev WALEvent) RunnerHost {
	h := RunnerHost{Hostname: ev.RunnerHostname, IsolatedState: ev.RunnerIsolated}
	if raw, err := hex.DecodeString(ev.RunnerKey); err == nil && len(raw) == ed25519.PublicKeySize {
		h.Key = ed25519.PublicKey(raw)
	}
	return h
}

// Host is the entry's RunnerHost.
func (e RunnerEntry) Host() RunnerHost {
	return RunnerHost{Key: e.Key, Hostname: e.Hostname, IsolatedState: e.IsolatedState}
}

// takes reports whether the runner's key binding admits taskID (hex): any
// task when unbound; when bound, only a task in the binding, never "" (no task
// yet), which matches no binding.
// rootMode is the mode of the root repo equals (protocol.RootMatches, as
// Candidates matches it), false for a runner without per-root modes or a repo
// that is none of its roots.
func (e RunnerEntry) rootMode(repo string) (protocol.TaskWorkMode, bool) {
	if e.RootModes == nil {
		return protocol.TaskWorkMode{}, false
	}
	for i, root := range e.AllowedRoots {
		if i < len(e.RootModes) && protocol.RootMatches(root, repo) {
			return e.RootModes[i], true
		}
	}
	return protocol.TaskWorkMode{}, false
}

func (e RunnerEntry) takes(taskID string) bool {
	if e.Bound == nil {
		return true
	}
	_, ok := e.Bound[taskID]
	return taskID != "" && ok
}

// boundTaskIDs is Bound as sorted task ids, for the wire; nil when unbound.
func (e RunnerEntry) boundTaskIDs() []protocol.TaskID {
	if e.Bound == nil {
		return nil
	}
	hexes := make([]string, 0, len(e.Bound))
	for id := range e.Bound {
		hexes = append(hexes, id)
	}
	sort.Strings(hexes)
	out := make([]protocol.TaskID, 0, len(hexes))
	for _, s := range hexes {
		var t protocol.TaskID
		if b, err := hex.DecodeString(s); err == nil && len(b) == len(t.Id) {
			copy(t.Id[:], b)
			out = append(out, t)
		}
	}
	return out
}

// Status derives the wire-visible status from connection + slot occupancy.
// Offline = no Conn; Draining = given no new task, whatever its capacity;
// Busy = at capacity; Idle = capacity remains.
func (e *RunnerEntry) Status() protocol.RunnerStatus {
	if e.Conn == nil {
		return protocol.RunnerStatus_Offline
	}
	if e.Draining {
		return protocol.RunnerStatus_Draining
	}
	if len(e.ActiveTasks) >= e.MaxTasks {
		return protocol.RunnerStatus_Busy
	}
	return protocol.RunnerStatus_Idle
}

// HasProfile reports whether name is among the profiles this runner
// advertised at Hello time. Legacy runners that advertised no profiles at
// all are treated as advertising exactly one, implicit profile: AgentBin.
// Matching is EqualAgentProfileName, so a task recorded under a Windows
// spelling ("claude.exe") still matches a runner now advertising "claude".
func (e RunnerEntry) HasProfile(name string) bool {
	if len(e.AgentProfiles) == 0 {
		return protocol.EqualAgentProfileName(name, e.AgentBin)
	}
	for _, p := range e.AgentProfiles {
		if protocol.EqualAgentProfileName(p, name) {
			return true
		}
	}
	return false
}

// DefaultProfile returns the profile to use when an open/resume request
// doesn't specify one explicitly: the first advertised profile, or AgentBin
// as the legacy fallback when the runner advertised none.
func (e RunnerEntry) DefaultProfile() string {
	if len(e.AgentProfiles) > 0 {
		return e.AgentProfiles[0]
	}
	return e.AgentBin
}

// Registry tracks connected runners. All public methods are concurrency-safe.
//
// Both maps are keyed by the TYPE of the thing they index — a connection by
// its ConnectionID, an identity by its RunnerID. Both are comparable structs,
// so this costs nothing at runtime and buys the one guarantee a pair of
// same-shaped strings cannot give: the compiler refuses the mix-up.
type Registry struct {
	mu      sync.RWMutex
	runners map[objproto.ConnectionID]*RunnerEntry
	// byIdentity maps a runner identity to the connection currently holding
	// it. At most one live connection per identity, and a second Add under the
	// same identity TAKES OVER rather than being refused: that is the reconnect
	// path, the runner re-dialled so the old path is dead by hypothesis, and
	// the runner is the authority on its own liveness. Making the new
	// connection wait for the old to be reaped would cost a full
	// --ping-interval, which is the latency this whole change exists to remove.
	byIdentity map[protocol.RunnerID]objproto.ConnectionID
	// hosts remembers the RunnerHost of every identity registered since the
	// server started, kept after the runner is gone: a request naming a
	// runner that has since restarted (a host log) finds where it ran by it.
	// At most maxRememberedHosts, oldest dropped first (hostOrder).
	hosts     map[protocol.RunnerID]RunnerHost
	hostOrder []protocol.RunnerID
	// drained is the runner processes given no new task (SetDraining), by
	// identity: a reconnect keeps the identity and finds itself still here,
	// a restarted runner has a new one and does not. Not persisted. An entry
	// whose process is gone stays: 16 bytes per drained restart.
	drained map[protocol.RunnerID]struct{}

	// ServesOf is whose tasks the runner on an enrolled key takes (users U9).
	// Set once, before the first runner registers; nil: every runner serves the
	// operator's tasks only.
	ServesOf func(key ed25519.PublicKey) servedOwners

	OnAdd    func(RunnerEntry)                                // optional; called after Add inserts an entry.
	OnRemove func(id objproto.ConnectionID, snap RunnerEntry) // optional; called after Remove deletes an entry.
}

// NewRegistry creates an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		runners:    make(map[objproto.ConnectionID]*RunnerEntry),
		byIdentity: make(map[protocol.RunnerID]objproto.ConnectionID),
		hosts:      make(map[protocol.RunnerID]RunnerHost),
		drained:    make(map[protocol.RunnerID]struct{}),
	}
}

// maxRememberedHosts bounds Registry.hosts: one entry per runner process the
// server has seen, so it grows by one with every runner restart.
const maxRememberedHosts = 1024

// ErrIdentityKeyMismatch: the identity is held by a live connection that
// authenticated with a different runner key.
var ErrIdentityKeyMismatch = errors.New("runner identity is held by a connection with a different key")

// Add inserts or replaces the entry keyed by e.ID and claims e.Identity for it.
//
// Returns the connection that previously held that identity, when there was
// one and it was a different connection; the zero ConnectionID when there was
// not. The caller must tear that connection down: two connections claiming one
// runner would both be dispatched to, and the agents of one of them hold
// tickets the board now keys to the other.
//
// A takeover is a runner's own reconnect, so it needs the holder's key: an
// identity held under key K is refused (ErrIdentityKeyMismatch, nothing
// registered) to a connection that proved another key. A holder with no key
// (test wiring only: the gate admits no runner without one) can be taken
// over.
func (r *Registry) Add(e *RunnerEntry) (displaced objproto.ConnectionID, err error) {
	r.mu.Lock()
	if !e.Identity.IsZero() {
		if prevID, ok := r.byIdentity[e.Identity]; ok && prevID != e.ID {
			if prev, live := r.runners[prevID]; live && prev.Key != nil && !prev.Key.Equal(e.Key) {
				r.mu.Unlock()
				return objproto.ConnectionID{}, ErrIdentityKeyMismatch
			}
		}
	}
	// Ensure ActiveTasks is initialized.
	if e.ActiveTasks == nil {
		e.ActiveTasks = make(map[string]struct{})
	}
	_, e.Draining = r.drained[e.Identity]
	r.runners[e.ID] = e
	if !e.Identity.IsZero() {
		if prev, ok := r.byIdentity[e.Identity]; ok && prev != e.ID {
			displaced = prev
		}
		r.byIdentity[e.Identity] = e.ID
		r.rememberHost(e.Identity, e.Host())
	}
	snapshot := e.snapshot()
	onAdd := r.OnAdd
	r.mu.Unlock()
	if onAdd != nil {
		onAdd(snapshot)
	}
	return displaced, nil
}

// rememberHost records rid's host for HostOf. Caller holds r.mu.
func (r *Registry) rememberHost(rid protocol.RunnerID, h RunnerHost) {
	if r.hosts == nil {
		r.hosts = make(map[protocol.RunnerID]RunnerHost)
	}
	if _, ok := r.hosts[rid]; !ok {
		r.hostOrder = append(r.hostOrder, rid)
		if len(r.hostOrder) > maxRememberedHosts {
			delete(r.hosts, r.hostOrder[0])
			r.hostOrder = r.hostOrder[1:]
		}
	}
	r.hosts[rid] = h
}

// HostOf is the host of runner identity rid as it registered, connected or
// not, if it registered since the server started.
func (r *Registry) HostOf(rid protocol.RunnerID) (RunnerHost, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.hosts[rid]
	return h, ok
}

// ReadAnswer is how ReadRunner (a host log) or readRunnersOf (a task's
// reads) found the runners a read-only query goes to.
type ReadAnswer uint8

const (
	// ReadOffline: neither the named runner nor a runner on its host is
	// connected; the query answers runner_offline.
	ReadOffline ReadAnswer = iota
	// ReadOwn: the named runner is connected and answers.
	ReadOwn
	// ReadOther: the named runner is not connected, and other runners answer
	// in its place: for a host log the one on its host (RunnerHost.Same), for
	// a task's read the runners a resume would place it on (ReadCandidates).
	ReadOther
	// ReadAmbiguous: the named runner is not connected and more runners could
	// answer than the read can use. None is asked.
	ReadAmbiguous
)

// ReadRunner resolves the runner a READ-ONLY query naming runner rid is sent
// to: rid's connection when it is connected, else the single connected
// runner whose RunnerHost is the same as host (the host rid ran on, as its
// caller recorded it). A runner restart mints a new identity, so without the
// second step a task's transcripts, its retained branch and its runner's log
// became unreadable the moment its runner restarted, while a runner on the
// same host could read them all.
//
// Only reads may use this. A request that writes or runs anything (exec, a
// port forward, a file push or delete, an agent open, a cancel) goes to rid
// or nowhere: the other runner's agents are not the task's.
func (r *Registry) ReadRunner(rid protocol.RunnerID, host RunnerHost) (RunnerEntry, ReadAnswer) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !rid.IsZero() {
		if id, ok := r.byIdentity[rid]; ok {
			if e, ok := r.runners[id]; ok && e.Conn != nil {
				return e.snapshot(), ReadOwn
			}
		}
	}
	if !host.Known() {
		return RunnerEntry{}, ReadOffline
	}
	var match *RunnerEntry
	n := 0
	for id, e := range r.runners {
		// A displaced connection (its identity taken over by a reconnect)
		// is on its way out and is not counted twice with its successor.
		if e.Conn == nil || e.Identity.IsZero() || r.byIdentity[e.Identity] != id || !host.Same(e.Host()) {
			continue
		}
		n++
		match = e
	}
	switch n {
	case 0:
		return RunnerEntry{}, ReadOffline
	case 1:
		return match.snapshot(), ReadOther
	default:
		return RunnerEntry{}, ReadAmbiguous
	}
}

// readFanoutMax bounds the runners a task's read asks in its runner's place:
// their identities ride ReadRunnerAnswer.asked, inside one control message.
const readFanoutMax = 8

// PlacementCandidates is the runner pool a placement of the task t
// in repo draws from: Candidates narrowed to the runners offering profile,
// any runner when profile is "". Scheduler.Tick places a background task
// from it, and a task's reads ask it once the task's runner is gone
// (ReadCandidates). handleOpenInteractive applies the same two steps with
// its own filters between them.
func (r *Registry) PlacementCandidates(repo string, sel protocol.RunnerSelector, t placedTask, profile string) []RunnerEntry {
	cands := r.Candidates(repo, sel, t)
	if profile == "" {
		return cands
	}
	return filterByProfile(cands, profile)
}

// ReadCandidates is the runners a READ-ONLY query about task t goes to when
// t's own runner is not connected (pillar B spec, Amendment 2): where an
// unflagged resume would place t (PlacementCandidates under the any
// selector, which a resume request without a pin carries), with t's
// isolation (AssignedHost's, 0 when t recorded none), connected and not
// displaced. Nothing is written: t keeps its AssignedTo.
func (r *Registry) ReadCandidates(t TaskEntry) []RunnerEntry {
	var out []RunnerEntry
	// The drained ones too: a read gives a runner no task.
	pool := append(r.PlacementCandidates(t.RepoPath, protocol.RunnerSelector{}, placedOf(t), t.AgentProfile),
		r.DrainedCandidates(t.RepoPath, protocol.RunnerSelector{}, placedOf(t), t.AgentProfile)...)
	sortByConnected(pool)
	for _, c := range pool {
		if c.Conn == nil || c.IsolatedState != t.AssignedHost.IsolatedState || r.displaced(c.ID) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// SetLink records how a connected runner is held: a dial record that adopted
// an existing connection (spec 2026-11-04 D20) makes it dial_record.
func (r *Registry) SetLink(id objproto.ConnectionID, link protocol.RunnerLink, record uint32, target string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.runners[id]; ok {
		e.Link, e.LinkRecord, e.LinkTarget = link, record, target
		switch {
		case e.Via != nil && link == protocol.RunnerLink_DialedOut:
			// A record let go of it, and it is still a connection made through a relay.
			e.Link, e.LinkVia = protocol.RunnerLink_Via, e.Via.Identity
		case e.Via != nil:
			e.LinkVia = e.Via.Identity
		default:
			e.LinkVia = protocol.RunnerID{}
		}
	}
}

// Remove deletes the entry with the given id. No-op if absent.
// The snapshot of the entry at removal time is passed to OnRemove so the
// callback can inspect which tasks were stranded.
func (r *Registry) Remove(id objproto.ConnectionID) {
	r.mu.Lock()
	e, existed := r.runners[id]
	var snap RunnerEntry
	if existed {
		snap = e.snapshot()
	}
	delete(r.runners, id)
	// Only release the identity if it still points at THIS connection. A
	// takeover repoints it and the displaced connection's teardown arrives
	// afterwards — the normal order, since the runner notices a drop before the
	// server's ping timeout does. Without this check that late teardown would
	// strip the identity from the connection now legitimately holding it, and
	// the symptom would be a runner that reconnects and then cannot be found by
	// identity, intermittently.
	if existed && !e.Identity.IsZero() && r.byIdentity[e.Identity] == id {
		delete(r.byIdentity, e.Identity)
	}
	onRemove := r.OnRemove
	r.mu.Unlock()
	if existed && onRemove != nil {
		onRemove(id, snap)
	}
}

// GetByIdentity returns a value snapshot of whichever connection currently
// holds this runner identity — the counterpart of Get for callers that have a
// task's AssignedTo rather than a connection id, and independent of the
// internal map like Get's return.
func (r *Registry) GetByIdentity(rid protocol.RunnerID) (RunnerEntry, bool) {
	e, ok := r.GetLiveByIdentity(rid)
	if !ok {
		return RunnerEntry{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return e.snapshot(), true
}

// GetLiveByIdentity returns the LIVE entry for an identity. Same caveat as
// GetByConnectionID: the pointer aliases registry state, so it is for callers
// that need to store the entry itself (ResolveVia hands it to entry.Via), not
// for reading fields off it.
func (r *Registry) GetLiveByIdentity(rid protocol.RunnerID) (*RunnerEntry, bool) {
	if rid.IsZero() {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.byIdentity[rid]
	if !ok {
		return nil, false
	}
	e, ok := r.runners[id]
	return e, ok
}

// Get returns a value snapshot of the entry for id. The returned value is
// independent of the internal map; callers may read or copy it freely.
func (r *Registry) Get(id objproto.ConnectionID) (RunnerEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.runners[id]
	if !ok {
		return RunnerEntry{}, false
	}
	return e.snapshot(), true
}

// ownsTask checks the assignment reservation, not just a caller-supplied task
// id. A displaced connection must not report outcomes for its replacement.
// The reservation exists before AssignTask is sent, so even a fast runner's
// acknowledgement can be authorized before TaskStore.Assign has completed.
func (r *Registry) ownsTask(id objproto.ConnectionID, taskID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.runners[id]
	if !ok || e.Identity.IsZero() || r.byIdentity[e.Identity] != id {
		return false
	}
	_, assigned := e.ActiveTasks[taskID]
	return assigned
}

// displaced reports whether id is a connection whose identity a newer
// connection has taken over. Until its teardown arrives (up to the dead-peer GC
// on UDP) it stays registered, but it can no longer report for a task
// (ownsTask), so nothing should be assigned to it. An entry with no identity
// (test wiring only) is never displaced.
func (r *Registry) displaced(id objproto.ConnectionID) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.runners[id]
	return ok && !e.Identity.IsZero() && r.byIdentity[e.Identity] != id
}

func (r *Registry) isCurrentRunner(id objproto.ConnectionID, identity protocol.RunnerID) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.runners[id]
	return ok && !identity.IsZero() && e.Identity == identity && r.byIdentity[identity] == id
}

// NoteTaskActivity stamps when this runner last did something with a TASK.
//
// NOT a liveness signal, which is what the old name (SetLastSeen) promised: a
// runner holding no tasks never reaches any of these call sites, however alive
// its connection is. Liveness is the peer ping and the GC behind it.
// Returns false if the runner is not registered.
func (r *Registry) NoteTaskActivity(id objproto.ConnectionID, ts time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return false
	}
	e.LastTaskActivity = ts
	return true
}

// BindTask atomically reserves a task slot on the runner. Returns false if
// the runner is unknown, drained or already at capacity: a caller chose it
// from a snapshot, and a drain since then holds. Caller (dispatcher) must
// call UnbindTask on send failure to roll back the reservation.
func (r *Registry) BindTask(id objproto.ConnectionID, taskID string) bool {
	return r.bindTask(id, taskID, true)
}

// BindHeldTask binds a task the runner already runs, whatever max_tasks
// says and drained or not: re-adoption (roots-reload spec R10). Capacity gates new admission
// only; a task left unbound would be invisible to failAndRevokeTasksOf.
func (r *Registry) BindHeldTask(id objproto.ConnectionID, taskID string) bool {
	return r.bindTask(id, taskID, false)
}

func (r *Registry) bindTask(id objproto.ConnectionID, taskID string, capped bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return false
	}
	if capped && (e.Draining || len(e.ActiveTasks) >= e.MaxTasks) {
		return false
	}
	if e.ActiveTasks == nil {
		e.ActiveTasks = make(map[string]struct{})
	}
	e.ActiveTasks[taskID] = struct{}{}
	e.LastTaskActivity = time.Now()
	return true
}

// UpdateConfig puts a runner's reread roots-file configuration in place of
// what its hello registered (roots-reload spec §5.4): roots, their modes, the
// runner-wide skills flag, the data routes, max_tasks (at least 1) and the reread's error.
// Nothing else changes. Reports the entry after, and whether id is known.
func (r *Registry) UpdateConfig(id objproto.ConnectionID, roots []string, modes []protocol.TaskWorkMode, skills, remoteEdit bool, routes protocol.DataRoutePolicy, routesKnown bool, maxTasks int, rootsErr string) (RunnerEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return RunnerEntry{}, false
	}
	if maxTasks < 1 {
		maxTasks = 1
	}
	e.AllowedRoots = append([]string(nil), roots...)
	e.RootModes = append([]protocol.TaskWorkMode{}, modes...)
	e.SkillsInjected = skills
	e.RemoteEdit = remoteEdit
	e.DataRoutes, e.DataRoutesKnown = routes, routesKnown
	e.MaxTasks = maxTasks
	e.RootsFileError = rootsErr
	return e.snapshot(), true
}

// UpdateAgents puts the agents a runner reread from its agents file in place
// of what its hello registered (agents-reload spec §5.4): the profiles, the
// default's binary, the isolated-state bit, and the reread's error. Nothing
// else changes. Reports the entry after, and whether id is known.
func (r *Registry) UpdateAgents(id objproto.ConnectionID, bin string, profiles []string, isolatedState bool, agentsErr string) (RunnerEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return RunnerEntry{}, false
	}
	e.AgentBin = bin
	e.AgentProfiles = append([]string(nil), profiles...)
	e.IsolatedState = isolatedState
	e.AgentsFileError = agentsErr
	return e.snapshot(), true
}

// SetDraining stops (on) or resumes giving the runner process holding rid new
// tasks. Every connection of that identity is marked, a displaced one too.
// Reports the current connection's entry after, whether anything changed, and
// whether rid is connected.
func (r *Registry) SetDraining(rid protocol.RunnerID, on bool) (after RunnerEntry, changed, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.runners[r.byIdentity[rid]]
	if rid.IsZero() || !ok {
		return RunnerEntry{}, false, false
	}
	changed = cur.Draining != on
	if on {
		r.drained[rid] = struct{}{}
	} else {
		delete(r.drained, rid)
	}
	for _, e := range r.runners {
		if e.Identity == rid {
			e.Draining = on
		}
	}
	return cur.snapshot(), changed, true
}

// SetRootsFileError records why a runner's last roots reread did not apply,
// leaving what it registered in place (bodies-streamed spec B8). Reports the
// entry after, and whether id is known.
func (r *Registry) SetRootsFileError(id objproto.ConnectionID, text string) (RunnerEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return RunnerEntry{}, false
	}
	e.RootsFileError = text
	return e.snapshot(), true
}

// TaskBound reports whether any runner still holds a slot for taskID: the
// runner has not yet reported that task's last run finished. A cancel makes a
// task terminal at once, but its runner reports the end only once the agent
// has answered the hangup, so the two can be seconds apart.
func (r *Registry) TaskBound(taskID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.runners {
		if _, ok := e.ActiveTasks[taskID]; ok {
			return true
		}
	}
	return false
}

// UnbindTask releases a previously-reserved slot. Idempotent: no error if the
// runner is unknown or did not hold the task. This makes it safe to call
// from both the dispatcher's rollback path and the runner_handler's
// TaskFinished path even if they race.
func (r *Registry) UnbindTask(id objproto.ConnectionID, taskID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return
	}
	delete(e.ActiveTasks, taskID)
	e.LastTaskActivity = time.Now()
}

// Candidates returns snapshots of the runners that can serve repo: those the
// selector picks (any runner if Kind == Any) with a root that IS repo
// (protocol.RootMatches). A root that only contains repo does not count (G9 of
// docs/superpowers/specs/2026-11-12-run-modes-and-records-grand-design.md), so
// there is no tier of more and less specific roots to rank.
//
// This is the one answer to "who may take this task": an interactive open and
// Scheduler.Tick both ask it (G17).
//
// t is the task being placed; its id is "" when there is none yet (a new
// foreground open, a schedule checked at creation). A runner whose key is
// bound to a set of tasks is listed only for a task in that set, and never
// for "" (bound enrollment, C2). A runner that does not serve t's owner is
// never listed (users spec U9).
//
// The slice is capacity-agnostic: at-capacity runners are still listed so
// callers can detect ambiguity even when matching runners are all busy. A
// drained runner is not listed: DrainedCandidates has those.
//
// The result is sorted by ConnectedAt asc then ID asc for deterministic
// behavior in tests and dispatch.
func (r *Registry) Candidates(repo string, sel protocol.RunnerSelector, t placedTask) []RunnerEntry {
	return r.candidates(repo, sel, t, false)
}

// DrainedCandidates is the runners PlacementCandidates leaves out only because
// they are drained: what a refusal or a wait names as its reason.
func (r *Registry) DrainedCandidates(repo string, sel protocol.RunnerSelector, t placedTask, profile string) []RunnerEntry {
	cands := r.candidates(repo, sel, t, true)
	if profile == "" {
		return cands
	}
	return filterByProfile(cands, profile)
}

func (r *Registry) candidates(repo string, sel protocol.RunnerSelector, t placedTask, draining bool) []RunnerEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []RunnerEntry
	for _, e := range r.runners {
		if e.Draining != draining || !r.selects(sel, e) || !servesRepo(e.AllowedRoots, repo) || !e.takes(t.id) || !r.serves(e.Key).takes(t.owner) {
			continue
		}
		out = append(out, e.snapshot())
	}
	sortByConnected(out)
	return out
}

// Selected returns snapshots of the runners Candidates would list for t
// if it tested neither the repo nor the drain: those sel picks that take
// it. A caller asks DrainedCandidates first. When
// Candidates is empty for a repo and Selected is not, the repo is the reason:
// the runners are connected and would take the task, and none has the repo as
// a root (OpenInteractiveStatus.pinned_lacks_root, WaitReason.lacks_root).
// Ordered as Candidates.
func (r *Registry) Selected(sel protocol.RunnerSelector, t placedTask) []RunnerEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []RunnerEntry
	for _, e := range r.runners {
		if r.selects(sel, e) && e.takes(t.id) && r.serves(e.Key).takes(t.owner) {
			out = append(out, e.snapshot())
		}
	}
	sortByConnected(out)
	return out
}

// selectedNotServing reports that sel picks a connected runner for t and all it
// picks are left out of Selected only because they do not serve t's owner.
func (r *Registry) selectedNotServing(sel protocol.RunnerSelector, t placedTask) bool {
	if sel.Kind == protocol.RunnerSelectorKind_Any {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	found := false
	for _, e := range r.runners {
		if !r.selects(sel, e) || !e.takes(t.id) {
			continue
		}
		if r.serves(e.Key).takes(t.owner) {
			return false
		}
		found = true
	}
	return found
}

// sortByConnected orders entries by ConnectedAt asc then ID asc.
func sortByConnected(out []RunnerEntry) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].ConnectedAt.Equal(out[j].ConnectedAt) {
			// A ConnectionID has no order of its own; the canonical string is
			// what "ID asc" has always meant here, and the tie-break only has
			// to be STABLE.
			return out[i].ID.String() < out[j].ID.String()
		}
		return out[i].ConnectedAt.Before(out[j].ConnectedAt)
	})
}

// servesRepo reports whether one of roots is repo (protocol.RootMatches).
func servesRepo(roots []string, repo string) bool {
	return matchedRoot(roots, repo) != ""
}

// matchedRoot returns the first of roots that IS repo (protocol.RootMatches),
// in the runner's own spelling, or "" if none is. Besides deciding servesRepo,
// it is what the candidate picker shows as the reason a runner is offered.
func matchedRoot(roots []string, repo string) string {
	for _, root := range roots {
		if protocol.RootMatches(root, repo) {
			return root
		}
	}
	return ""
}

// selects is selectorMatches plus the one rule it cannot decide alone: a
// ByRunnerId pin matches only the connection that HOLDS the identity. A
// takeover leaves the displaced connection in r.runners until its teardown
// arrives — up to the dead-peer GC on UDP — and both entries carry the same
// Identity, so without this a pin (what every picker re-issues with) matched
// both: the re-issue came back as ambiguous as the first answer, and the
// scheduler could bind the dead connection. Caller holds r.mu.
func (r *Registry) selects(sel protocol.RunnerSelector, e *RunnerEntry) bool {
	if !selectorMatches(sel, e) {
		return false
	}
	if sel.Kind == protocol.RunnerSelectorKind_ByRunnerId {
		return r.byIdentity[e.Identity] == e.ID
	}
	return true
}

func selectorMatches(sel protocol.RunnerSelector, e *RunnerEntry) bool {
	switch sel.Kind {
	case protocol.RunnerSelectorKind_Any:
		return true
	case protocol.RunnerSelectorKind_ByRunnerId:
		// Identity equality, 16 bytes against 16 bytes. It used to parse the
		// entry's connection id and compare four address fields, because the
		// selector carried an address.
		want := sel.RunnerId()
		return want != nil && !want.IsZero() && *want == e.Identity
	case protocol.RunnerSelectorKind_ByConnId:
		// Pins a CONNECTION, so unlike ByRunnerId it stops matching once that
		// runner reconnects. Exists because an operator can still paste the
		// addr= column. Struct equality now that both sides are the type —
		// this compared two rendered strings while the entry's key was one.
		want := sel.ConnId()
		return want != nil && want.ToObjproto() == e.ID
	case protocol.RunnerSelectorKind_ByHostname:
		h := sel.Hostname()
		return h != nil && string(h.Name) == e.Hostname
	case protocol.RunnerSelectorKind_ByIp:
		ip := sel.IpAddr()
		// Straight off the typed key. This used to re-PARSE the entry's id
		// string back into a ConnectionID to reach the same field
		// (parseConnIDForIP / runnerIDIPMatches, both deleted): work that
		// existed only because the key had been flattened to text.
		return ip != nil && addrBytesEqual(e.ID.Addr.Addr().AsSlice(), ip.Addr)
	}
	return false
}

// addrBytesEqual compares an IP's bytes against the selector's, length
// included — a v4 and a v6 address are not equal because one embeds the other.
func addrBytesEqual(got, want []byte) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// GetByConnectionID returns a pointer to the registered RunnerEntry for cid,
// or nil/false on no match.
//
// Unlike Get (same key, value snapshot) this accessor returns the live pointer
// so the via-relay path can read the live ConnHandle and Addr without an extra
// lookup. The map stores *RunnerEntry, so the returned pointer is the same one
// mutations race against — callers must treat it as read-only.
//
// Used by the dial-runner via-relay path (DialRunnerHandler.ResolveVia) to
// resolve a CLI-supplied via=<cid> against the live registered runners.
func (r *Registry) GetByConnectionID(cid objproto.ConnectionID) (*RunnerEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.runners[cid]
	if !ok {
		return nil, false
	}
	return entry, true
}

// List returns value snapshots of all entries by hostname, then runner key,
// then connection id: every listing a client shows is built from it, and in the
// map's order its rows moved on each poll.
// The returned slice is independent of the internal map.
func (r *Registry) List() []RunnerEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]RunnerEntry, 0, len(r.runners))
	for _, e := range r.runners {
		result = append(result, e.snapshot())
	}
	slices.SortFunc(result, func(a, b RunnerEntry) int {
		return cmp.Or(strings.Compare(a.Hostname, b.Hostname), bytes.Compare(a.Key, b.Key),
			strings.Compare(a.ID.String(), b.ID.String()))
	})
	return result
}
