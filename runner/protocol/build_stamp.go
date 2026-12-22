package protocol

import "github.com/on-keyday/agent-harness/buildinfo"

// BuildFromStamp / OrderFromStamp are what a process reports for its own
// stamp: the one mapping, so a runner's hello and the server's own row cannot
// differ in what an absent revision or an absent order means.

// BuildFromStamp is the stamp's RunnerBuild. A revision longer than the u8
// length (never, for a git hash) is cut rather than failing the message.
func BuildFromStamp(s buildinfo.Stamp) RunnerBuild {
	var b RunnerBuild
	rev := s.Revision
	if len(rev) > 255 {
		rev = rev[:255]
	}
	b.SetRevision([]byte(rev))
	b.SetDirty(s.Modified)
	return b
}

// OrderFromStamp is the stamp's BuildOrder: stamped only when the stamp has an
// order, and the zero value (stamped 0) otherwise. Nothing here derives one.
func OrderFromStamp(s buildinfo.Stamp) BuildOrder {
	var o BuildOrder
	if s.Order == nil {
		return o
	}
	o.SetStamped(true)
	o.SetOnTrunk(s.Order.OnTrunk)
	o.CommitCount = s.Order.CommitCount
	if t := s.CommitUnix(); t > 0 {
		o.CommitTime = uint64(t)
	}
	return o
}
