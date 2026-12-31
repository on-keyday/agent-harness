package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"strconv"
	"sync"
	// Aliased: this file already uses `fs` as the local name for a
	// *flag.FlagSet (bindFlags' parameter, main's flag.CommandLine), so a plain
	// `io/fs` import would be shadowed inside exactly the functions most likely
	// to need it next.
	iofs "io/fs"
	"log/slog"
	"net/http"
	_ "net/http/pprof" // registers /debug/pprof/* on http.DefaultServeMux
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/google/shlex"
	"github.com/on-keyday/agent-harness/buildinfo"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/hostlog"
	"github.com/on-keyday/agent-harness/hoststats"
	"github.com/on-keyday/agent-harness/runner"
	"github.com/on-keyday/agent-harness/runner/agentskills"
	"github.com/on-keyday/agent-harness/runner/hostgit"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/shutdownwatch"
)

// mainConfig holds all flag-derived state for agent-runner. Using a struct
// instead of package-level flag vars makes validate() and bindFlags()
// testable without touching the global flag.CommandLine.
type mainConfig struct {
	ServerCID                  string
	Roots                      string
	MaxTasks                   int
	AgentBin                   string
	AgentArgs                  string
	AgentOneshotArgv           string
	AgentResumeOneshotArgv     string
	AgentInteractiveArgv       string
	AgentResumeInteractiveArgv string
	AgentInteractivePrompt     string
	AgentProfilesJSON          string
	AgentsFile                 string
	AgentTranscriptStore       string
	AgentIsolated              bool
	AgentStreamOnly            bool
	AgentExecEntry             string
	AgentForwardEntry          string
	TranscriptHelper           string
	StreamAdapter              string
	WSPath                     string
	Hostname                   string
	ServerPubKey               string
	ServerPubKeyFile           string
	RunnerKeyFile              string
	PrintPubkey                bool
	Version                    bool
	RotateKey                  bool
	NoWorktree                 bool
	ForceInjectHarnessSettings bool
	RootsFile                  string
	WriteRootsFile             string
	RootsRemoteEdit            bool
	AgentSkillsDir             string
	Persist                    bool
	NoPersist                  bool
	PingInterval               time.Duration
	ReconnectInit              time.Duration
	ReconnectMax               time.Duration

	// Phase A reverse-dial:
	WSListen  string
	UDPListen string

	// Whether --server-cid was set on the command line (vs default value).
	// Used by validate to distinguish "user set --server-cid AND --listen"
	// (which is an error) from "default --server-cid + --listen" (fine).
	serverCIDExplicit bool

	// ShutdownFile, when non-empty, is polled by shutdownwatch.WatchShutdownFile every
	// 250ms; once the file appears the runner triggers a graceful shutdown.
	// daemon.py injects this automatically when the runner is spawned via
	// scripts/runner.py up, so Windows downs (where SIGTERM can't reach a
	// DETACHED_PROCESS child) can still close the WS cleanly instead of
	// waiting for ping timeout.
	ShutdownFile string
	// LogFile, when non-empty, receives slog output (append) and is served via
	// `runner log` (pillar C). Empty falls back to stderr + 1 MiB in-process ring.
	LogFile string

	// PprofListen mirrors harness-server's flag of the same name. The runner
	// needs it for the same reason the server did and for one more: on a pull
	// the runner is the SENDER, so it is the end a stalled transfer is waiting
	// on, and it was the only end with no way to ask where its time went.
	PprofListen string
}

// newMainConfig returns a *mainConfig with all flag defaults pre-populated.
func newMainConfig() *mainConfig {
	return &mainConfig{
		ServerCID:     "ws:127.0.0.1:8539-*",
		Roots:         ".",
		MaxTasks:      1,
		AgentBin:      "claude",
		WSPath:        "/ws",
		Persist:       true,
		PingInterval:  15 * time.Second,
		ReconnectInit: 500 * time.Millisecond,
		ReconnectMax:  30 * time.Second,
	}
}

