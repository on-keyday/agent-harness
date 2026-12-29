package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	_ "net/http/pprof" // registers /debug/pprof/* on http.DefaultServeMux
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/hostlog"
	"github.com/on-keyday/agent-harness/server"
	"github.com/on-keyday/agent-harness/shutdownwatch"
	"github.com/on-keyday/agent-harness/webui"
)

var (
	listen               = flag.String("listen", "127.0.0.1:8539", "WebSocket listen host:port (use :8539 to dual-stack on all interfaces; loopback by default; empty disables WS leg, requires --udp-listen or --vsock-listen)")
	udpListen            = flag.String("udp-listen", "", "UDP listen host:port (empty = disabled). An empty or unspecified host (:8541, 0.0.0.0, ::) takes every interface and both address families; any other host binds only that address. Combine with --listen for ws+udp dualstack.")
	vsockListen          = flag.Uint("vsock-listen", 0, "AF_VSOCK port to accept on from any CID, e.g. runners in local VMs dialing vsock:2:<port>-* (Linux; 0 = disabled). Combines with --listen / --udp-listen.")
	tlsCert              = flag.String("tls-cert", "", "PEM certificate for the --listen WebSocket/WebUI listener; with --tls-key the server serves wss:// and https:// (clients do not verify it: objproto authenticates the peer)")
	tlsKey               = flag.String("tls-key", "", "PEM private key for --tls-cert")
	dataDir              = flag.String("data-dir", "./harness-data", "persistent data dir")
	taskRetain           = flag.Duration("task-retain", 0, "auto-prune terminal tasks older than this (0 = keep forever)")
	holdWindow           = flag.Duration("hold-window", 90*time.Second, "after a DELIBERATE shutdown, how long a runner keeps its tasks' children alive with no server so this server's successor can re-adopt them; 0 disables holding (a deliberate shutdown then kills every task, as a crash does)")
	holdAckTimeout       = flag.Duration("hold-ack-timeout", 1500*time.Millisecond, "how long a shutdown waits for each runner to say which tasks it will keep; short because the sequence sits inside daemon_down's hard-kill window, and a runner that misses it holds nothing")
	wsPath               = flag.String("ws-path", "/ws", "WebSocket URL path (overrides connauth.WebSocketPath)")
	agentboardRing       = flag.Int("agentboard-ring", 64, "agentboard ring buffer entries per topic")
	agentboardTTL        = flag.Duration("agentboard-ttl", 30*time.Minute, "agentboard topic TTL after last publish")
	agentboardMaxTopics  = flag.Int("agentboard-max-topics", 1024, "agentboard max active topics")
	agentboardMaxPayload = flag.Int("agentboard-max-payload", 1024*1024, "agentboard max payload bytes per message. Costs scale with it in two places: retention (max-topics x ring x this) and the transient read of an in-flight send (this + 64KiB each). It does NOT set what an agent is handed inline — the inbox hooks stop inlining a body past 64KiB and point at a command that fetches it, so raising this admits larger messages without spending the recipient's context on them.")
	operatorPSK          = flag.String("operator-psk", "", "operator-only secret (env: HARNESS_OPERATOR_PSK). Operator surfaces (cli/tui/webui) must prove this via the binder; NEVER inject it into agents. With neither this nor --operator-psk-file set, one is generated into <data-dir>/operator-psk.")
	operatorPSKFile      = flag.String("operator-psk-file", "", "path to operator-psk file; auto-generated on first run if absent")
	serverKeyFile        = flag.String("server-key-file", "", "path to the server's Ed25519 signing key (hex seed); auto-generated if absent. Default <data-dir>/server-key. Its public half is written to <data-dir>/server-key.pub and logged at startup: configure it on clients as HARNESS_SERVER_PUBKEY (runners: --server-pubkey) so they refuse an impostor server.")
	permitNoOperatorPSK  = flag.Bool("dangerously-permit-no-operator-psk", false, "run WITHOUT an operator secret. Operator surfaces then prove nothing, so an in-task agent can drop its ticket, reconnect as an operator kind and hold Capability_All. Off by default: an operator secret is required, generated under --data-dir when none is supplied.")
	ringSize             = flag.Int64("detach-ring-buffer-size", 1<<20, "byte size of per-detached-session scrollback ring buffer (default 1 MiB)")
	recordDefault        = flag.Bool("record", false, "record the PTY output of every interactive session whose open says nothing either way (--record / --no-record on the open). Off by default. Records live under <data-dir>/records; input is never recorded")
	recordRunMax         = flag.Int64("record-run-max", 64<<20, "bytes of PTY output kept per run's record (default 64 MiB); past it the oldest eighth is dropped, so the record keeps the most recent part")
	recordTotalMax       = flag.Int64("record-total-max", 1<<30, "bytes on disk for all PTY records together (default 1 GiB); past it the oldest segment on the server is dropped, whichever task's it is, even from a record kept forever")
	recordRetention      = flag.Duration("record-retention", 0, "how long a new PTY record is kept after its run ends; 0 = forever (the default). Changeable per record with `record keep`")
	notifyHook           = flag.String("notify-hook", "", "external command line invoked on each notify request (stdin: JSON; env: HARNESS_NOTIFY_*); whitespace-split into executable + args (no quoting). Fallbacks: env HARNESS_NOTIFY_HOOK, then first non-# line of <data-dir>/notify-hook — write the command there once and it survives restarts. Empty everywhere disables egress.")

	shutdownFile = flag.String("shutdown-file", "", "path to a sentinel file the server polls every 250ms; when it appears the server triggers a graceful shutdown. daemon.py injects this automatically when the server is spawned via scripts/server.py up, so Windows downs (where SIGTERM can't reach a DETACHED_PROCESS child) can still close WS connections cleanly instead of being TerminateProcess'd cold.")
	logFile      = flag.String("log-file", "", "path to append process slog output to and serve via `server log` (pillar C). When empty, slog writes to stderr mirrored into an in-process 1 MiB ring buffer. daemon.py injects bin/.run/<slot>.log automatically.")

	webuiDir = flag.String("webui-dir", "", "dev hot-reload: serve WebUI assets from this directory on disk instead of the embedded copy (env: HARNESS_WEBUI_DIR). Point it at the repo's webui/ dir; then `make webui-build` + a browser refresh picks up wasm/js/css changes with no server rebuild or restart. Empty (default) serves the embedded assets.")

	pprofListen = flag.String("pprof-listen", "", "serve net/http/pprof on this host:port (empty = off, the default). Turning it on ALSO enables the block and mutex profilers, which ship off because they sample on every blocking event: a CPU profile alone answers \"where does the CPU go\", which is the wrong question for a process sitting at half a core — the other half is waiting, and only the block profile says on what. Dev-only and unauthenticated: /debug/pprof exposes goroutine stacks and lets anyone who can reach it start a profile, so bind it to loopback or to a namespace nothing else can reach.")
)

