package agentboard

import "github.com/on-keyday/agent-harness/runner/protocol"

// allowReach is a reach source that opens every topic a bit can open: every
// task holds every bit with a global board_peer scope. A test of the board's
// mechanics (rings, delivery, marks) installs it, since a board with no reach
// source allows nothing (authz gate spec B4). A tree topic still needs its
// lineage: no bit opens one for publishing (reach spec D7).
type allowReach struct{}

func (allowReach) CapsOf(protocol.TaskID) (protocol.Capability, bool) {
	return protocol.Capability_All, true
}
func (allowReach) CreatorOf(protocol.TaskID) (protocol.TaskID, bool) {
	return protocol.TaskID{}, false
}
func (allowReach) HasChild(protocol.TaskID, string) bool   { return false }
func (allowReach) PeerCovers(protocol.TaskID, string) bool { return true }
func (allowReach) PeerGlobal(protocol.TaskID) bool         { return true }
func (allowReach) Len() int                                { return 0 }
func (allowReach) Lapsed(protocol.TaskID) bool             { return false }

// newOpenBoard is New with allowReach installed.
func newOpenBoard(cfg Config) *Board {
	b := New(cfg)
	b.SetReach(allowReach{})
	return b
}