// bindFlags registers all flags on fs, using cfg's current values as defaults.
func (c *mainConfig) bindFlags(fs *flag.FlagSet) {
	fs.StringVar(&c.ServerCID, "server-cid", c.ServerCID, "server ConnectionID (e.g. ws:host:port-id, * for random); mutually exclusive with --listen/--udp-listen. Takes a comma-separated list, tried in order until one answers, and re-tried from the top on every reconnect — for a runner that moves between networks (a LAN address first, a tailnet one after it). harness-cli/TUI/WebUI take a single address: the operator who moved knows which network they are on, and this runner may come back up with nobody present. Agents are unaffected either way; they are handed the ONE address this runner connected on.")
	fs.StringVar(&c.Roots, "roots", c.Roots, "comma-separated list of absolute repo paths this runner serves; a task's repo must equal one of them (no subdirectories)")
	fs.IntVar(&c.MaxTasks, "max-tasks", c.MaxTasks, "maximum number of concurrent tasks (1..8192); a --roots-file's \"max_tasks\" wins over it")
	fs.StringVar(&c.AgentBin, "agent-bin", c.AgentBin, "path to the agent binary")
	fs.StringVar(&c.AgentArgs, "agent-args", c.AgentArgs, "extra args passed to the agent before the task args (whitespace-separated, e.g. \"--dangerously-skip-permissions\")")
	fs.StringVar(&c.AgentOneshotArgv, "agent-oneshot-argv", c.AgentOneshotArgv, "argv template for `session new --oneshot`; tokens {args} and {prompt}; default \"{args} -p {prompt}\"")
	fs.StringVar(&c.AgentResumeOneshotArgv, "agent-resume-oneshot-argv", c.AgentResumeOneshotArgv, "argv template for a `session new --oneshot` that resumes the conversation; tokens {args} and {prompt}; default \"{args} --continue -p {prompt}\"")
	fs.StringVar(&c.AgentInteractiveArgv, "agent-interactive-argv", c.AgentInteractiveArgv, "argv template for FRESH interactive opens; tokens {args} and {prompt} (the session's initial prompt; a token holding {prompt}, whole or as in --prompt={prompt}, is dropped when there is none, and a prompt sent to a template without it fails the task prompt_unsupported); default \"{args}\" (the bare binary) — e.g. \"chat {args} {prompt}\"")
	fs.StringVar(&c.AgentResumeInteractiveArgv, "agent-resume-interactive-argv", c.AgentResumeInteractiveArgv, "argv template for --resume-conversation interactive opens; tokens {args} and {prompt}, as --agent-interactive-argv; default \"{args} --continue\"")
	fs.StringVar(&c.AgentInteractivePrompt, "agent-interactive-prompt", c.AgentInteractivePrompt, "how an interactive open hands the default profile its initial prompt: argv (the default; the interactive templates' {prompt}) or typed (typed into the terminal as a bracketed paste once the agent turns bracketed paste on, for an agent whose TUI has no argv form for a first turn; the interactive templates then must not hold {prompt})")
	fs.StringVar(&c.AgentProfilesJSON, "agent-profiles", c.AgentProfilesJSON, "JSON array of extra agent profiles: [{name,bin,oneshotArgv,resumeOneshotArgv,interactiveArgv,resumeInteractiveArgv,interactivePrompt,agentArgs,streamAdapter,streamOnly,transcriptStore,isolated,execEntry,forwardEntry}]; a logFormat key is ignored since A3, kept so a replayed argv still starts")
	fs.StringVar(&c.AgentsFile, "agents-file", c.AgentsFile, "a JSON file on this host listing the agent profiles: {\"agents\": [{\"bin\": \"claude\", …}, {\"name\": \"codex\", \"bin\": \"codex\", …}]}, each with the keys of --agent-profiles (an unknown one is refused); the first is the default profile and may leave \"name\" out. Replaces --agent-profiles and every --agent-* flag, which it refuses beside it. Reread while running: a saved edit applies within a few seconds and stops no task, running tasks keep the profile they started under, and a file that does not read changes nothing. `scripts/runner.sh up --agents` writes it, `refresh-agents` rewrites it")
	// Bound and discarded: restart.py replays a runner's argv, and an unknown
	// flag would stop the replayed runner from starting (spec A-D32).
	fs.String("agent-log-format", "", "ignored since A3; kept so a replayed argv still starts")
	fs.StringVar(&c.AgentTranscriptStore, "agent-transcript-store", c.AgentTranscriptStore, "where the default agent profile keeps its transcripts, for `transcript ls/get`: \"\" (none) or a store kind the transcript helper knows (`harness-transcript -h` lists them: claude, codex, pi, agy, opencode, kiro, …)")
	// Takes a value (true / false), unlike a Go bool flag: the --agents preset
	// expansion is walked as flag/value pairs by its consumers.
	fs.Func("agent-stream-only", "true or false: the default agent profile serves event-stream sessions alone; a terminal or one-shot open on it is refused. Needs --agent-stream-adapter", func(v string) error {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return err
		}
		c.AgentStreamOnly = b
		return nil
	})
	fs.Func("agent-isolated", "true or false: the default agent profile's agent runs isolated from this host (a container, a VM): an `exec` admitted through exec_run on its tasks runs through --agent-exec-entry, or is refused when there is none; `exec --host` (exec_host) runs on this host. Port forwards likewise: through --agent-forward-entry, or refused; `forward --host` uses this host", func(v string) error {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("want true or false, got %q", v)
		}
		c.AgentIsolated = b
		return nil
	})
	fs.StringVar(&c.AgentExecEntry, "agent-exec-entry", c.AgentExecEntry, "argv prefix that runs a command where the default agent profile's agent runs (the command's argv is appended; started in the task's directory with HARNESS_TASK_ID set); needs --agent-isolated")
	fs.StringVar(&c.AgentForwardEntry, "agent-forward-entry", c.AgentForwardEntry, "argv that starts a port-forward helper where the default agent profile's agent runs (`sandbox-connect-proxy forward-stdio` behind the exec entry; started in the task's directory with HARNESS_TASK_ID set); needs --agent-isolated")
	fs.StringVar(&c.TranscriptHelper, "transcript-helper", c.TranscriptHelper,
		"path to the transcript helper (harness-transcript), which reads the agents' transcript stores for "+
			"`transcript ls/get` on behalf of every profile. Empty runs "+runner.TranscriptHelperName+" from this "+
			"agent-runner's own directory. Read per request, so replacing the helper needs no restart")
	fs.StringVar(&c.StreamAdapter, "agent-stream-adapter", c.StreamAdapter,
		"path to the event-stream adapter for the default agent profile (e.g. harness-stream-adapter). "+
			"Empty means this profile cannot serve event-stream tasks, and a request for one is refused "+
			"rather than falling back to a PTY. Read per task, so editing the adapter needs no restart")
	fs.StringVar(&c.WSPath, "ws-path", c.WSPath, "WebSocket URL path (overrides connauth.WebSocketPath)")
	fs.StringVar(&c.Hostname, "hostname", c.Hostname, "hostname to report in Hello (default: os.Hostname())")
	fs.StringVar(&c.ServerPubKey, "server-pubkey", c.ServerPubKey, "the server's public key (hex, from <data-dir>/server-key.pub on the server host); when set, the runner refuses a server that cannot prove it holds the matching private key, and agents inherit it (env: HARNESS_SERVER_PUBKEY)")
	fs.StringVar(&c.ServerPubKeyFile, "server-pubkey-file", c.ServerPubKeyFile, "path to a file holding --server-pubkey (env: HARNESS_SERVER_PUBKEY_FILE)")
	fs.StringVar(&c.RunnerKeyFile, "runner-key-file", c.RunnerKeyFile, "this runner's Ed25519 key, which the server must have enrolled (`harness-cli runner enroll`); created when absent (env: HARNESS_RUNNER_KEY_FILE; default <home>/.config/harness/runner-key, shared by every slot this user runs)")
	fs.BoolVar(&c.Version, "version", c.Version, "print the commit this binary was built from (the same line `harness-cli version` prints) and exit; needs no other flag. A RUNNING runner reports its own in `harness-cli ls` as rev=")
	fs.BoolVar(&c.PrintPubkey, "print-pubkey", c.PrintPubkey, "print this runner's public key (creating the key if absent) for `harness-cli runner enroll`, and exit; needs no other flag")
	fs.BoolVar(&c.RotateKey, "rotate-key", c.RotateKey, "write a new key (the old one is kept as <key file>.prev), print its public key, and exit. Running runners keep the old key until restarted; enroll the new one first")
	fs.BoolVar(&c.NoWorktree, "no-worktree", c.NoWorktree, "skip per-task git worktree creation; run agent processes directly in the bound repo path. Disables .claude/settings.json and .claude/skills/ injection by default (see --force-inject-harness-settings).")
	fs.BoolVar(&c.ForceInjectHarnessSettings, "force-inject-harness-settings", c.ForceInjectHarnessSettings, "only meaningful with --no-worktree: re-enable .claude/settings.json and .claude/skills/ injection at the bound repo path.")
	fs.StringVar(&c.RootsFile, "roots-file", c.RootsFile, "a JSON file on this host listing the roots and, per root, whether a task gets a git worktree (\"worktree\") and the harness settings and skills (\"inject\"): {\"roots\": [{\"path\": \"/abs/repo\"}, {\"path\": \"/abs/ws\", \"worktree\": false}]}. Replaces --roots, --no-worktree and --force-inject-harness-settings, which it refuses beside it. Reread while running: a saved edit applies within a few seconds, and a file that does not read changes nothing (\"max_tasks\", \"file_and_forward_routes\" and \"observer\", the address others reach this runner's udp listener at, may be set here too)")
	fs.StringVar(&c.WriteRootsFile, "write-roots-file", c.WriteRootsFile, "write the roots --roots, --no-worktree and --force-inject-harness-settings describe as a --roots-file at this path, and exit; refuses a path that exists")
	fs.BoolVar(&c.RootsRemoteEdit, "roots-remote-edit", c.RootsRemoteEdit, "with --write-roots-file: write \"remote_edit\": true, which lets a client with runner_edit change the file's roots, max_tasks and file_and_forward_routes (runner roots, runner max-tasks, runner file-and-forward-routes); a running runner reads the key from its --roots-file")
	fs.StringVar(&c.AgentSkillsDir, "agentskills-dir", c.AgentSkillsDir, "hot-reload: inject agent skills from this directory on disk instead of the embedded copy (env: HARNESS_AGENTSKILLS_DIR). Point it at the repo's runner/agentskills dir; then editing a SKILL.md reaches the NEXT task with no runner rebuild or restart. A subdirectory counts as a skill only if it holds a SKILL.md, so non-skill files in the directory are ignored. Empty (default) injects the embedded copy, which is frozen at this process's launch.")
	fs.BoolVar(&c.Persist, "persist", c.Persist, "auto-reconnect on disconnect (set --no-persist to disable)")
	fs.BoolVar(&c.NoPersist, "no-persist", c.NoPersist, "shortcut for --persist=false")
	fs.DurationVar(&c.PingInterval, "ping-interval", c.PingInterval, "underlying ping cadence; also bounds disconnect detection delay")
	fs.DurationVar(&c.ReconnectInit, "reconnect-initial", c.ReconnectInit, "first backoff after a disconnect")
	fs.DurationVar(&c.ReconnectMax, "reconnect-max", c.ReconnectMax, "backoff cap")
	fs.StringVar(&c.ShutdownFile, "shutdown-file", c.ShutdownFile, "path to a sentinel file the runner polls every 250ms; when it appears the runner triggers a graceful shutdown. daemon.py injects this automatically when the runner is spawned via scripts/runner.py up, so Windows downs (where SIGTERM can't reach a DETACHED_PROCESS child) can still close the WS cleanly instead of waiting for ping timeout.")
	fs.StringVar(&c.LogFile, "log-file", c.LogFile, "path to append process slog output to and serve via `runner log` (pillar C). When empty, slog writes to stderr mirrored into an in-process 1 MiB ring buffer. daemon.py injects bin/.run/<slot>.log automatically.")
	fs.StringVar(&c.WSListen, "listen", c.WSListen, "WebSocket listen host:port for server-initiated reverse-dial mode (mutually exclusive with --server-cid; mirrors harness-server's --listen). Needs the server's key (--server-pubkey / --server-pubkey-file): a listening runner otherwise takes any dialer as its server. The host must be unspecified (0.0.0.0, ::, empty) or loopback: this host's agents reach the server through this runner at a loopback address, and the runner refuses their proxy requests from any other source")
	fs.StringVar(&c.UDPListen, "udp-listen", c.UDPListen, "UDP listen host:port for server-initiated reverse-dial mode (mutually exclusive with --server-cid). Combine with --listen for ws+udp dualstack. Needs the server's key, and its host follows the same rule as --listen's when --listen is not given. An empty or unspecified host (0.0.0.0, ::) takes every interface; any other host binds only that address")
	fs.StringVar(&c.PprofListen, "pprof-listen", c.PprofListen, "serve net/http/pprof on this host:port (empty = off, the default). Turning it on ALSO enables the block and mutex profilers, which ship off because they sample on every blocking event: a CPU profile alone answers \"where does the CPU go\", which is the wrong question for a process sitting at a fraction of a core — the other half is waiting, and only the block profile and the execution trace say on what. Dev-only and unauthenticated: /debug/pprof exposes goroutine stacks and lets anyone who can reach it start a profile, so bind it to loopback or to a namespace nothing else can reach.")
}

