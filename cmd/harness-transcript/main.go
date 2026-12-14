// Command harness-transcript reads the transcripts coding agents keep on this
// host, for agent-runner's `transcript ls/get` (pillar B).
//
// agent-runner starts it once per request and relays its answer. What each
// agent stores, where and in which format stops at this binary: replacing it
// changes a store for the next request, with no runner restart.
//
//	harness-transcript < request
//
//	stdin   one request, one JSON line (runner/transcriptproto)
//	stdout  one response, one JSON line; after a get answered ok,
//	        exactly the announced number of bytes
//	stderr  diagnostics for a human running it by hand
//
// The stores resolve through this process's environment, which agent-runner
// passes on unchanged: it is the environment the agents themselves run in
// (B-D5).
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/on-keyday/agent-harness/runner/transcript"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

func main() {
	fs := flag.NewFlagSet("harness-transcript", flag.ContinueOnError)
	version := fs.Bool("version", false, "print the helper protocol version and exit")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s < request\n\n", fs.Name())
		fs.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nSpeaks transcript helper protocol v%d on stdio. Store kinds: %v\n",
			transcriptproto.Version, transcript.Kinds)
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}
	if *version {
		fmt.Println(transcriptproto.Version)
		return
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "harness-transcript: unexpected argument %q; the request is read from stdin\n", fs.Arg(0))
		os.Exit(2)
	}
	if err := transcript.Serve(os.Stdin, os.Stdout, os.Getenv); err != nil {
		// The answer's line may already be out: the runner sees a short body
		// and fails the transfer. This is for a human running it by hand.
		fmt.Fprintf(os.Stderr, "harness-transcript: %v\n", err)
		os.Exit(1)
	}
}
