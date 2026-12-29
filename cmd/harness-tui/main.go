package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/cliopts"
	"github.com/on-keyday/agent-harness/cli/workspace"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/tui"
)

// The connection flags default to EMPTY rather than to their built-in values.
// A flag.String default is indistinguishable from an operator typing that same
// value, so a baked-in default would always win over the workspace config and
// `--workspace default` could never supply a server-cid. The built-in values
// are applied after resolution instead (see defaultServerCID / defaultWSPath).
const (
	defaultServerCID = "ws:127.0.0.1:8539-*"
	defaultWSPath    = "/ws"
)

var (
	serverCID  = flag.String("server-cid", "", "harness-server address: ws:host:port-id (* for a random id) or a URL ws(s)://host[:port]/path, dialed by name; env HARNESS_SERVER_CID; default "+defaultServerCID+")")
	repoFlag   = flag.String("repo", "", "default repo path for spawns (the one-shot popup and command-line verbs); must match a runner-registered RepoPath verbatim (no client-side normalization, since runner may be on a different OS)")
	wsPath     = flag.String("ws-path", "", "WebSocket URL path (env HARNESS_WS_PATH; default "+defaultWSPath+")")
	configPath = flag.String("config", "", "workspace config file (env HARNESS_CONFIG; default ./.harness/config)")
	wsName     = flag.String("workspace", "", "workspace to apply on start and on every reconnect (see `workspace ls`)")

	login    = flag.String("login", "", "log in as a user through an identity provider first: the server's https address, or - to be asked for an invitation link (see `harness-cli login`); without --server-cid it is also the server connected to")
	credFile = flag.String("credential-file", "", "connect as the user or credential in this file (env HARNESS_CREDENTIAL_FILE)")

	persist       = flag.Bool("persist", true, "auto-reconnect on disconnect (set --no-persist to disable)")
	noPersist     = flag.Bool("no-persist", false, "shortcut for --persist=false")
	reconnectInit = flag.Duration("reconnect-initial", 500*time.Millisecond, "first backoff after disconnect")
	reconnectMax  = flag.Duration("reconnect-max", 30*time.Second, "backoff cap")
	lowBandwidth  = flag.Bool("low-bandwidth", false, "start in low-bandwidth mode: attaches send the current screen without the scrollback (h toggles it)")
)

