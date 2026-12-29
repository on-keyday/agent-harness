//go:build !js

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/cliopts"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/cli/workspace"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/objtrsf/objproto"
	"golang.org/x/term"
)

// workspaceRepo is the `repo` a --workspace supplied, consulted by the two
// places that fall back to HARNESS_REPO_PATH (the file subcommand here and
// `session new` in session.go). A package-level var rather than an os.Setenv:
// the workspace is a tier BELOW the environment, and writing it into the
// environment would erase that distinction for anything reading it later.
var workspaceRepo string

func main() {
	serverCID := flag.String("server-cid", "",
		"server address: transport:host:port-id, or a URL ws(s)://host[:port]/path, dialed by name (env: HARNESS_SERVER_CID; workspace: server-cid; default ws:127.0.0.1:8539-*)")
	wsPath := flag.String("ws-path", "", "WebSocket URL path (env: HARNESS_WS_PATH; workspace: ws-path; default /ws)")
	configPath := flag.String("config", "", "workspace config file (env: HARNESS_CONFIG; default ./.harness/config)")
	wsName := flag.String("workspace", "", "workspace whose server-cid / ws-path / repo to use (see `workspace ls`)")
	credentialFile := flag.String("credential-file", "",
		"file holding a credential <task-id>:<seed> (mode 0600): connect as that credential task (env: HARNESS_CREDENTIAL_FILE, then HARNESS_CREDENTIAL)")
	logLevel := flag.String("log-level", "", "slog level for this process: debug, info, warn or error (env: HARNESS_LOG_LEVEL; default warn)")
	flag.Usage = usage
	flag.Parse()

	// The connection layers (objtrsf's objproto and transport, cli's own dial)
	// log every connection's start and end at INFO. In a daemon that is a
	// trail worth keeping; in a one-shot command it is two to four lines on
	// every invocation, landing in an agent's context and in every hook's
	// output. So this process starts at WARN, and the trail is one flag or one
	// variable away. The server and the runner are other binaries and keep INFO.
	// Installed before any verb dials: a loaded credential decides which
	// principal every connection from this process is (cli.LoadCredential).
	connauth.SetCredentialFile(*credentialFile)

	lvl, err := parseLogLevel(cliopts.ResolveString(*logLevel, "HARNESS_LOG_LEVEL"))
	if err != nil {
		die(err)
	}
	slog.SetLogLoggerLevel(lvl)

	wsFile, _, werr := workspace.Load(*configPath)
	// A named config that does not exist yet is only fatal here when
	// --workspace needs a value from it. Otherwise the verbs that read the
	// file report it themselves — and `workspace pull` creates it, which is
	// how a new PC gets one (spec 2026-12-14-workspace-server-copy).
	if werr != nil && (*wsName != "" || !errors.Is(werr, fs.ErrNotExist)) {
		die(fmt.Errorf("config: %w", werr))
	}
	var wsServerCID, wsWSPath string
	if *wsName != "" {
		w, ok := wsFile.Workspace(*wsName)
		if !ok {
			die(fmt.Errorf("config: no workspace named %q", *wsName))
		}
		wsServerCID, wsWSPath, workspaceRepo = w.ServerCID, w.WSPath, w.Repo
	}

	resolvedWS := cliopts.ResolveStringWith(*wsPath, "HARNESS_WS_PATH", wsWSPath)
	if resolvedWS == "" {
		resolvedWS = "/ws"
	}
	connauth.WebSocketPath = resolvedWS

	if flag.NArg() == 0 {
		usage()
		os.Exit(2)
	}
	sub := flag.Arg(0)
	args := flag.Args()[1:]
	ctx := context.Background()

	// The two ladder tiers this SURFACE owns (D7), installed once instead of
	// passed at each call site -- three of which used to pass nil and lose
	// HARNESS_REPO_PATH on verbs that declare it.
	verb.EnvLookup = os.Getenv
	verb.WorkspaceLookup = func(k string) string {
		if k == "repo" {
			return workspaceRepo
		}
		return ""
	}
	workspaceCfgPath = *configPath
	workspaceSelected = *wsName
	workspaceServerCIDStr = cliopts.ResolveStringWith(*serverCID, "HARNESS_SERVER_CID", wsServerCID)

	parseCID := func() objproto.ConnectionID {
		val := cliopts.ResolveStringWith(*serverCID, "HARNESS_SERVER_CID", wsServerCID)
		if val == "" {
			val = "ws:127.0.0.1:8539-*"
		}
		cid, err := cliopts.ResolveServerCID(val)
		if err != nil {
			die(err)
		}
		return cid
	}

	// Everything the declaration gives this surface, routed by the GENERATED
	// dispatcher. It was a 29-case switch over the FIRST WORD plus, inside
	// eight of those cases, a hand-written walk over the second and third --
	// the shape that let `harness-cli` carry three verbs the table did not
	// know, and let the table carry verbs this binary never reached.
	//
	// `git <task-id> <sub>` is the one line the path match cannot find on its
	// own: the id sits in the MIDDLE of the verb, so no prefix of the tokens
	// is the path. It is peeled here exactly as the TUI and the WebUI peel it,
	// and goes through the same generated entry.
	tokens := append([]string{sub}, args...)
	// The verb may send only the kinds its declaration lists (spec D14): the
	// MCP tool list is derived from that declaration, so a body that outgrows
	// it fails here, the first time anyone runs it.
	if sp, ok := cliSpecFor(tokens); ok {
		ctx = cli.WithExpectedKinds(ctx, sp.FlagSetName(), sp.Sends)
	}
	h := cliVerbs{ctx: ctx, cid: parseCID, out: os.Stdout}

	if err, handled, perr := verb.DispatchCLILine[error](h, tokens, nil); handled {
		if perr != nil {
			die(perr)
		}
		if err != nil {
			die(err)
		}
		return
	}
	// A family word with no sub-verb -- `file`, `session`, `board` -- reaches
	// here, and so does an outright unknown one. A retired verb gets the one
	// line naming its replacement instead of the full usage, which would bury
	// it.
	if !retiredVerbHintTo(os.Stderr, sub) && !familyUsageTo(os.Stderr, sub) {
		usage()
	}
	os.Exit(2)
}

