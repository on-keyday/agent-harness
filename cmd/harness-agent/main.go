//go:build linux

// Command harness-agent is an agent whose model loop runs on the runner's host
// and whose tools run in a sandbox. The runner starts it as an event-stream
// adapter, in the place of harness-stream-adapter:
//
//	harness-agent [--dir D] [--prompt P] [--resume-conversation] [--config FILE] -- <sandbox wrapper> [args...] tool-server
//
// It starts what follows `--`, which runs this same binary inside the container:
//
//	harness-agent tool-server
//
// and speaks the neutral stream protocol (runner/streamagent) on its stdio.
// Design: docs/superpowers/specs/2026-12-24-host-side-agent-loop-design.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/on-keyday/agent-harness/runner/agentloop"
	"github.com/on-keyday/agent-harness/runner/streamagent"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) > 0 && args[0] == "tool-server" {
		// The wrapper hands on every argument it does not know, so a mistyped
		// flag of a task arrives here.
		if len(args) > 1 {
			fmt.Fprintf(os.Stderr, "harness-agent tool-server: unknown argument %q\n", args[1])
			return 2
		}
		if err := agentloop.ServeTools(ctx, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "harness-agent tool-server: %v\n", err)
			return 1
		}
		return 0
	}

	fs := flag.NewFlagSet("harness-agent", flag.ContinueOnError)
	dir := fs.String("dir", "", "the task's worktree: where the sandbox wrapper is started")
	prompt := fs.String("prompt", "", "first user turn; empty waits for one")
	resume := fs.Bool("resume-conversation", false, "go on with the task's newest recorded conversation")
	config := fs.String("config", "", "config file (default ~/.config/harness/harness-agent.json)")
	version := fs.Bool("version", false, "print the adapter protocol version and exit")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: harness-agent [flags] -- <sandbox wrapper> [args...] tool-server\n       harness-agent tool-server\n\n")
		fs.PrintDefaults()
	}
	var argv []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, argv = args[:i], args[i+1:]
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *version {
		fmt.Println(streamagent.ProtocolVersion)
		return 0
	}
	if fs.NArg() > 0 || len(argv) == 0 {
		fs.Usage()
		return 2
	}
	path := *config
	if path == "" {
		var err error
		if path, err = agentloop.DefaultConfigPath(); err != nil {
			fmt.Fprintf(os.Stderr, "harness-agent: %v\n", err)
			return 1
		}
	}
	code, err := agentloop.Run(ctx, agentloop.Opts{
		Argv: argv, Dir: *dir, Prompt: *prompt, ResumeConversation: *resume,
		ConfigPath: path, TaskID: os.Getenv("HARNESS_TASK_ID"),
		Out: os.Stdout, In: os.Stdin, ErrOut: os.Stderr,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "harness-agent: %v\n", err)
	}
	return code
}