func main() {
	flag.Parse()

	// A config that does not parse exits HERE, before bubbletea takes the alt
	// screen — anything written after that is painted over.
	wsFile, wsFilePath, err := workspace.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(2)
	}
	var ws *workspace.Workspace
	if *wsName != "" {
		w, ok := wsFile.Workspace(*wsName)
		if !ok {
			fmt.Fprintf(os.Stderr, "config: no workspace named %q in %s\n", *wsName, wsFilePath)
			os.Exit(2)
		}
		if err := workspace.Validate(w); err != nil {
			fmt.Fprintln(os.Stderr, "config:", err)
			os.Exit(2)
		}
		ws = w
	}
	var wsServerCID, wsWSPath, wsRepo string
	if ws != nil {
		wsServerCID, wsWSPath, wsRepo = ws.ServerCID, ws.WSPath, ws.Repo
	}

	connauth.WebSocketPath = cliopts.ResolveStringWith(*wsPath, "HARNESS_WS_PATH", wsWSPath)
	if connauth.WebSocketPath == "" {
		connauth.WebSocketPath = defaultWSPath
	}
	resolvedCID := cliopts.ResolveStringWith(*serverCID, "HARNESS_SERVER_CID", wsServerCID)
	connauth.SetCredentialFile(*credFile)
	if *login != "" {
		if *credFile != "" {
			fmt.Fprintln(os.Stderr, "--login makes a login and --credential-file names one: give one of them")
			os.Exit(2)
		}
		res, err := cli.Login(context.Background(), *login, "", os.Stdin, os.Stdout)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		connauth.SetCredentialFile(res.File)
		if resolvedCID == "" {
			resolvedCID = res.Server
		}
	}
	if resolvedCID == "" {
		resolvedCID = defaultServerCID
	}
	resolvedRepo := cliopts.ResolveStringWith(*repoFlag, "HARNESS_REPO_PATH", wsRepo)

	peerCID, err := cliopts.ResolveServerCID(resolvedCID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "server-cid:", err)
		os.Exit(1)
	}

	// Route slog away from stderr — the bubbletea alt screen shares the
	// terminal, so any direct stderr write scribbles over the TUI.
	// SlogTailHandler buffers records until BindProgram is called, then
	// dispatches each as a LogTailMsg that app.go renders into the cmdresult
	// panel with a dim "[log]" prefix.
	slogHandler := tui.NewSlogTailHandler(slog.LevelInfo)
	slog.SetDefault(slog.New(slogHandler))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	app := tui.New(tui.Config{
		Server:        resolvedCID,
		DefaultRepo:   resolvedRepo,
		WorkspaceFile: wsFile,
		WorkspacePath: wsFilePath,
		WorkspaceName: *wsName,
		ConfigPath:    *configPath,
		LowBandwidth:  *lowBandwidth,
	})
	program := tea.NewProgram(app, tea.WithAltScreen())
	app.BindProgram(program)
	app.BindContext(ctx)
	slogHandler.BindProgram(program)

	// ONE endpoint for the life of the TUI. A *cli.Client cannot survive a
	// reconnect (Dial binds the handshake and the handlers to one conn), so a
	// new Client per attempt is correct — the endpoint under it is the thing
	// that must NOT be rebuilt. See peer.StartEndpointMaintenance.
	endpoint, err := cli.NewProcessEndpoint(peerCID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-tui: %v\n", err)
		os.Exit(1)
	}

	go func() {
		enabled := *persist && !*noPersist
		err := connauth.PersistLoop(ctx,
			func(dialCtx context.Context) (connauth.PersistHandle, error) {
				c, err := cli.DialWith(dialCtx, endpoint, peerCID, protocol.ClientSurface_Tui)
				if err != nil {
					return nil, err
				}
				return cli.NewClientHandle(c), nil
			},
			func(runCtx context.Context, h connauth.PersistHandle) error {
				handle := h.(*cli.ClientHandle)
				program.Send(tui.BindClientMsg{Client: handle.C})
				// No eager snapshot here: the tasks.status subscription's
				// SubscribedMsg triggers it AFTER the join completes, so no
				// event can fall between the snapshot and the subscription.
				go tui.SubscribeTaskStatus(runCtx, handle.C, program)
				go tui.SubscribeRunnerStatus(runCtx, handle.C, program)
				go tui.SubscribeIssueStatus(runCtx, handle.C, program)
				go tui.SubscribeCapsRequestStatus(runCtx, handle.C, program)
				go tui.SubscribeNotifications(runCtx, handle.C, program)
				go tui.SubscribeConnStatus(runCtx, handle.C, program)
				go tui.SubscribeForwardStatus(runCtx, handle.C, program)
				go tui.SubscribeExecStatus(runCtx, handle.C, program)
				<-runCtx.Done()
				return nil
			},
			connauth.PersistConfig{
				Enabled:        enabled,
				InitialBackoff: *reconnectInit,
				MaxBackoff:     *reconnectMax,
				OnState: func(s connauth.PersistState) {
					program.Send(tui.ConnectionMsg{
						Connected:    s.Phase == connauth.PersistPhaseConnected,
						Reconnecting: s.Phase == connauth.PersistPhaseReconnecting,
						Attempt:      s.Attempt,
						NextRetry:    s.NextRetry,
						Err:          s.LastError,
					})
				},
			})
		if err != nil {
			program.Send(tui.ConnectionMsg{Connected: false, Err: err})
		}
	}()

	if _, err := program.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	time.Sleep(50 * time.Millisecond) // brief drain for goroutines
}