// isListenMode reports whether either --listen or --udp-listen was set.
func (c *mainConfig) isListenMode() bool {
	return strings.TrimSpace(c.WSListen) != "" || strings.TrimSpace(c.UDPListen) != ""
}

// serverCandidates splits --server-cid into the ordered list the runner dials.
// Listen mode has none; every other mode has at least one.
//
// Syntax only — the addresses are NOT resolved here. Resolving means DNS, and a
// candidate that names the home LAN must be free to fail now and work later
// (and the other way round) without the runner restarting, so that happens per
// dial attempt inside runner.Connect. The cost of the split is that a mistyped
// transport reaches the operator as a dial error rather than a startup one; it
// is logged with the candidate text on every attempt, not swallowed.
func (c *mainConfig) serverCandidates() (runner.ServerCandidates, error) {
	if c.isListenMode() {
		return runner.ServerCandidates{}, nil
	}
	return runner.ParseServerCandidates(c.ServerCID)
}

// validate checks mutual-exclusion and required-one-of rules.
func (c *mainConfig) validate() error {
	if c.isListenMode() && c.serverCIDExplicit {
		return fmt.Errorf("--server-cid and --listen/--udp-listen are mutually exclusive")
	}
	if !c.isListenMode() && strings.TrimSpace(c.ServerCID) == "" {
		return fmt.Errorf("must provide either --server-cid (dial mode) or --listen/--udp-listen (reverse-dial mode)")
	}
	// A stray comma fails here, where the operator is still watching, rather
	// than at the first dial of a list they did not write.
	if _, err := c.serverCandidates(); err != nil {
		return err
	}
	if c.MaxTasks < 1 || c.MaxTasks > protocol.MaxRunnerTasks {
		return fmt.Errorf("--max-tasks must be 1..%d, got %d", protocol.MaxRunnerTasks, c.MaxTasks)
	}
	if strings.TrimSpace(c.AgentOneshotArgv) != "" && strings.TrimSpace(c.AgentResumeOneshotArgv) == "" {
		return fmt.Errorf("--agent-resume-oneshot-argv is required when --agent-oneshot-argv is customized")
	}
	// Same pairing rule, same reason: an agent whose fresh interactive open
	// needs a subcommand ("chat {args}") almost certainly needs it on the
	// resume open too, and the resume DEFAULT is "{args} --continue" — which
	// would drop the subcommand and launch something else entirely. Requiring
	// both makes that impossible to get half-right.
	if strings.TrimSpace(c.AgentInteractiveArgv) != "" && strings.TrimSpace(c.AgentResumeInteractiveArgv) == "" {
		return fmt.Errorf("--agent-resume-interactive-argv is required when --agent-interactive-argv is customized")
	}
	return nil
}