// keyFile is where a secret is kept: a datadir.File in the data dir, or the
// path a flag names, which may be a symlink to anywhere.
type keyFile interface {
	ReadFile() ([]byte, error)
	Write([]byte) error
	String() string
}

type namedFile string

func (f namedFile) ReadFile() ([]byte, error) { return os.ReadFile(string(f)) }
func (f namedFile) Write(b []byte) error      { return os.WriteFile(string(f), b, 0o600) }
func (f namedFile) String() string            { return string(f) }

// resolveSecret reads a secret: an explicit value wins; otherwise the file,
// generated (32 random bytes, hex) when absent or blank. With neither there is
// no secret.
func resolveSecret(pskVal, pskFile string) ([]byte, error) {
	if pskVal != "" {
		return []byte(pskVal), nil
	}
	if pskFile == "" {
		return nil, nil
	}
	return secretFrom(namedFile(pskFile))
}

func secretFrom(file keyFile) ([]byte, error) {
	data, err := file.ReadFile()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("psk-file read: %w", err)
	}
	if v := strings.TrimSpace(string(data)); v != "" {
		return []byte(v), nil
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("psk generate: %w", err)
	}
	encoded := hex.EncodeToString(raw[:])
	if err := file.Write([]byte(encoded + "\n")); err != nil {
		return nil, fmt.Errorf("psk-file write: %w", err)
	}
	slog.Info("generated PSK", "path", file.String())
	return []byte(encoded), nil
}

// operatorPSKFileName is where the operator secret is generated when nothing
// names one: under --data-dir, beside the WAL.
const operatorPSKFileName = "operator-psk"

