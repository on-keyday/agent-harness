package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// AgentProfile is one named agent launch profile: a binary plus the argv
// templates used to build oneshot / resume-oneshot / resume-interactive
// invocations. A runner may advertise several profiles (e.g. "claude",
// "codex") so a client can pick which agent binary handles a given task.
type AgentProfile struct {
	Name string
	Bin  string

	AgentArgs             []string
	OneshotArgv           []string
	ResumeOneshotArgv     []string
	InteractiveArgv       []string
	ResumeInteractiveArgv []string

	// InteractivePrompt is how an interactive open (fresh or resumed) hands
	// the agent its initial prompt: the templates' {prompt}, or typed into
	// the terminal. The one-shot templates always carry it in argv.
	InteractivePrompt InteractivePrompt

	// TranscriptStore names where this agent keeps its transcripts, as the
	// transcript helper (cmd/harness-transcript) knows them ("claude",
	// "codex", "pi", "agy", "opencode", "kiro"); "" for an agent with none (a
	// shell). Pillar B lists and reads them by it.
	TranscriptStore string

	// StreamAdapter is the binary that runs this agent as an EVENT-STREAM
	// task: the runner execs the adapter and hands it the resolved agent argv,
	// and the adapter speaks the neutral protocol on its stdio
	// (runner/streamagent). Empty means this profile cannot serve the kind,
	// and a request for it is refused rather than silently falling back to a
	// PTY — the two are not substitutes.
	//
	// Resolved per task rather than cached, so editing an adapter reaches the
	// next task with no rebuild and no restart, the same trade
	// --agentskills-dir makes.
	StreamAdapter string
	// StreamOnly declares that this profile serves event-stream tasks alone: a
	// PTY or one-shot open is refused at the open. It is for a profile whose
	// bin is not the agent but something the adapter drives (harness-agent's
	// is the sandbox wrapper running a tool server), which a terminal would
	// start as if it were one. Only with a StreamAdapter.
	StreamOnly bool

	// Isolated declares that this profile's agent does not run as a plain
	// process of the runner's user on the runner's host (a container, a VM):
	// what the agent reaches is less than what the runner reaches. An exec
	// admitted through exec_run must then stay inside the same place
	// (exec-place spec P2, P3): it runs through ExecEntry, or is refused when
	// there is none. The declaration is the profile's; nothing infers it from
	// Bin or the profile's name.
	Isolated bool
	// ExecEntry is the argv prefix that runs a command where this profile's
	// agent runs; the command's argv is appended. It is started in the task's
	// working directory with the environment an exec gets (HARNESS_TASK_ID
	// names the task) and must refuse when it cannot reach that place, never
	// run the command somewhere else. Only on an Isolated profile.
	ExecEntry []string
	// ForwardEntry is the argv that starts a forward helper where this
	// profile's agent runs: a process that opens the sockets of the task's port
	// forwards there and speaks runner/forwardmux on its stdin and stdout until
	// its stdin ends (forward-place spec F6). Started and refusing as ExecEntry
	// is, with nothing appended. Only on an Isolated profile.
	ForwardEntry []string
}

// ServesStream reports whether this profile can run an event-stream task.
func (p AgentProfile) ServesStream() bool { return p.StreamAdapter != "" }

// ProfileSet is the immutable set of agent profiles a runner was configured
// with: exactly one default profile (index 0, built from the single-agent
// --agent-bin/--agent-args/... flags) plus zero or more extra profiles
// parsed from --agent-profiles.
type ProfileSet struct {
	profiles []AgentProfile
}