// cliSpecFor is the declaration a command line dispatches to: the longest
// declared path its leading words spell, or `git <task-id> <sub>`, whose id
// sits inside the path.
func cliSpecFor(tokens []string) (verb.VerbSpec, bool) {
	for n := verb.MaxPathLen; n >= 1; n-- {
		if len(tokens) < n {
			continue
		}
		if sp, ok := verb.Lookup(tokens[:n]...); ok && sp.CmdlineSurfaces.Has(verb.CLI) {
			return sp, true
		}
	}
	if len(tokens) >= 3 && tokens[0] == "git" {
		if sp, ok := verb.Lookup("git", tokens[2]); ok {
			return sp, true
		}
	}
	return verb.VerbSpec{}, false
}

// retiredVerbs maps a verb the table no longer declares to what replaced it.
// TestRetiredVerbsAreNotDeclared keeps an entry from shadowing a verb that
// comes back.
var retiredVerbs = map[string]string{
	"submit": "`submit` is retired: use `session new --oneshot` " +
		"(with --background --deadline D --agent A to queue it while every runner is busy)",
	"logs": "`logs` is retired with the task log: read a run with `session snapshot <id>` " +
		"or `session attach <id>`, an agent's transcript with `transcript get`",
}

// retiredVerbHintTo writes head's replacement if head is a retired verb, and
// reports whether it was one.
func retiredVerbHintTo(w io.Writer, head string) bool {
	hint, ok := retiredVerbs[head]
	if ok {
		fmt.Fprintf(w, "harness-cli: %s\n", hint)
	}
	return ok
}

// familyUsageTo writes one family's help: its synopses and notes, straight
// from the table. Reports whether `head` names a family at all.
//
// It replaces serverUsage / boardUsage / agentUsage / workspaceUsage -- about
// sixty lines that restated the grammar a third time, after usage() and after
// the parser. Their prose is not lost: it moved into VerbSpec.Notes and
// FamilyNotes, beside the verbs it describes, where usage() prints it too.
func familyUsageTo(w io.Writer, head string) bool {
	paths := verb.PathsForSurface(verb.CLI)
	found := false
	for _, p := range paths {
		f := strings.Fields(p)
		if len(f) < 2 || f[0] != head {
			continue
		}
		if !found {
			fmt.Fprintf(w, "usage: harness-cli %s {%s} ...\n\n",
				head, strings.Join(familySubverbs(head), "|"))
			found = true
		}
		sp, ok := verb.Lookup(f...)
		if !ok {
			continue
		}
		lines := sp.For(verb.CLI).UsageLines()
		fmt.Fprintf(w, "  %s\n", lines[0])
		for _, n := range lines[1:] {
			fmt.Fprintf(w, "      %s\n", n)
		}
	}
	if !found {
		return false
	}
	for _, n := range verb.FamilyNotes[head] {
		fmt.Fprintf(w, "\n%s\n", n)
	}
	return true
}