// resolveOperatorPSK is resolveSecret with a default: an operator secret is
// REQUIRED. Given no value and no file it is generated into
// <data-dir>/operator-psk, so a server started with nothing still refuses
// operator authority to whoever has not read that file. Only permitNone
// (--dangerously-permit-no-operator-psk) lifts that; operator surfaces then
// prove nothing and server.Run warns.
func resolveOperatorPSK(val, file, dataDir string, permitNone bool) ([]byte, error) {
	if val == "" && file == "" {
		if permitNone {
			return nil, nil
		}
		if dataDir == "" {
			return nil, errors.New("no operator PSK and no --data-dir to generate one into; pass --operator-psk / HARNESS_OPERATOR_PSK / --operator-psk-file, or --dangerously-permit-no-operator-psk")
		}
		// server.Run creates the data dir too, but only after this has run.
		if err := datadir.Create(dataDir); err != nil {
			return nil, fmt.Errorf("data-dir for %s: %w", operatorPSKFileName, err)
		}
		return secretFrom(datadir.In(dataDir, operatorPSKFileName))
	}
	return resolveSecret(val, file)
}

// serverKeyFileName is where the server's signing key lives when
// --server-key-file is not given; its public half goes to <name>.pub beside it.
const serverKeyFileName = "server-key"

const runnerKeysFileName = "runner-keys.json"

const schedulesFileName = "schedules.json"
const issuesFileName = "issues.json"
const capsRequestsFileName = "caps_requests.json"
const workspacesFileName = "workspaces.json"

// loadWorkspaces reads <data-dir>/workspaces.json (workspace-server-copy spec
// W4). A file that does not parse is a startup error. With no data dir the
// copies live in memory only.
func loadWorkspaces(dataDir string) (*server.WorkspaceStore, error) {
	if dataDir == "" {
		slog.Warn("no --data-dir: workspace copies will not survive a restart")
		return server.LoadWorkspaceStore("")
	}
	return server.LoadWorkspaceStore(filepath.Join(dataDir, workspacesFileName))
}

// loadCapsRequests reads <data-dir>/caps_requests.json (caps-request spec
// D11). A file that does not parse is a startup error. With no data dir the
// list lives in memory only.
func loadCapsRequests(dataDir string) (*server.CapsRequestStore, error) {
	if dataDir == "" {
		return server.LoadCapsRequestStore("")
	}
	return server.LoadCapsRequestStore(filepath.Join(dataDir, capsRequestsFileName))
}

// loadIssues reads <data-dir>/issues.json. A file that does not parse is a
// startup error. With no data dir the set lives in memory only.
func loadIssues(dataDir string) (*server.IssueStore, error) {
	if dataDir == "" {
		slog.Warn("no --data-dir: issues will not survive a restart")
		return server.LoadIssueStore("")
	}
	return server.LoadIssueStore(filepath.Join(dataDir, issuesFileName))
}

// loadSchedules reads <data-dir>/schedules.json. A file that does not parse
// is a startup error. With no data dir the set lives in memory only.
func loadSchedules(dataDir string) (*server.ScheduleStore, error) {
	if dataDir == "" {
		slog.Warn("no --data-dir: schedules will not survive a restart")
		return server.LoadScheduleStore("")
	}
	return server.LoadScheduleStore(filepath.Join(dataDir, schedulesFileName))
}

// loadRunnerKeys reads <data-dir>/runner-keys.json. A file that does not parse
// is a startup error. With no data dir the set lives in memory only.
func loadRunnerKeys(dataDir string) (*server.RunnerKeyStore, error) {
	if dataDir == "" {
		slog.Warn("no --data-dir: runner enrollments will not survive a restart")
		return server.LoadRunnerKeyStore("", nil)
	}
	if err := datadir.Create(dataDir); err != nil {
		return nil, err
	}
	return server.LoadRunnerKeyStore(filepath.Join(dataDir, runnerKeysFileName), nil)
}

const actionsFileName = "actions.json"

// loadActions reads <data-dir>/actions.json. A file that does not parse, or
// holds a definition the shared rule refuses, is a startup error. With no data
// dir the set lives in memory only.
func loadActions(dataDir string) (*server.ActionStore, error) {
	if dataDir == "" {
		slog.Warn("no --data-dir: actions will not survive a restart")
		return server.LoadActionStore("")
	}
	if err := datadir.Create(dataDir); err != nil {
		return nil, err
	}
	return server.LoadActionStore(filepath.Join(dataDir, actionsFileName))
}