// NewProfileSet builds a ProfileSet from a default profile and extra
// profiles. The default profile is always index 0 / the empty-name
// resolution target. Every profile name (default and extra) must be unique,
// and every profile's argv templates must pass the existing
// ValidateOneshotArgvTemplate / ValidateResumeInteractiveArgvTemplate
// checks.
func NewProfileSet(defaultP AgentProfile, extra []AgentProfile) (ProfileSet, error) {
	all := make([]AgentProfile, 0, 1+len(extra))
	all = append(all, defaultP)
	all = append(all, extra...)

	seen := make(map[string]bool, len(all))
	for _, p := range all {
		norm := protocol.NormalizeAgentProfileName(p.Name)
		if seen[norm] {
			return ProfileSet{}, fmt.Errorf("duplicate agent profile name %q (names are compared modulo Windows executable extension)", p.Name)
		}
		seen[norm] = true

		if err := ValidateOneshotArgvTemplate(p.OneshotArgv); err != nil {
			return ProfileSet{}, fmt.Errorf("agent profile %q: oneshotArgv: %w", p.Name, err)
		}
		if err := ValidateOneshotArgvTemplate(p.ResumeOneshotArgv); err != nil {
			return ProfileSet{}, fmt.Errorf("agent profile %q: resumeOneshotArgv: %w", p.Name, err)
		}
		if err := ValidateInteractiveArgvTemplate(p.InteractiveArgv); err != nil {
			return ProfileSet{}, fmt.Errorf("agent profile %q: interactiveArgv: %w", p.Name, err)
		}
		if err := ValidateResumeInteractiveArgvTemplate(p.ResumeInteractiveArgv); err != nil {
			return ProfileSet{}, fmt.Errorf("agent profile %q: resumeInteractiveArgv: %w", p.Name, err)
		}
		if err := validateTypedProfile(p); err != nil {
			return ProfileSet{}, fmt.Errorf("agent profile %q: %w", p.Name, err)
		}
		if p.StreamOnly && !p.ServesStream() {
			return ProfileSet{}, fmt.Errorf("agent profile %q: streamOnly is set on a profile with no streamAdapter, which could serve nothing", p.Name)
		}
		if len(p.ExecEntry) > 0 && !p.Isolated {
			// Refused, not ignored: an entry on a profile that does not say it
			// is isolated would never run, and the likeliest cause is the
			// declaration left out — which would put exec_run on the host.
			return ProfileSet{}, fmt.Errorf("agent profile %q: execEntry is set on a profile that is not isolated", p.Name)
		}
		if len(p.ExecEntry) > 0 && p.ExecEntry[0] == "" {
			return ProfileSet{}, fmt.Errorf("agent profile %q: execEntry names no program", p.Name)
		}
		if len(p.ForwardEntry) > 0 && !p.Isolated {
			return ProfileSet{}, fmt.Errorf("agent profile %q: forwardEntry is set on a profile that is not isolated", p.Name)
		}
		if len(p.ForwardEntry) > 0 && p.ForwardEntry[0] == "" {
			return ProfileSet{}, fmt.Errorf("agent profile %q: forwardEntry names no program", p.Name)
		}
	}
	return ProfileSet{profiles: all}, nil
}

// ExecRunPlace is ExecPlace's answer as the value a task's listing shows
// (exec-place spec P10): host, sandbox (isolated, through the entry) or
// refused (ExecPlace refuses: isolated without an entry, or a profile this
// runner does not have). A set with no profile is unknown: ExecPlace runs
// such an exec on the host, but nothing declared that.
func (ps ProfileSet) ExecRunPlace(name string) protocol.ExecRunPlace {
	if len(ps.profiles) == 0 {
		return protocol.ExecRunPlace_Unknown
	}
	entry, refusal := ps.ExecPlace(name)
	switch {
	case refusal != "":
		return protocol.ExecRunPlace_Refused
	case len(entry) > 0:
		return protocol.ExecRunPlace_Sandbox
	}
	return protocol.ExecRunPlace_Host
}

