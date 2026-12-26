package server

import "github.com/on-keyday/agent-harness/runner/protocol"

// storedCaller reads a caller from a record on disk: the task WAL, the issue
// file and the schedule file all keep it as two numbers.
//
// Until 2026-12-26 there was one number, protocol.ClientKind, which said the
// program for the operator (1 cli, 2 tui, 3 webui) and who it was for everyone
// else. Those three are the operator on that surface. No other old number
// changed its meaning, and a caller written since has a kind that is none of
// the three, so the kind alone tells the two forms apart.
func storedCaller(kind, surface uint8) protocol.Caller {
	switch kind {
	case 1:
		return protocol.OperatorOn(protocol.ClientSurface_Cli)
	case 2:
		return protocol.OperatorOn(protocol.ClientSurface_Tui)
	case 3:
		return protocol.OperatorOn(protocol.ClientSurface_Webui)
	}
	return protocol.Caller{Kind: protocol.CallerKind(kind), Surface: protocol.ClientSurface(surface)}
}
