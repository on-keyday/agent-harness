package cliopts

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// ServerURLs is where this process registers the server URLs it was given, and
// what every client endpoint it builds dials a named address through
// (connauth.BuildClientEndpoint). One table for the process, so a ConnectionID
// stays the only thing the dialing functions pass around. A server's own dial
// records have a table of their own.
var ServerURLs = transport.NewWebSocketTargets()

// IsServerURL reports whether a server address is a ws:// or wss:// URL rather
// than a transport:host:port-id.
func IsServerURL(raw string) bool { return strings.Contains(raw, "://") }

// ResolveURL registers a ws(s):// URL in targets, the table of the endpoint
// that will dial it, and returns the named ConnectionID that stands for it.
// Nothing is looked up: the dial sends the host name as written.
func ResolveURL(raw string, targets *transport.WebSocketTargets) (objproto.ConnectionID, error) {
	t, err := transport.ParseWebSocketTarget(raw)
	if err != nil {
		return objproto.ConnectionID{}, err
	}
	return objproto.NewRandomConnectionID(t.Transport(), targets.Register(t))
}

// ResolveServerCID returns the ConnectionID from the flag value or HARNESS_SERVER_CID env.
// Flag wins over env. Returns error if both are empty. The text is a
// transport:host:port-id, whose host is resolved to an IP here, or a URL
// (ws(s)://host[:port]/path), whose host and path the dial sends as written:
// the form for a server behind a front that routes by name.
func ResolveServerCID(flagVal string) (objproto.ConnectionID, error) {
	raw := flagVal
	if raw == "" {
		raw = os.Getenv("HARNESS_SERVER_CID")
	}
	if raw == "" {
		return objproto.ConnectionID{}, errors.New("--server-cid required (or set HARNESS_SERVER_CID)")
	}
	if IsServerURL(raw) {
		return ResolveURL(raw, ServerURLs)
	}
	cid, err := objproto.ParseConnectionID(raw, objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
	if err != nil {
		return objproto.ConnectionID{}, err
	}
	if err := RefuseNamedCID(raw, cid); err != nil {
		return objproto.ConnectionID{}, err
	}
	return cid, nil
}

// RefuseNamedCID refuses a named address (cid=ws(s):@<hex>-<id>, a runner a
// dial record's URL reached) wherever an address to dial is read from text.
// It is a key into the table of the one server that registered the URL, so it
// dials only there, and only until that server restarts. nil for any other cid.
func RefuseNamedCID(text string, cid objproto.ConnectionID) error {
	if !cid.IsNamed() {
		return nil
	}
	return fmt.Errorf("%q is a named address, a key into one server's table and not something to dial; use the ws(s):// URL it stands for (ls prints it as target=)", text)
}

// ResolveAuthTicket reads HARNESS_AUTH_TICKET only (no flag fallback).
// Returns error if env is unset or not 32 hex chars (16 bytes).
func ResolveAuthTicket() ([16]byte, error) {
	var t [16]byte
	raw := os.Getenv("HARNESS_AUTH_TICKET")
	if raw == "" {
		return t, errors.New("HARNESS_AUTH_TICKET env required (no flag accepted)")
	}
	b, err := hex.DecodeString(raw)
	if err != nil {
		return t, fmt.Errorf("HARNESS_AUTH_TICKET: %w", err)
	}
	if len(b) != 16 {
		return t, fmt.Errorf("HARNESS_AUTH_TICKET: expected 16 bytes, got %d", len(b))
	}
	copy(t[:], b)
	return t, nil
}

// ResolveTaskID reads from flag or HARNESS_TASK_ID env (32 hex chars = 16 bytes).
func ResolveTaskID(flagVal string) (protocol.TaskID, error) {
	var t protocol.TaskID
	raw := flagVal
	if raw == "" {
		raw = os.Getenv("HARNESS_TASK_ID")
	}
	if raw == "" {
		return t, errors.New("--task-id required (or set HARNESS_TASK_ID)")
	}
	b, err := hex.DecodeString(raw)
	if err != nil {
		return t, fmt.Errorf("task-id: %w", err)
	}
	if len(b) != 16 {
		return t, fmt.Errorf("task-id: expected 16 bytes, got %d", len(b))
	}
	copy(t.Id[:], b)
	return t, nil
}

// ResolveRunnerID parses the runner IDENTITY from flag or HARNESS_RUNNER_ID:
// 32 hex characters naming a runner process. It used to parse a ConnectionID,
// because the identity WAS one — the runner had to convert its canonical id to
// an address just to put it in the env var, and this end parsed it back. Both
// halves of that laundering are gone.
func ResolveRunnerID(flagVal string) (protocol.RunnerID, error) {
	raw := flagVal
	if raw == "" {
		raw = os.Getenv("HARNESS_RUNNER_ID")
	}
	if raw == "" {
		return protocol.RunnerID{}, errors.New("--runner-id required (or set HARNESS_RUNNER_ID)")
	}
	rid, err := protocol.RunnerIDFromHex(raw)
	if err != nil {
		return protocol.RunnerID{}, fmt.Errorf("runner-id: %w", err)
	}
	return rid, nil
}

// ResolveString returns flagVal if non-empty, otherwise the value of envName.
func ResolveString(flagVal, envName string) string {
	if flagVal != "" {
		return flagVal
	}
	return os.Getenv(envName)
}

// ResolveStringWith is ResolveString with a third tier: a value from the
// workspace config, consulted only when neither the flag nor the environment
// supplied one.
//
// It takes the VALUE rather than the config file so this package does not
// import cli/workspace: the resolution order lives here, the file format lives
// there.
func ResolveStringWith(flagVal, envName, fileVal string) string {
	if v := ResolveString(flagVal, envName); v != "" {
		return v
	}
	return fileVal
}