// ExecPlace says where an exec admitted through exec_run runs for a task
// whose recorded agent profile is name (exec-place spec P3): entry is the
// argv prefix to run it through, empty for "on the host, where that profile's
// agent runs too". refusal is non-empty when it must not run at all: the
// profile is isolated and declares no entry, or it is not one of this
// runner's, so where the task's agent ran is not known. Both are answered by
// naming --host, which is admitted through exec_host instead.
//
// A set with no profile at all is an unconfigured Session (tests); a runner
// always has its default profile.
func (ps ProfileSet) ExecPlace(name string) (entry []string, refusal string) {
	return ps.place(name, "exec entry", func(p AgentProfile) []string { return p.ExecEntry },
		"exec --host runs on the runner's host (needs exec_host)")
}

// ForwardPlace is ExecPlace for the runner end of a port forward (forward-place
// spec F3): entry is the argv that starts the helper holding its sockets.
func (ps ProfileSet) ForwardPlace(name string) (entry []string, refusal string) {
	return ps.place(name, "forward entry", func(p AgentProfile) []string { return p.ForwardEntry },
		"forward --host uses the runner's host (needs forward_local_host or forward_remote_host)")
}

// place is what both share: whether the profile's agent runs somewhere else,
// and whether there is a way in. instead is what a refusal offers.
func (ps ProfileSet) place(name, what string, entryOf func(AgentProfile) []string, instead string) (entry []string, refusal string) {
	if len(ps.profiles) == 0 {
		return nil, ""
	}
	p, err := ps.Resolve(name)
	if err != nil {
		return nil, fmt.Sprintf("agent profile %q is not one of this runner's, so where the task's agent runs is not known; %s", name, instead)
	}
	if !p.Isolated {
		return nil, ""
	}
	if entry = entryOf(p); len(entry) == 0 {
		return nil, fmt.Sprintf("agent profile %q is isolated and declares no %s; %s", p.Name, what, instead)
	}
	return entry, ""
}

// Resolve looks up a profile by name. An empty name resolves to the default
// profile (index 0). An unknown non-empty name is an error listing the
// available names. Matching is EqualAgentProfileName (modulo Windows
// executable extension), mirroring the server's RunnerEntry.HasProfile, so a
// dispatch carrying a task's recorded "claude.exe" resolves against a
// profile now named "claude".
func (ps ProfileSet) Resolve(name string) (AgentProfile, error) {
	if name == "" {
		if len(ps.profiles) == 0 {
			return AgentProfile{}, fmt.Errorf("no agent profiles configured")
		}
		return ps.profiles[0], nil
	}
	for _, p := range ps.profiles {
		if protocol.EqualAgentProfileName(p.Name, name) {
			return p, nil
		}
	}
	return AgentProfile{}, fmt.Errorf("unknown agent profile %q (have %v)", name, ps.Names())
}

// Names returns the configured profile names, default first.
func (ps ProfileSet) Names() []string {
	names := make([]string, len(ps.profiles))
	for i, p := range ps.profiles {
		names[i] = p.Name
	}
	return names
}

// IsolatedState reports whether any profile passes --isolated-state (or a
// future --isolated-state=NAME) to its agent wrapper in its agent args
// (scripts/sandbox/agent-in-podman.sh): RunnerHello.isolated_state. The
// server answers a read about a task whose runner restarted only from a
// runner whose bit is the same, so a read never crosses between a slot that
// isolates its agents and one that does not (operator, 2026-12-10). Any
// profile, not the default's alone: a slot mixing the two counts as isolated.
// A task's own extra args describe one run, not the slot, and are not read.
func (ps ProfileSet) IsolatedState() bool {
	for _, p := range ps.profiles {
		for _, a := range p.AgentArgs {
			if a == "--" {
				break
			}
			if a == isolatedStateFlag || strings.HasPrefix(a, isolatedStateFlag+"=") {
				return true
			}
		}
	}
	return false
}

// isolatedStateFlag is the agent wrapper's flag for isolated agent state.
const isolatedStateFlag = "--isolated-state"