// familySubverbs lists the declared second words under one first word, in
// table order and without repeats. Empty when the word heads no multi-word
// path -- which is what tells an unknown verb apart from a family named
// without a sub-verb.
//
// Deduplicated because a three-word path contributes its middle word once per
// leaf: `session stream {attach,turn,approve,interrupt,finish}` would
// otherwise print "stream" five times.
func familySubverbs(head string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range verb.PathsForSurface(verb.CLI) {
		f := strings.Fields(p)
		if len(f) < 2 || f[0] != head || seen[f[1]] {
			continue
		}
		seen[f[1]] = true
		out = append(out, f[1])
	}
	return out
}

// interruptStopGrace is how long a first interrupt gets to unwind cleanly
// before the process stops waiting for it.
const interruptStopGrace = 5 * time.Second

// interruptContext cancels ctx on the first interrupt and makes the second one
// authoritative, because a graceful stop that does not finish is
// indistinguishable from a hang at the keyboard.
//
// A forward's clean shutdown depends on the far side: listeners close, control
// streams unwind, registrations deregister. When any of that fails to return —
// which is what "Ctrl-C does not stop it" means — the operator is left with a
// process they cannot end from the terminal. So: the first interrupt cancels,
// and if the process is still alive interruptStopGrace later, or a second
// interrupt arrives, it prints where every goroutine is parked and exits 130.
//
// The dump is the point on Windows, where there is no SIGQUIT to ask for one:
// the stack of a hung shutdown is exactly the evidence needed to fix it, and
// it has to be captured on the machine that reproduces it.
func interruptContext(label string, parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt)
	stopped := make(chan struct{})
	go func() {
		select {
		case <-sig:
		case <-ctx.Done():
			return
		}
		fmt.Fprintln(os.Stderr, label+": stopping…")
		cancel()
		select {
		case <-stopped:
		case <-sig: // second interrupt: stop waiting
			forceExitWithStacks(label, "interrupted twice")
		case <-time.After(interruptStopGrace):
			forceExitWithStacks(label, fmt.Sprintf("did not stop within %s", interruptStopGrace))
		}
	}()
	return ctx, sync.OnceFunc(func() {
		signal.Stop(sig)
		close(stopped)
		cancel()
	})
}

// forceExitWithStacks reports why the process is leaving and dumps every
// goroutine, so a shutdown that hung leaves evidence rather than a mystery.
func forceExitWithStacks(label, reason string) {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	fmt.Fprintf(os.Stderr, "%s: %s — forcing exit. Goroutine dump follows.\n%s\n", label, reason, buf[:n])
	os.Exit(130)
}

// parseLogLevel reads --log-level / HARNESS_LOG_LEVEL. Empty is the default,
// WARN. Anything slog.Level accepts is accepted ("info", "WARN", "debug-4").
func parseLogLevel(s string) (slog.Level, error) {
	if s == "" {
		return slog.LevelWarn, nil
	}
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return 0, fmt.Errorf("--log-level / HARNESS_LOG_LEVEL %q: want debug, info, warn or error", s)
	}
	return l, nil
}

func usage() { usageTo(os.Stderr) }