// resolveAgentSkillsDir applies the --agentskills-dir / HARNESS_AGENTSKILLS_DIR
// precedence (flag wins) and returns the on-disk skill source plus the skill
// names it holds. An empty resolution returns (nil, nil, nil) — the caller
// leaves runner.Config.AgentSkillsFS nil and the embedded copy is used.
//
// A non-empty dir that yields zero skills is an ERROR rather than a silent
// fallback. Skill injection is a best-effort step in the task path (its failure
// is only Warn-logged, see session.go handleOpenExec), so a typo'd path would
// otherwise produce tasks with no skills at all and nothing louder than one
// warning per task. Failing at startup puts the mistake where the operator is
// still looking.
func resolveAgentSkillsDir(flagVal, envVal string) (iofs.FS, []string, error) {
	dir := strings.TrimSpace(flagVal)
	if dir == "" {
		dir = strings.TrimSpace(envVal)
	}
	if dir == "" {
		return nil, nil, nil
	}
	// Stat first: os.DirFS does not check the path, so a bad one surfaces from
	// ListFS as `open .: no such file or directory` — the "." is the root of the
	// DirFS, and reads as a bug in the runner rather than a wrong flag value.
	st, err := os.Stat(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("--agentskills-dir %q: %w", dir, err)
	}
	if !st.IsDir() {
		return nil, nil, fmt.Errorf("--agentskills-dir %q is not a directory", dir)
	}
	fsys := os.DirFS(dir)
	names, err := agentskills.ListFS(fsys)
	if err != nil {
		return nil, nil, fmt.Errorf("--agentskills-dir %q: %w", dir, err)
	}
	if len(names) == 0 {
		return nil, nil, fmt.Errorf("--agentskills-dir %q holds no skills (a skill is a subdirectory containing SKILL.md)", dir)
	}
	return fsys, names, nil
}