const oidcFileName = "oidc.json"

// loadOIDC reads <data-dir>/oidc.json, which the server alone writes. A file
// that does not parse is a startup error. With no data dir it lives in memory.
func loadOIDC(dataDir string) (*server.OIDCStore, error) {
	if dataDir == "" {
		slog.Warn("no --data-dir: identity providers and logins will not survive a restart")
		return server.LoadOIDCStore("")
	}
	if err := datadir.Create(dataDir); err != nil {
		return nil, err
	}
	return server.LoadOIDCStore(filepath.Join(dataDir, oidcFileName))
}

const runnerDialsFileName = "runner-dials.json"

// loadRunnerDials reads <data-dir>/runner-dials.json, the runners this server
// keeps dialing. A file that does not parse is a startup error.
func loadRunnerDials(dataDir string) (*server.RunnerDialStore, error) {
	if dataDir == "" {
		return server.LoadRunnerDialStore("")
	}
	return server.LoadRunnerDialStore(filepath.Join(dataDir, runnerDialsFileName))
}

// resolveServerKey loads the server's Ed25519 key, generating it on first run
// the way resolveOperatorPSK does. A file that exists but does not parse is an
// error: regenerating would silently invalidate every client's pinned key.
func resolveServerKey(path, dataDir string) (ed25519.PrivateKey, error) {
	var file keyFile = namedFile(path)
	if path == "" {
		if dataDir == "" {
			return nil, errors.New("no --server-key-file and no --data-dir to keep a server key in")
		}
		if err := datadir.Create(dataDir); err != nil {
			return nil, fmt.Errorf("data-dir for %s: %w", serverKeyFileName, err)
		}
		file = datadir.In(dataDir, serverKeyFileName)
	}
	var key ed25519.PrivateKey
	data, err := file.ReadFile()
	switch {
	case err == nil && strings.TrimSpace(string(data)) != "":
		if key, err = connauth.ParseServerKeySeed(string(data)); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
	case err == nil || errors.Is(err, os.ErrNotExist):
		_, key, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("server key generate: %w", err)
		}
		if err := file.Write([]byte(hex.EncodeToString(key.Seed()) + "\n")); err != nil {
			return nil, fmt.Errorf("server key write: %w", err)
		}
		slog.Info("generated server key", "path", file.String())
	default:
		return nil, fmt.Errorf("server key read: %w", err)
	}
	pubHex := hex.EncodeToString(key.Public().(ed25519.PublicKey))
	if dataDir != "" {
		if err := datadir.In(dataDir, serverKeyFileName+".pub").Write([]byte(pubHex + "\n")); err != nil {
			return nil, fmt.Errorf("server public key write: %w", err)
		}
	}
	slog.Info("server public key", "pubkey", pubHex)
	return key, nil
}

// loadListenTLS turns --tls-cert / --tls-key into the listener's TLS config,
// or nil for plaintext. It runs before the listener starts: the listen call
// runs in a goroutine, so a bad certificate left to ListenAndServeTLS would
// surface only after startup.
func loadListenTLS(certFile, keyFile, wsListen string) (*tls.Config, error) {
	if certFile == "" && keyFile == "" {
		return nil, nil
	}
	if certFile == "" || keyFile == "" {
		return nil, errors.New("--tls-cert and --tls-key must be given together")
	}
	if wsListen == "" {
		return nil, errors.New("--tls-cert/--tls-key need --listen: TLS applies only to the WebSocket listener")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load --tls-cert/--tls-key: %w", err)
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}, nil
}

