package protocol

// Editing a runner's roots file from a client
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md §5):
// the bounds that keep a request and its answer in one control datagram each
// (1170 B; TestRootsEditMessagesFitOneDatagram pins the worst cases).
const (
	// MaxRootsEditPathLen bounds the path a request names, in bytes. A longer
	// one is refused, never cut.
	MaxRootsEditPathLen = 1000
	// MaxRootsEditMessageLen bounds the reason in an answer, which carries no
	// path of its own beside it.
	MaxRootsEditMessageLen = 700
)