func parseAgentArgsFlag(name, value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	args, err := shlex.Split(value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return args, nil
}

// buildProfiles turns the default-profile flags and --agent-profiles into the
// runner's ProfileSet, writing warnProfiles' lines to warn. Bins are not
// resolved here: resolveAgents does, after this.
func (c *mainConfig) buildProfiles(warn io.Writer) (runner.ProfileSet, error) {
	oneshotArgv, err := parseAgentArgsFlag("--agent-oneshot-argv", c.AgentOneshotArgv)
	if err != nil {
		return runner.ProfileSet{}, err
	}
	if err := runner.ValidateOneshotArgvTemplate(oneshotArgv); err != nil {
		return runner.ProfileSet{}, fmt.Errorf("--agent-oneshot-argv: %w", err)
	}
	resumeOneshotArgv, err := parseAgentArgsFlag("--agent-resume-oneshot-argv", c.AgentResumeOneshotArgv)
	if err != nil {
		return runner.ProfileSet{}, err
	}
	if err := runner.ValidateOneshotArgvTemplate(resumeOneshotArgv); err != nil {
		return runner.ProfileSet{}, fmt.Errorf("--agent-resume-oneshot-argv: %w", err)
	}
	interactiveArgv, err := parseAgentArgsFlag("--agent-interactive-argv", c.AgentInteractiveArgv)
	if err != nil {
		return runner.ProfileSet{}, err
	}
	if err := runner.ValidateInteractiveArgvTemplate(interactiveArgv); err != nil {
		return runner.ProfileSet{}, fmt.Errorf("--agent-interactive-argv: %w", err)
	}
	resumeInteractiveArgv, err := parseAgentArgsFlag("--agent-resume-interactive-argv", c.AgentResumeInteractiveArgv)
	if err != nil {
		return runner.ProfileSet{}, err
	}
	if err := runner.ValidateResumeInteractiveArgvTemplate(resumeInteractiveArgv); err != nil {
		return runner.ProfileSet{}, fmt.Errorf("--agent-resume-interactive-argv: %w", err)
	}
	interactivePrompt, err := runner.ParseInteractivePrompt(c.AgentInteractivePrompt)
	if err != nil {
		return runner.ProfileSet{}, fmt.Errorf("--agent-interactive-prompt: %w", err)
	}

	execEntry, err := parseAgentArgsFlag("--agent-exec-entry", c.AgentExecEntry)
	if err != nil {
		return runner.ProfileSet{}, err
	}
	forwardEntry, err := parseAgentArgsFlag("--agent-forward-entry", c.AgentForwardEntry)
	if err != nil {
		return runner.ProfileSet{}, err
	}

	// The single-agent flags above (--agent-bin/--agent-args/--agent-*-argv)
	// define the default (first) agent profile. --agent-profiles adds extra
	// profiles appended after it. Default profile name = basename of
	// --agent-bin, minus any Windows executable extension so
	// `--agent-bin C:/.../claude.exe` and `--agent-bin claude` advertise the
	// same profile name across the mixed-OS fleet.
	defaultProfile := runner.AgentProfile{
		Name:                  runner.DefaultProfileName(c.AgentBin),
		Bin:                   c.AgentBin,
		AgentArgs:             strings.Fields(c.AgentArgs),
		OneshotArgv:           oneshotArgv,
		ResumeOneshotArgv:     resumeOneshotArgv,
		InteractiveArgv:       interactiveArgv,
		ResumeInteractiveArgv: resumeInteractiveArgv,
		InteractivePrompt:     interactivePrompt,
		StreamAdapter:         c.StreamAdapter,
		StreamOnly:            c.AgentStreamOnly,
		TranscriptStore:       c.AgentTranscriptStore,
		Isolated:              c.AgentIsolated,
		ExecEntry:             execEntry,
		ForwardEntry:          forwardEntry,
	}
	extraProfiles, err := runner.ParseAgentProfilesJSON(c.AgentProfilesJSON)
	if err != nil {
		return runner.ProfileSet{}, fmt.Errorf("--agent-profiles: %w", err)
	}
	profiles, err := runner.NewProfileSet(defaultProfile, extraProfiles)
	if err != nil {
		return runner.ProfileSet{}, fmt.Errorf("--agent-profiles: %w", err)
	}
	warnProfiles(warn, profiles)
	return profiles, nil
}

// warnProfiles reports values consumed later in the task path that a task
// would find missing or misplaced: at startup, and for each reread of an
// agents file.
func warnProfiles(warn io.Writer, profiles runner.ProfileSet) {
	if bad := profiles.UnresolvableStreamAdapters(); len(bad) > 0 {
		fmt.Fprintf(warn, "agent-runner: event-stream adapter not resolvable now (event-stream tasks on these profiles will fail until it appears; `make build` writes it) for %v\n", bad)
	}
	if bad := profiles.UndeclaredSandboxWrappers(); len(bad) > 0 {
		fmt.Fprintf(warn, "agent-runner: these profiles run a podman sandbox wrapper and do not declare isolation, so `exec` (exec_run) on their tasks runs on THIS HOST, outside the sandbox: %v; start the slot with --agents (which declares it), not from an older recorded argv\n", bad)
	}
}

// checkTranscriptHelper reports, once at startup, what would otherwise show
// only as the first `transcript ls` failing: no helper where the runner will
// look, or a profile naming a store kind the helper does not know (a typo,
// or a helper older than the profile). It only warns, like the stream
// adapter's check: the helper is resolved per request, so one that appears
// later, or a replaced one, is used without a restart.
func checkTranscriptHelper(warn io.Writer, configured string, profiles runner.ProfileSet) {
	if len(profiles.TranscriptStores()) == 0 {
		return
	}
	path, err := runner.ResolveTranscriptHelper(configured)
	if err != nil {
		fmt.Fprintf(warn, "agent-runner: transcript helper not resolvable now (`transcript ls/get` fails until it appears; `make build` writes bin/%s): %v\n",
			runner.TranscriptHelperName, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	kinds, err := runner.TranscriptHelperKinds(ctx, path)
	if err != nil {
		fmt.Fprintf(warn, "agent-runner: transcript helper: %v\n", err)
		return
	}
	if bad := profiles.UnrecognisedTranscriptStores(kinds); len(bad) > 0 {
		fmt.Fprintf(warn, "agent-runner: unrecognised --agent-transcript-store/transcriptStore (no transcripts listed for these) for %v; %s recognises: %s\n",
			bad, path, strings.Join(kinds, ", "))
	}
}

// scrubOperatorSecret drops the operator-only secret from this process's
// environment before anything is spawned. Every spawn path hands an agent this
// process's environment — os/exec and objtrsf/exec both build the child env as
// os.Environ() plus extras — so there is no per-spawn place to filter it, and
// a runner never proves that secret itself. An agent holding it could drop its
// ticket, reconnect as kind=Client and be operator, which is what the secret
// exists to prevent. A credential (HARNESS_CREDENTIAL[_FILE]) is scrubbed for
// the same reason: a loaded credential outranks an agent's own identity, so one
// leaked into every agent would swap them all and expose its seed. scripts/daemon.py additionally keeps it out of the
// runner's INITIAL environment, which /proc/<pid>/environ shows to any
// same-uid process regardless of what is unset here.
func scrubOperatorSecret() {
	for _, k := range []string{connauth.OperatorPSKEnv, connauth.OperatorPSKFileEnv, connauth.RunnerKeyFileEnv, connauth.CredentialEnv, connauth.CredentialFileEnv} {
		os.Unsetenv(k)
	}
}

func main() {
	fs := flag.CommandLine
	cfg := newMainConfig()
	cfg.bindFlags(fs)
	flag.Parse()
	if cfg.Version {
		fmt.Println(buildinfo.Read().Line("agent-runner"))
		return
	}
	// Resolved before the scrub, which removes HARNESS_RUNNER_KEY_FILE.
	runnerKeyPath, err := resolveRunnerKeyPath(cfg.RunnerKeyFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	scrubOperatorSecret()
	if handled, err := runKeyAction(runnerKeyPath, cfg.PrintPubkey, cfg.RotateKey, os.Stdout, os.Stderr); handled {
		if err != nil {
			fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Detect whether --server-cid was explicitly set on the command line
	// (as opposed to retaining its default value). fs.Visit only visits
	// flags that were explicitly set.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		explicit[f.Name] = true
		if f.Name == "server-cid" {
			cfg.serverCIDExplicit = true
		}
	})
	if cfg.RootsRemoteEdit && cfg.WriteRootsFile == "" {
		fmt.Fprintln(os.Stderr, "agent-runner: --roots-remote-edit writes the key with --write-roots-file; for a file that exists, put \"remote_edit\": true in it")
		os.Exit(1)
	}
	// The roots file's writer exits here, beside the key actions: it needs
	// no server and no profile, only --roots.
	if cfg.WriteRootsFile != "" {
		if err := writeRootsFileAction(cfg, explicit); err != nil {
			fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "agent-runner: wrote %s\n", cfg.WriteRootsFile)
		return
	}

	if err := cfg.validate(); err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}

	connauth.WebSocketPath = cfg.WSPath

	rootsCfg, err := resolveRoots(cfg, explicit)
	roots := rootsCfg.Roots
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	// Each root's mode is logged as "runner config" at connect; the file is
	// named here, since the runner package never sees it.
	if cfg.RootsFile != "" {
		slog.Info("roots file", "path", cfg.RootsFile, "roots", len(roots))
	}
	// Minted here, above PersistLoop, for the reason runnerID is (below): the
	// task registry has to outlive any one link, or a held child's cancel func
	// dies with the connection whose loss the hold exists to survive.
	tasks := runner.NewTaskRegistry()
	// Before the git checks below, which take time per root: a file that cannot
	// be used has to end the start while runner.py up is still looking.
	agentsState, agentsWatcher, err := resolveAgents(cfg, explicit, tasks.SendRunnerAgents, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	// A worktree root that cannot give a task a worktree is warned about, not
	// refused: it can be fixed later (git init, a commit) with no restart, and
	// every open checks it again (roots-file spec D12).
	// Decided and logged here rather than at the first git query, so that a
	// host whose git runs unconfined says so at every start.
	hostgit.Confinement()
	for _, problem := range runner.WorktreeRootProblems(roots) {
		slog.Warn("worktree root unusable until fixed", "problem", problem)
	}
	checkTranscriptHelper(os.Stderr, cfg.TranscriptHelper, agentsState.Load())

	hostname := cfg.Hostname
	if hostname == "" {
		nativeHostname, err := os.Hostname()
		if err != nil {
			hostname = "unknown"
		} else {
			hostname = nativeHostname
		}
	}

	// Catch SIGTERM in addition to SIGINT so daemon.py's `p.terminate()`
	// (the default Linux down path; runner.py / runner.sh both route
	// through it) triggers a clean WS Close on shutdown instead of the
	// Go default-kill. Without this the server only notices the runner is
	// gone after the ping interval (~15s) elapses. On Windows
	// syscall.SIGTERM is a no-op — daemon.py uses TerminateProcess for
	// DETACHED_PROCESS children, which is unsignalable from user space;
	// the sentinel-file watcher started below covers that gap.
	// Both rates are set to 1 (record every event) rather than a sampling
	// fraction: this listener only exists when somebody asked for it, and a
	// sampled block profile of a rare-but-long stall reports nothing. The
	// overhead is real and perturbs throughput, so measure the rate you want to
	// quote with the flag OFF and use this to explain it, not to produce it.
	if addr := strings.TrimSpace(cfg.PprofListen); addr != "" {
		runtime.SetBlockProfileRate(1)
		runtime.SetMutexProfileFraction(1)
		go func() {
			slog.Warn("pprof listening — unauthenticated, dev only", "addr", addr)
			if err := http.ListenAndServe(addr, nil); err != nil {
				slog.Error("pprof listener exited", "err", err)
			}
		}()
	}

	hostLogReader, closeHostLog, err := hostlog.Setup(cfg.LogFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	defer closeHostLog()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// The marker is the SERVER's vocabulary (hold or not); a runner shuts down
	// the same way either way, so it is ignored here.
	shutdownwatch.WatchShutdownFile(ctx, cfg.ShutdownFile, func(string) { cancel() }, 250*time.Millisecond, slog.Default())

	pubVal, pubFile := cfg.ServerPubKey, cfg.ServerPubKeyFile
	if pubVal == "" {
		pubVal = os.Getenv(connauth.ServerPubKeyEnv)
	}
	if pubFile == "" {
		pubFile = os.Getenv(connauth.ServerPubKeyFileEnv)
	}
	serverPubKey, err := connauth.ResolveServerPubKey(pubVal, pubFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	if err := listenNeedsServerKey(cfg.isListenMode(), serverPubKey); err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	if serverPubKey != nil {
		slog.Info("server key configured: the handshake verifies the server", "pubkey", hex.EncodeToString(serverPubKey))
	}
	runnerKey, err := runner.LoadOrCreateRunnerKey(runnerKeyPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	// The path AND the key, so a runner reading a different file than the one
	// that was enrolled shows it here.
	slog.Info("runner key", "path", runnerKeyPath, "pubkey", hex.EncodeToString(runnerKey.Public().(ed25519.PublicKey)))

	// Agent skills: embedded by default; a non-empty --agentskills-dir (or
	// HARNESS_AGENTSKILLS_DIR) swaps in an on-disk FS that WriteAgentSkills
	// re-reads on every task assign. Warn-level like harness-server's
	// --webui-dir, and for the same reason: it bypasses the embedded copy, so
	// what agents are told now depends on a directory rather than on this
	// binary. Logging the resolved skill names makes a half-populated
	// directory visible immediately instead of at the next task.
	agentSkillsFS, agentSkillNames, err := resolveAgentSkillsDir(cfg.AgentSkillsDir, os.Getenv("HARNESS_AGENTSKILLS_DIR"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-runner: %v\n", err)
		os.Exit(1)
	}
	if agentSkillsFS != nil {
		slog.Warn("agent skills hot-reload: injecting from disk, embedded copy bypassed",
			"skills", agentSkillNames)
	}

	// Minted once, here, above PersistLoop: this names the PROCESS, so every
	// reconnect must carry the same value and a restart must not.
	runnerID := runner.NewRunnerID()
	rootsState := runner.NewRootsState(rootsCfg, cfg.MaxTasks)
	// A roots file is reread while the runner runs (roots-reload spec R1):
	// the watcher swaps rootsState and reports to the server on whatever
	// connection is current.
	var rootsWatcher *runner.RootsWatcher
	if cfg.RootsFile != "" {
		rootsWatcher = runner.NewRootsWatcher(cfg.RootsFile, rootsState, tasks.SendRunnerConfig, slog.Default())
		rootsWatcher.SendTargets = tasks.SendMaintenanceTargets
		rootsWatcher.Prime()
	}
	if agentsWatcher != nil {
		slog.Info("agents file", "path", cfg.AgentsFile, "agents", agentsState.Load().Names())
		agentsWatcher.Check = func(ps runner.ProfileSet) {
			warnProfiles(os.Stderr, ps)
			checkTranscriptHelper(os.Stderr, cfg.TranscriptHelper, ps)
		}
		go agentsWatcher.Run(ctx, runner.AgentsWatchInterval)
	}
	// The machine this runner runs on, every HostStatsInterval (issue
	// 9907147f). The disk is read where its worktrees are made: the roots in
	// use now, which a roots-file reread changes.
	hostStats := &runner.HostStatsReporter{
		Sample: func() protocol.HostStats {
			cur := rootsState.Load()
			paths := make([]string, len(cur.Roots))
			for i, r := range cur.Roots {
				paths[i] = r.Path
			}
			return hoststats.Sample(paths)
		},
		Send:        tasks.SendHostStats,
		SampleCPU:   hoststats.NewCPUSampler().Usage,
		SendCPU:     tasks.SendHostCPUUsage,
		SendMachine: func() error { return tasks.SendHostMachine(hoststats.Machine()) },
		Logger:      slog.Default(),
	}
	go hostStats.Run(ctx, runner.HostStatsInterval)
	runCfg := runner.Config{
		RunnerID:         runnerID,
		Tasks:            tasks,
		ProcessCtx:       ctx,
		Roots:            roots,
		MaxTasks:         runner.EffectiveMaxTasks(rootsCfg, cfg.MaxTasks),
		RootsState:       rootsState,
		RootsWatcher:     rootsWatcher,
		HostStats:        hostStats,
		Hostname:         hostname,
		AgentsState:      agentsState,
		AgentsWatcher:    agentsWatcher,
		TranscriptHelper: cfg.TranscriptHelper,
		Logger:           slog.Default(),
		HostLog:          hostLogReader,
		ServerPubKey:     serverPubKey,
		RunnerKey:        runnerKey,
		NotEnrolledOnce:  new(sync.Once),
		AgentSkillsFS:    agentSkillsFS,
		PingInterval:     cfg.PingInterval,
		// runner kick: end the tasks, close the connection, exit 0. Dial
		// mode's PersistLoop does not reconnect after the cancel; listen
		// mode's ListenAndServe drains and returns.
		OnLeave: func(by string) {
			slog.Warn("leaving: the server asked this runner to go", "by", by)
			cancel()
		},
	}

	if rootsWatcher != nil {
		rootsWatcher.ObserverChanged = func() { runner.ReportDirectSocket(runCfg, cfg.UDPListen != "") }
		go rootsWatcher.Run(ctx, runner.RootsWatchInterval)
	}

	if cfg.isListenMode() {
		// Reverse-dial mode: server connects inbound to the runner.
		// runCfg.ServerCandidates is intentionally left empty here — the listen
		// branch has no address to dial, because the runner doesn't know the
		// server's CID at startup.
		// driveAfterConn populates session.ServerCID from the accepted peer.Conn's
		// ConnectionID once the server dials in, so HARNESS_SERVER_CID injected into
		// agent subprocesses points to the actual server endpoint.
		lcfg := runner.ListenConfig{
			Config:    runCfg,
			WSListen:  cfg.WSListen,
			UDPListen: cfg.UDPListen,
			WSPath:    cfg.WSPath,
		}
		if err := runner.ListenAndServe(ctx, lcfg); err != nil && err != context.Canceled {
			slog.Error("runner listen exit", "err", err)
			os.Exit(1)
		}
		return
	}

	// Dial mode: hand Connect the candidate list and let it resolve one per
	// attempt. validate() already rejected a malformed list.
	candidates, err := cfg.serverCandidates()
	if err != nil {
		slog.Error("server-cid", "err", err)
		os.Exit(1)
	}
	runCfg.ServerCandidates = candidates
	if candidates.Len() > 1 {
		slog.Info("server candidates", "order", candidates.All())
	}

	// ONE endpoint for this process, built above the loop. Every reconnect
	// opens a new Connection on it; the socket, its connection map and its
	// sweepers stay put. Building one per attempt is what this used to do, and
	// peer.StartEndpointMaintenance records what that cost.
	endpoint, err := runner.NewDialEndpoint(runCfg)
	if err != nil {
		slog.Error("server-cid", "err", err)
		os.Exit(1)
	}

	enabled := cfg.Persist && !cfg.NoPersist

	err = connauth.PersistLoop(ctx,
		func(dialCtx context.Context) (connauth.PersistHandle, error) {
			return runner.ConnectWith(dialCtx, endpoint, runCfg)
		},
		func(runCtx context.Context, h connauth.PersistHandle) error {
			rh := h.(*runner.RunHandle)
			return runner.OnConnect(runCtx, rh)
		},
		connauth.PersistConfig{
			Enabled:        enabled,
			InitialBackoff: cfg.ReconnectInit,
			MaxBackoff:     cfg.ReconnectMax,
			Logger:         slog.Default(),
			OnState: func(s connauth.PersistState) {
				slog.Info("runner persist state",
					"phase", s.Phase, "attempt", s.Attempt,
					"next_retry", s.NextRetry, "err", s.LastError)
			},
		})
	if left := tasks.EndTasks(runner.TaskEndTimeout); left > 0 {
		slog.Warn("exiting with tasks still ending", "tasks", left, "waited", runner.TaskEndTimeout)
	}
	if err != nil {
		slog.Error("runner exit", "err", err)
		os.Exit(1)
	}
}