// UndeclaredSandboxWrappers names the profiles whose bin is one of the podman
// sandbox wrappers (`<agent>-in-podman.sh`) and which do not declare
// Isolated. Isolation is what the profile declares, never read off a file
// name, so such a profile's `exec` (exec_run) runs on the host; this is only
// the startup line that says so. It is what a slot restarted from an argv
// recorded before the declaration existed looks like (exec-place spec §9).
func (ps ProfileSet) UndeclaredSandboxWrappers() []string {
	var out []string
	for _, p := range ps.profiles {
		if !p.Isolated && strings.HasSuffix(filepath.Base(p.Bin), "-in-podman.sh") {
			out = append(out, p.Name)
		}
	}
	return out
}

// UnresolvableStreamAdapters returns `<name>: "<path>": <err>` for every
// profile whose StreamAdapter is non-empty and does not currently resolve.
//
// WARN, not error, and the adapter is NOT rewritten to the resolved path —
// this only reports. StreamAdapter is deliberately read per task so an adapter
// can be replaced under a live runner, and the runner fails the individual task
// when it cannot be found (Run in streamtask.go). The startup line exists
// because a preset now supplies this path for the claude profile
// (scripts/agent_presets.py), and `bin/harness-stream-adapter` is a build
// artifact: a checkout that has not run `make build` would otherwise look
// healthy until the first event-stream task failed.
//
// Same shape and same reason as UnrecognisedTranscriptStores below: a config
// value consumed later in the task path, reported once where the operator is
// still watching.
func (ps ProfileSet) UnresolvableStreamAdapters() []string {
	var out []string
	for _, p := range ps.profiles {
		if p.StreamAdapter == "" {
			continue
		}
		if _, err := exec.LookPath(p.StreamAdapter); err != nil {
			out = append(out, fmt.Sprintf("%s: %q: %v", p.Name, p.StreamAdapter, err))
		}
	}
	return out
}

// ResolveBinPaths replaces each profile's Bin with its exec.LookPath +
// filepath.Abs resolution, in place, and returns a warning line per profile
// whose Bin could not be resolved (that Bin is kept verbatim, so the failure
// surfaces at spawn rather than stopping the runner from starting).
//
// This must run once at startup, before any Bin reaches the exec layer: every
// spawn hands Bin to go-pty, whose Windows lookExtensions joins a bare name
// onto cmd.Dir (the task worktree) and never consults PATH, so a bare
// --agent-bin failed every PTY session (while the oneshot path A3 retired,
// which PATH-resolved through os/exec, worked). Resolving to an absolute path
// here makes a bare name work on every platform.
func (ps *ProfileSet) ResolveBinPaths() []string {
	var warns []string
	for i := range ps.profiles {
		p := &ps.profiles[i]
		resolved, err := exec.LookPath(p.Bin)
		if err != nil && !errors.Is(err, exec.ErrDot) {
			warns = append(warns, fmt.Sprintf("%s: %q: %v", p.Name, p.Bin, err))
			continue
		}
		abs, err := filepath.Abs(resolved)
		if err != nil {
			warns = append(warns, fmt.Sprintf("%s: %q: %v", p.Name, p.Bin, err))
			continue
		}
		p.Bin = abs
	}
	return warns
}

// agentProfileJSON is one profile as --agent-profiles (a JSON array of the
// extra ones) and an agents file (agents_file.go) write it.
type agentProfileJSON struct {
	Name                  string   `json:"name"`
	Bin                   string   `json:"bin"`
	AgentArgs             []string `json:"agentArgs"`
	OneshotArgv           []string `json:"oneshotArgv"`
	ResumeOneshotArgv     []string `json:"resumeOneshotArgv"`
	InteractiveArgv       []string `json:"interactiveArgv"`
	ResumeInteractiveArgv []string `json:"resumeInteractiveArgv"`
	InteractivePrompt     string   `json:"interactivePrompt"`
	StreamAdapter         string   `json:"streamAdapter"`
	StreamOnly            bool     `json:"streamOnly"`
	TranscriptStore       string   `json:"transcriptStore"`
	Isolated              bool     `json:"isolated"`
	ExecEntry             []string `json:"execEntry"`
	ForwardEntry          []string `json:"forwardEntry"`

	// LogFormat is accepted and ignored since A3: restart.py replays a
	// runner's argv, and an --agent-profiles written before then carries it
	// (spec A-D32). Declared rather than left to json.Unmarshal's tolerance of
	// unknown keys, so a stricter decoder later cannot refuse that argv.
	LogFormat string `json:"logFormat"`
}

