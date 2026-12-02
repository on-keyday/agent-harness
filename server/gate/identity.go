// Package gate is where the server decides whether a remote peer may do what
// it asks (docs/superpowers/specs/2026-11-29-authz-gate-design.md). It never
// imports package server: a Principal, a Call or any other gate value exists
// only if this package made it, so server code cannot construct its way past a
// check — it has to ask.
package gate

import "github.com/on-keyday/agent-harness/runner/protocol"

type identityKind uint8

const (
	// identityNone is the zero value: a connection whose handshake recorded
	// nothing holds nothing. It used to be encoded as a zero principal, which
	// read as the operator (spec I6, I7).
	identityNone identityKind = iota
	identityOperator
	// identityTask is an agent or credential connection acting as its task.
	identityTask
	// identityRunner is a runner connection that registered as a runner. It
	// holds no client authority; it names the runner whose messages the
	// runner routes check against Facts (spec §5.2, §5.7).
	identityRunner
)

// Identity is who a connection authenticated as. Only the handshake records
// one; which server functions may call the constructors is listed in
// callers.go and enforced by the server's guard test (G3).
type Identity struct {
	kind identityKind
	task protocol.TaskID
	// credKey is the public key a credential connection proved; zero for an
	// agent. The connection holds its task's authority only while the task's
	// stored key is this one (Facts.LiveRecord), so a re-key ends it.
	credKey [32]byte
	runner  protocol.RunnerID
}

// OperatorIdentity is a connection that proved the operator PSK (or a server
// run without one, which the handshake warns about).
func OperatorIdentity() Identity { return Identity{kind: identityOperator} }

// TaskIdentity is a connection acting as task; credKey is the key a credential
// connection proved, zero for an agent. A zero task is no identity.
func TaskIdentity(task protocol.TaskID, credKey [32]byte) Identity {
	if task.Id == ([16]byte{}) {
		return Identity{}
	}
	return Identity{kind: identityTask, task: task, credKey: credKey}
}

// RunnerIdentity is a connection a runner registered on. A zero runner id is
// no identity.
func RunnerIdentity(r protocol.RunnerID) Identity {
	if r.IsZero() {
		return Identity{}
	}
	return Identity{kind: identityRunner, runner: r}
}

// Runner is the runner a runner identity names.
func (i Identity) Runner() (protocol.RunnerID, bool) {
	return i.runner, i.kind == identityRunner
}

// Client reports whether the identity is a client's — the operator or a task
// — the identities that may speak to the server as a client (join a pubsub
// topic). A runner and no identity are not.
func (i Identity) Client() bool { return i.kind == identityOperator || i.kind == identityTask }

// Task is the task the connection acts as: zero for the operator and for no
// identity. Attribution only — it says nothing about what the task holds.
func (i Identity) Task() protocol.TaskID { return i.task }

func (i Identity) IsOperator() bool { return i.kind == identityOperator }
