package workspace

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/on-keyday/agent-harness/cli"
)

// ForwardDir distinguishes the two forward flags a workspace may carry. -W is
// deliberately absent: it splices one process's stdin/stdout and has no meaning
// in a file that describes long-lived listeners.
//
// NOTE this is not tui.ForwardDirection. The two enums name the same two
// directions in different packages; do not mix them.
type ForwardDir int

const (
	ForwardLocal ForwardDir = iota
	ForwardRemote
)

// SplitForwardHost takes the optional trailing `--host` off the spec part of a
// `forward` value.
func SplitForwardHost(spec string) (string, bool) {
	rest, ok := strings.CutSuffix(strings.TrimSpace(spec), cli.ForwardHostSuffix)
	return strings.TrimSpace(rest), ok
}

// ParseForwardValue splits a `forward` value into its flag and its spec, and
// hands the spec to the same parser `harness-cli forward` uses.
func ParseForwardValue(value string) (ForwardDir, cli.ForwardSpec, cli.RemoteForwardSpec, error) {
	flag, rest, ok := strings.Cut(strings.TrimSpace(value), " ")
	rest, host := SplitForwardHost(rest)
	if !ok || rest == "" {
		// This message restates a grammar this package does not own — see the
		// header comment: the VALUE grammars belong to cli's parsers. It is here
		// only because the failure above happens before a spec is even handed to
		// one, so no parser is in a position to answer. Anything the parsers
		// accept must therefore be echoed here too, which is why the optional
		// /tcp and /udp suffix appears below.
		return 0, cli.ForwardSpec{}, cli.RemoteForwardSpec{},
			fmt.Errorf("forward = %q: want `-L port` / `-L [bind:]localport:remotehost:remoteport`, "+
				"or `-R port` / `-R [bind:]runnerport:dialhost:dialport`, "+
				"each optionally suffixed `/tcp` (the default) or `/udp`, "+
				"then optionally `--host` (the runner's host, not where the task's agent runs)", value)
	}
	switch flag {
	case "-L":
		sp, err := cli.ParseForwardSpec(rest)
		sp.Host = host
		return ForwardLocal, sp, cli.RemoteForwardSpec{}, err
	case "-R":
		sp, err := cli.ParseRemoteForwardSpec(rest)
		sp.Host = host
		return ForwardRemote, cli.ForwardSpec{}, sp, err
	}
	return 0, cli.ForwardSpec{}, cli.RemoteForwardSpec{},
		fmt.Errorf("forward = %q: only -L and -R are accepted here", value)
}

// Validate checks every value this workspace carries against the parser that
// owns its grammar. Callers run it once after Parse; an apply then works from
// values already known to be well formed. A function rather than a method:
// Workspace is wsconfig's type, and this check needs package cli, which
// wsconfig may not import (the server builds it).
func Validate(w *Workspace) error {
	if w.GridSet {
		args, err := w.GridArgs()
		if err != nil {
			return fmt.Errorf("workspace %s: grid: %w", w.Name, err)
		}
		if _, _, _, err := cli.ParseGridArgs(args); err != nil {
			return fmt.Errorf("workspace %s: %w", w.Name, err)
		}
	}
	if w.SSHGatewaySet && strings.TrimSpace(w.SSHGateway) != "" {
		// net.SplitHostPort, not cli/sshgw's own refusals: sshgw is
		// //go:build !js and this package compiles for js/wasm, so importing it
		// would break that build. What a config can check is that the address is
		// WELL FORMED; the loopback / authorized-keys rule is a runtime refusal
		// in sshgw.Run and belongs there, where it can see the flags too.
		host, port, err := net.SplitHostPort(strings.TrimSpace(w.SSHGateway))
		if err != nil {
			return fmt.Errorf("workspace %s: ssh-gateway = %q: want host:port (%w)", w.Name, w.SSHGateway, err)
		}
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return fmt.Errorf("workspace %s: ssh-gateway = %q: %q is not a port number", w.Name, w.SSHGateway, port)
		}
		_ = host // an empty host is legal — it binds every interface
	}
	for _, t := range w.Tasks {
		if t.ResumePrompt != "" {
			if err := ValidateResumePrompt(t.ResumePrompt); err != nil {
				return fmt.Errorf("workspace %s task %s: %w", w.Name, t.ID[:8], err)
			}
		}
		for _, fw := range t.Forwards {
			if _, _, _, err := ParseForwardValue(fw); err != nil {
				return fmt.Errorf("workspace %s task %s: %w", w.Name, t.ID[:8], err)
			}
		}
	}
	return nil
}