func usageTo(w io.Writer) {
	fmt.Fprintln(w, "usage: harness-cli [--server-cid CID] [--ws-path PATH] [--config PATH] [--workspace NAME] [--credential-file PATH] <subcommand> [args]")
	fmt.Fprintln(w, "")
	// The global flags are not verbs -- they are parsed by the top-level
	// FlagSet before a subcommand is chosen -- so they are the one part of
	// this text the table does not hold.
	fmt.Fprintln(w, "Global flags fall back to env, then to a --workspace (flag > env > workspace > default):")
	fmt.Fprintln(w, "  --server-cid  HARNESS_SERVER_CID  (workspace: server-cid; default ws:127.0.0.1:8539-*)")
	fmt.Fprintln(w, "                    a URL, ws(s)://host[:port]/path, is dialed by name: for a server behind a reverse proxy or tunnel")
	fmt.Fprintln(w, "  --ws-path     HARNESS_WS_PATH     (workspace: ws-path; default /ws; a server-cid URL carries its own path)")
	fmt.Fprintln(w, "  --config      HARNESS_CONFIG      (default ./.harness/config; never read inside a task)")
	fmt.Fprintln(w, "  --workspace   NAME                which workspace in that file supplies server-cid / ws-path / repo")
	fmt.Fprintln(w, "  --credential-file  HARNESS_CREDENTIAL_FILE, then HARNESS_CREDENTIAL (<task-id>:<seed>)")
	fmt.Fprintln(w, "                    connect as that credential task and as nothing else: the operator PSK and an agent's env are not sent")
	fmt.Fprintln(w, "  --log-level   HARNESS_LOG_LEVEL   (default warn; info adds each connection's start and end)")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")

	// Every declared CLI verb, in table order, with the SYNOPSIS generated
	// from its flags and positionals. It was 166 hand-written lines, and the
	// completeness test that kept every verb mentioned could not check what
	// the mention SAID: `--caps ... default all` outlived the declaration's
	// flip to default-none, which is the most dangerous direction for a help
	// text to be stale in.
	//
	// Prose that a synopsis cannot carry lives in the table too, as
	// VerbSpec.Notes, so it sits beside the grammar it explains.
	var family string
	for _, path := range verb.PathsForSurface(verb.CLI) {
		sp, ok := verb.Lookup(strings.Fields(path)...)
		if !ok {
			continue
		}
		// Family prose is printed when the family CHANGES, after its last
		// verb, so `git`'s five shared lines appear once instead of six times.
		if head := strings.Fields(path)[0]; head != family {
			printFamilyNotes(w, family)
			family = head
		}
		lines := sp.For(verb.CLI).UsageLines()
		fmt.Fprintf(w, "  %s\n", lines[0])
		for _, n := range lines[1:] {
			fmt.Fprintf(w, "      %s\n", n)
		}
	}
	printFamilyNotes(w, family)

	// The two flags the spawn verb carries, described ONCE and from the
	// declaration: CapsFlagUsage is the same string the --caps flag's own
	// help is built from, and ScopeGrammar is what ParseScope accepts. The
	// old text restated both per verb, which is how "default all" survived
	// the flip to default-none in three places at once.
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Authority (session new, and `caps set` on a live task):")
	fmt.Fprintf(w, "  --caps   %s\n", verb.CapsFlagUsage)
	fmt.Fprintf(w, "  --scope  which tasks those caps may target: %s (default subtree)\n", cli.ScopeGrammar)
	// Four spaces, not two: at two the reverse guard reads the first word as
	// a verb this binary should accept, which is exactly what that guard is
	// for -- a continuation describes, it does not name.
	fmt.Fprintln(w, "    `caps` prints every capability with the sentence saying what it gates.")
}

// printFamilyNotes writes one family's shared prose, if it declares any.
func printFamilyNotes(w io.Writer, family string) {
	for _, n := range verb.FamilyNotes[family] {
		fmt.Fprintf(w, "      %s\n", n)
	}
}

// helpWidth is what `<verb> -h` wraps to: the terminal's width when stdout is
// one, and 100 when it is not.
//
// Asked HERE rather than in cli/verb because this is the process that has a
// terminal. `harness-cli session new -h | less` is a pipe, and GetSize fails on
// it — which is the right answer, not a fallback: the reader's pager decides
// how to fold, and a width guessed from the writer's side would be wrong for it.
func helpWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 20 {
		return w
	}
	return 100
}

func die(err error) {
	// -h is a request that was answered, not a failure. It prints to STDOUT and
	// exits 0 — `harness-cli session new -h | less` works, and a script that
	// checks the status does not see a false error.
	//
	// Rendered from the spec rather than printed as the error's text, because
	// the width belongs to this process: Error() cannot wrap and this can.
	var help *verb.HelpRequested
	if errors.As(err, &help) {
		for _, l := range help.Lines(helpWidth()) {
			fmt.Println(l)
		}
		os.Exit(0)
	}
	if errors.Is(err, flag.ErrHelp) {
		fmt.Println(err)
		os.Exit(0)
	}
	var ec exitCodeError
	if errors.As(err, &ec) {
		if ec.msg != "" {
			fmt.Fprintln(os.Stderr, ec.msg)
		}
		os.Exit(ec.code)
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