func main() {
	flag.Parse()
	hostLogReader, closeHostLog, err := hostlog.Setup(*logFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	defer closeHostLog()
	connauth.WebSocketPath = *wsPath
	// Catch SIGTERM in addition to SIGINT so daemon.py's `p.terminate()`
	// (the default Linux down path used by server.sh / server.py) closes
	// active WS connections gracefully instead of being killed by the
	// Go default handler. SIGTERM is a no-op on Windows; daemon.py uses
	// TerminateProcess there, which is unsignalable from user space —
	// the sentinel-file watcher started below covers that gap.
	// The shutdown is TWO steps, and the order is the whole reason this is not
	// signal.NotifyContext any more.
	//
	// Cancelling the root context tears down the WebSocket/UDP endpoint with
	// everything else, so a hold exchange started after the cancel has no
	// sockets left to talk over: measured on a dummy instance, the runner
	// received the request, armed correctly, and its ack reached a server whose
	// transport was already gone ("hold: no ack in time"). The runner then
	// reconnected, was told its report was refused, and killed the child —
	// every downstream piece behaving correctly on a failed exchange.
	//
	// So: run the hold FIRST, with the fleet still connected, and cancel
	// afterwards. holdThenCancel is what both triggers go through.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var holdOnce sync.Once
	holdRef := &atomic.Pointer[server.Server]{}
	// marker is the shutdown sentinel's content, which says WHICH kind of
	// deliberate shutdown this is: empty for the ordinary one (hold, so the
	// next server re-adopts), cli.ShutdownNoHold for a full stop with no
	// successor coming, where asking runners to keep children alive for 90 s
	// buys nothing and leaves live agents behind.
	holdThenCancel := func(marker string) {
		holdOnce.Do(func() {
			srv := holdRef.Load()
			if srv == nil {
				return
			}
			if shutdownwatch.ShutdownRequestsNoHold(marker) {
				// Told to the SERVER rather than acted on here, because this is
				// not the only entry to the hold: serve() runs it as a fallback
				// for a caller that arrives with nothing held (an embedded
				// server, a test). Skipping it in this closure alone would let
				// that fallback hold everything anyway.
				srv.SkipHold()
				slog.Info("shutdown: full stop requested, holding nothing",
					"marker", marker)
				return
			}
			if held := srv.RunHoldSequence(); held > 0 {
				slog.Info("shutdown: tasks held for the next server", "count", held)
			}
		})
		cancel()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		// Read the sentinel HERE too. daemon.py writes it before signalling and
		// on Linux the signal wins that race every time, so a handler that
		// ignored the file would hold for a shutdown that asked not to.
		holdThenCancel(shutdownwatch.ShutdownFileMarker(*shutdownFile))
	}()

	shutdownwatch.WatchShutdownFile(ctx, *shutdownFile, holdThenCancel, 250*time.Millisecond, slog.Default())

	resolvedOperatorPSKVal := *operatorPSK
	if resolvedOperatorPSKVal == "" {
		resolvedOperatorPSKVal = os.Getenv(connauth.OperatorPSKEnv)
	}
	operatorPSKBytes, err := resolveOperatorPSK(resolvedOperatorPSKVal, *operatorPSKFile, *dataDir, *permitNoOperatorPSK)
	if err != nil {
		slog.Error("operator-PSK setup failed", "err", err)
		os.Exit(1)
	}
	runnerKeys, err := loadRunnerKeys(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	actions, err := loadActions(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	oidc, err := loadOIDC(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	schedules, err := loadSchedules(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	issues, err := loadIssues(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	capsRequests, err := loadCapsRequests(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	workspaces, err := loadWorkspaces(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	runnerDials, err := loadRunnerDials(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-server: %v\n", err)
		os.Exit(1)
	}
	serverKey, err := resolveServerKey(strings.TrimSpace(*serverKeyFile), *dataDir)
	if err != nil {
		slog.Error("server key setup failed", "err", err)
		os.Exit(1)
	}
	listenTLS, err := loadListenTLS(strings.TrimSpace(*tlsCert), strings.TrimSpace(*tlsKey), strings.TrimSpace(*listen))
	if err != nil {
		slog.Error("TLS setup failed", "err", err)
		os.Exit(1)
	}
	if *permitNoOperatorPSK && len(operatorPSKBytes) > 0 {
		slog.Warn("--dangerously-permit-no-operator-psk has no effect: an operator PSK was supplied and is enforced")
	}

	nh, nhSource := server.ResolveNotifyHook(*notifyHook, os.Getenv("HARNESS_NOTIFY_HOOK"), *dataDir)
	if nh != "" {
		slog.Info("notify hook configured", "cmd", nh, "source", nhSource)
	}

	// WebUI assets: embedded by default; a non-empty --webui-dir (or
	// HARNESS_WEBUI_DIR) swaps in an on-disk FS so static/* (main.wasm,
	// main.js, css) is read fresh per request — rebuild + browser refresh,
	// no server rebuild. The field is an fs.FS, so the server code is
	// unchanged. Trade-off: this bypasses the integrity/deploy benefit of
	// embedding, so it is a dev-only knob, off by default.
	var webUIFS fs.FS = webui.FS
	resolvedWebUIDir := strings.TrimSpace(*webuiDir)
	if resolvedWebUIDir == "" {
		resolvedWebUIDir = strings.TrimSpace(os.Getenv("HARNESS_WEBUI_DIR"))
	}
	webUINoCache := false
	if resolvedWebUIDir != "" {
		webUIFS = os.DirFS(resolvedWebUIDir)
		webUINoCache = true // hot-reload: defeat browser heuristic caching of js/wasm
		slog.Warn("WebUI hot-reload: serving assets from disk, embedded copy bypassed", "dir", resolvedWebUIDir)
	}

	s := server.New(server.Config{
		Addr:                 strings.TrimSpace(*listen),
		UDPAddr:              strings.TrimSpace(*udpListen),
		VsockPort:            uint32(*vsockListen),
		TLS:                  listenTLS,
		DataDir:              *dataDir,
		TaskRetention:        *taskRetain,
		HoldWindow:           *holdWindow,
		HoldAckTimeout:       *holdAckTimeout,
		Logger:               slog.Default(),
		HostLog:              hostLogReader,
		OperatorPSK:          operatorPSKBytes,
		ServerKey:            serverKey,
		RunnerKeys:           runnerKeys,
		Actions:              actions,
		OIDC:                 oidc,
		Schedules:            schedules,
		Issues:               issues,
		CapsRequests:         capsRequests,
		Workspaces:           workspaces,
		RunnerDials:          runnerDials,
		WebUIFS:              webUIFS,
		WebUINoCache:         webUINoCache,
		DetachRingBufferSize: *ringSize,
		Record: server.RecordSettings{
			Default: *recordDefault, RunMax: *recordRunMax,
			TotalMax: *recordTotalMax, Retention: *recordRetention,
		},
		NotifyHook: nh,
	})
	board := agentboard.New(agentboard.Config{
		RingN:      *agentboardRing,
		TopicTTL:   *agentboardTTL,
		MaxTopics:  *agentboardMaxTopics,
		MaxPayload: *agentboardMaxPayload,
		// Boot epoch: start the publish seq strictly above any prior boot's
		// range so persisted --since-last cursors stay valid across restarts.
		// (wall-clock ms << 20 leaves ~1M headroom per boot before the next
		// boot's epoch; a restart always advances because time advances.)
		SeqSeed: uint64(time.Now().UnixMilli()) << 20,
	})
	defer board.Close()
	// Retained topics (board retain) live under <data-dir>/board. A store that
	// cannot be opened costs retention, not the server: board retain then
	// answers store_error and the log says why.
	if boardStore, err := agentboard.OpenFileStore(filepath.Join(*dataDir, "board"), 2*time.Second); err != nil {
		slog.Error("agentboard store unavailable; board retain is disabled", "err", err)
	} else if err := board.AttachStore(boardStore); err != nil {
		slog.Error("agentboard store unreadable; board retain is disabled", "err", err)
		_ = boardStore.Close()
	} else {
		// Deferred after board.Close so it runs first: the store flushes
		// while the board still holds every retained topic.
		defer boardStore.Close()
	}
	s.SetBoard(board)

	// Publish the server to the shutdown path now that it exists. A signal
	// arriving before this point finds nil and simply cancels, which is the
	// right answer: there is nothing running to hold.
	holdRef.Store(s)

	// Debug: SIGUSR1 (Unix) dumps every connection's trsf internal state.
	installTrsfDump(s)

	// Both rates are set to 1 (record every event) rather than a sampling
	// fraction: this listener only exists when somebody asked for it, and a
	// sampled block profile of a rare-but-long stall reports nothing. The
	// overhead is real and perturbs throughput, so measure the rate you want
	// to quote with the flag OFF and use this to explain it, not to produce it.
	if addr := strings.TrimSpace(*pprofListen); addr != "" {
		runtime.SetBlockProfileRate(1)
		runtime.SetMutexProfileFraction(1)
		go func() {
			slog.Warn("pprof listening — unauthenticated, dev only", "addr", addr)
			if err := http.ListenAndServe(addr, nil); err != nil {
				slog.Error("pprof listener exited", "err", err)
			}
		}()
	}

	if err := s.Run(ctx); err != nil && err != context.Canceled {
		slog.Error("server exited", "err", err)
		os.Exit(1)
	}
}
