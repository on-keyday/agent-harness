package protocol

import "strings"

// ConnRoleForCaller is what a connection's ROLE is, given who its handshake
// said it is.
//
// One mapping, because two parties derive it and they must agree about the
// same connection: the server stamps it onto every conn row, and a client
// stamps it onto the row it reports about ITSELF when asked for its transport
// state. That second one hard-coded Cli, so a TUI asking about its own
// connection was listed as `tui` by the server and `cli` by itself — the same
// connection, two answers, which is the whole failure a shared mapping removes.
//
// Unspecified means the handshake has not completed; the caller decides
// whether that is "not yet identified" or an error.
func ConnRoleForCaller(c Caller) ConnRole {
	switch c.Kind {
	case CallerKind_Agent:
		return ConnRole_Agent
	case CallerKind_Credential:
		return ConnRole_Credential
	case CallerKind_Operator:
		switch c.Surface {
		case ClientSurface_Tui:
			return ConnRole_Tui
		case ClientSurface_Webui:
			return ConnRole_Webui
		default:
			// An operator whose program names itself nothing this build knows
			// is still an identified operator, and the role has no name for
			// that; ConnInfo.surface carries what it said.
			return ConnRole_Cli
		}
	default:
		// Unspecified (the handshake has not completed), and schedule and
		// issue, which never are connections.
		return ConnRole_Unspecified
	}
}

// RoleLabel is the row's role for a person: the role, and for an agent or a
// credential the program it runs too (`credential/webui`), which the role
// alone does not say.
func (ci *ConnInfo) RoleLabel() string {
	switch ci.Role {
	case ConnRole_Agent:
		return Caller{Kind: CallerKind_Agent, Surface: ci.Surface}.Label()
	case ConnRole_Credential:
		return Caller{Kind: CallerKind_Credential, Surface: ci.Surface}.Label()
	}
	return ci.Role.Word()
}

// Word is r in lower case, unspecified included.
func (r ConnRole) Word() string { return strings.ToLower(r.String()) }
