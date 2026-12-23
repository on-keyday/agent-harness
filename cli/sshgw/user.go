//go:build !js

// Package sshgw serves SSH connections that land in harness interactive
// sessions, so an ordinary `ssh` client — an ~/.ssh/config alias, tmux, mosh,
// a script — can reach a task without a harness binary on that host.
//
// The listener runs inside an ordinary harness client (the `harness-cli
// ssh-gateway` verb, or the TUI): the server gains no second authentication
// surface, and this speaks only the existing AttachSession RPC.
//
// Design: docs/superpowers/specs/2026-08-25-ssh-gateway-design.md
package sshgw

import (
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

const taskIDHexLen = 32

// UserOpts is everything an ssh user name asks for beyond naming the task.
type UserOpts struct {
	// Mode is how a SHELL session attaches. Ignored by every channel that
	// does not attach — an exec and a forward both reach the task without
	// taking a seat.
	Mode protocol.AttachMode

	// SshdParent runs an exec's shell line under a process named sshd, for a
	// client that checks its own ancestry by process name. Windows runners
	// only; elsewhere the runner refuses the exec rather than running it
	// without the property.
	SshdParent bool

	// ForwardHost makes every forward of the connection (`ssh -L`, `ssh -W`)
	// connect from the runner's host instead of from where the task's agent
	// runs; the two differ on a sandboxed task. Ignored by a shell and an exec.
	ForwardHost bool
}

// ParseUserName maps an ssh user name to the task it names and what the
// connection is asking for:
//
//	<32-hex>                      cowrite — types, takes no seat
//	<32-hex>.control              control — takes the seat, owns the PTY size
//	<32-hex>.view                 view    — reads only
//	<32-hex>.sshd-parent          execs run under a parent process named sshd
//	<32-hex>.forward-host         ssh -L / -W connect from the runner's host
//
// The bare form is cowrite on purpose. A control attach is a takeover
// server-side (SessionMux.Attach closes the previous controller's stream), so a
// bare `ssh <id>@host` would silently detach whatever the operator had attached
// in the TUI. Arriving somewhere should not evict you from it; the takeover
// stays available, spelled out.
//
// There is no `.cowrite` spelling: the bare form already is one, and a second
// spelling of the same thing would show up as two different names in anything
// that logs this gateway.
//
// The suffix is a comma-separated LIST, and it carries two kinds of thing: at
// most one attach mode, plus any number of exec and forward options. That mixing is
// deliberate and worth the note, because this file used to say the suffix
// selects an attach mode and nothing else.
//
// D3 and D11 (both operator decisions) fix that the user name selects the task
// and that bare/.control/.view are the attach forms. Neither says the suffix
// may carry nothing else. What argued against it was tcpip.go's note that
// treating `.view` as read-only for a forward "would advertise an authority
// boundary the gateway does not have" — and that is an argument about
// PERMISSIONS, which none of these options is. sshd-parent changes how a
// command runs. forward-host asks for another place, and the server decides
// whether the gateway's own credentials may have it, as for any client.
//
// A flat list rather than a second axis because the two kinds never collide in
// practice: an attach mode governs a shell channel, and these options govern
// exec and forward channels, which never attach. `.control,sshd-parent` is accepted anyway — a
// connection may open both kinds of channel, and refusing the combination
// would be a constraint invented here rather than one anything needs.
//
// Where it is meant to be typed is an ~/.ssh/config `User` line, which is the
// only thing that reaches this gateway from a client that builds its own ssh
// invocation.
func ParseUserName(name string) (string, UserOpts, error) {
	// The dotted spellings appear LITERALLY, not just as [.<opt>] in the
	// grammar: what an operator has to produce is `<id>.control@host`, and a
	// bare list of opts beside an abstract grammar leaves them assembling it.
	// The integration test asserts `.control` and `.view` are in here for that
	// reason, and it had been failing since the list was reworded — on main as
	// well as here, which is how a message nobody reads until it fires drifts.
	const forms = "use <32-hex-task-id>[.<opt>[,<opt>...]]@host — e.g. <id>.control@host, or <id>.view,sshd-parent@host; opt is control | view | sshd-parent | forward-host (lowercase hex; no suffix means cowrite)"
	id, suffix, hasSuffix := strings.Cut(name, ".")
	if !isTaskIDHex(id) {
		return "", UserOpts{}, fmt.Errorf("ssh user name %q is not a task id: %s", name, forms)
	}
	opts := UserOpts{Mode: protocol.AttachMode_Cowrite}
	if !hasSuffix {
		return id, opts, nil
	}
	modeSeen := false
	for _, tok := range strings.Split(suffix, ",") {
		switch tok {
		case "control", "view":
			// One attach mode, because two would have to be resolved by a
			// precedence rule nobody typed and the loser would be silent.
			if modeSeen {
				return "", UserOpts{}, fmt.Errorf("ssh user name %q names more than one attach mode: %s", name, forms)
			}
			modeSeen = true
			if tok == "control" {
				opts.Mode = protocol.AttachMode_Control
			} else {
				opts.Mode = protocol.AttachMode_View
			}
		case "sshd-parent":
			opts.SshdParent = true
		case "forward-host":
			opts.ForwardHost = true
		default:
			return "", UserOpts{}, fmt.Errorf("ssh user name %q: unknown option %q: %s", name, tok, forms)
		}
	}
	return id, opts, nil
}

// isTaskIDHex reports whether s is exactly 32 LOWERCASE hex characters.
//
// Lowercase-only rather than case-insensitive: every surface in this system
// prints ids lowercase, so an uppercase name is a typo rather than a request,
// and accepting both would let one session appear under two names.
func isTaskIDHex(s string) bool {
	if len(s) != taskIDHexLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
