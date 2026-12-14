package protocol

// A server-kept workspace copy's limits
// (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md, W9). The
// client checks them before sending and the server again; past any, the
// request is refused, never cut. wsconfig.NameMax / TextMax are these.
const (
	WorkspaceNameMax   = 64       // bytes; the wire length is u8
	WorkspaceTextMax   = 64 << 10 // bytes; the wire length is u32
	WorkspaceCopiesMax = 256
)