// profile is r as a profile; what a profile set requires of it is NewProfileSet's.
func (r agentProfileJSON) profile() (AgentProfile, error) {
	ip, err := ParseInteractivePrompt(r.InteractivePrompt)
	if err != nil {
		return AgentProfile{}, err
	}
	return AgentProfile{
		Name:                  r.Name,
		Bin:                   r.Bin,
		AgentArgs:             r.AgentArgs,
		OneshotArgv:           r.OneshotArgv,
		ResumeOneshotArgv:     r.ResumeOneshotArgv,
		InteractiveArgv:       r.InteractiveArgv,
		ResumeInteractiveArgv: r.ResumeInteractiveArgv,
		InteractivePrompt:     ip,
		StreamAdapter:         r.StreamAdapter,
		StreamOnly:            r.StreamOnly,
		TranscriptStore:       r.TranscriptStore,
		Isolated:              r.Isolated,
		ExecEntry:             r.ExecEntry,
		ForwardEntry:          r.ForwardEntry,
	}, nil
}

// ParseAgentProfilesJSON parses the JSON array accepted by --agent-profiles
// into extra AgentProfile values. An empty string parses to (nil, nil).
func ParseAgentProfilesJSON(s string) ([]AgentProfile, error) {
	if s == "" {
		return nil, nil
	}
	var raw []agentProfileJSON
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, fmt.Errorf("invalid --agent-profiles JSON: %w", err)
	}
	out := make([]AgentProfile, 0, len(raw))
	for i, r := range raw {
		if r.Name == "" {
			return nil, fmt.Errorf("--agent-profiles[%d]: name is required", i)
		}
		p, err := r.profile()
		if err != nil {
			return nil, fmt.Errorf("--agent-profiles[%d] (%s): %w", i, r.Name, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// UnrecognisedTranscriptStores returns `<name>: "<value>"` for every profile
// whose TranscriptStore is neither empty nor one of known, the kinds the
// transcript helper reports (TranscriptHelperKinds). agent-runner logs these
// once at startup so a typo is visible rather than silently listing no
// transcripts.
func (ps ProfileSet) UnrecognisedTranscriptStores(known []string) []string {
	var out []string
	for _, p := range ps.profiles {
		if p.TranscriptStore != "" && !slices.Contains(known, p.TranscriptStore) {
			out = append(out, fmt.Sprintf("%s: %q", p.Name, p.TranscriptStore))
		}
	}
	return out
}

// TranscriptStores returns the distinct store kinds the profiles name, in
// profile order, each with the distinct Bins of the profiles naming it (after
// ResolveBinPaths, the exact binaries those agents run): several profiles —
// an agent and its sandboxed variant — share one store, which is asked once.
// Which of the bins a store runs, if any, is the helper's to decide; so is
// whether it knows the kind at all.
func (ps ProfileSet) TranscriptStores() []transcriptproto.Store {
	var out []transcriptproto.Store
	at := map[string]int{}
	for _, p := range ps.profiles {
		k := p.TranscriptStore
		if k == "" {
			continue
		}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, transcriptproto.Store{Kind: k})
		}
		if !slices.Contains(out[i].Bins, p.Bin) {
			out[i].Bins = append(out[i].Bins, p.Bin)
		}
	}
	return out
}
