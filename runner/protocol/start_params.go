package protocol

// Writers for GrantBlock and RunOptions, the two blocks the requests that
// start a task or write an authority share
// (docs/superpowers/specs/2026-12-30-shared-start-parameters-design.md). Each
// sets a part's presence bit together with its value: a bit set without its
// value does not encode.

// PutCaps names the capability mask.
func (g *GrantBlock) PutCaps(c Capability) {
	g.SetCapsPresent(true)
	g.SetCaps(c)
}

// PutScope names the scope half: the scope and its overrides are one part.
func (g *GrantBlock) PutScope(s TaskScope, overrides []ScopeOverride) {
	g.SetScopePresent(true)
	g.SetScope(s)
	g.SetOverrides(overrides)
}

// PutDelegateCaps names the delegation bound's mask.
func (g *GrantBlock) PutDelegateCaps(c Capability) {
	g.SetDelegateCapsPresent(true)
	g.SetDelegateCaps(c)
}

// PutDelegateScope names the delegation bound's scope.
func (g *GrantBlock) PutDelegateScope(s TaskScope) {
	g.SetDelegateScopePresent(true)
	g.SetDelegateScope(s)
}

// PutSpawnDepth names the depth limit.
func (g *GrantBlock) PutSpawnDepth(l SpawnLimit) {
	g.SetSpawnDepthPresent(true)
	g.SetSpawnDepth(l)
}

// PutMaxDescendants names the descendant limit.
func (g *GrantBlock) PutMaxDescendants(l SpawnLimit) {
	g.SetMaxDescendantsPresent(true)
	g.SetMaxDescendants(l)
}

// PutConditionsStream names the stream that carries the GrantConditions body;
// id 0 is no stream and names nothing.
func (g *GrantBlock) PutConditionsStream(id uint64) {
	if id == 0 {
		return
	}
	g.SetConditionsStreamPresent(true)
	g.SetGrantConditionsStreamId(id)
}

// PutKind names the task kind.
func (r *RunOptions) PutKind(k TaskKind) {
	r.SetKindPresent(true)
	r.SetKind(k)
}

// PutSize names the initial terminal size, one part.
func (r *RunOptions) PutSize(rows, cols uint16) {
	r.SetSizePresent(true)
	r.SetInitialRows(rows)
	r.SetInitialCols(cols)
}

// PutRecord names whether the run is recorded.
func (r *RunOptions) PutRecord(on bool) {
	r.SetRecordSet(true)
	r.SetRecord(on)
}

// PutPty names whether the child gets a PTY.
func (r *RunOptions) PutPty(on bool) {
	r.SetPtySet(true)
	r.SetPty(on)
}

// PutLayout names the layout block, whose own set bits say which half it names.
func (r *RunOptions) PutLayout(l OpenLayout) {
	r.SetLayoutPresent(true)
	r.SetLayout(l)
}

// PutDeadlineMs names the run's deadline.
func (r *RunOptions) PutDeadlineMs(ms uint64) {
	r.SetDeadlinePresent(true)
	r.SetDeadlineMs(ms)
}

// PutQuietMs names the quiet end condition.
func (r *RunOptions) PutQuietMs(ms uint64) {
	r.SetQuietPresent(true)
	r.SetQuietMs(ms)
}

// PutBlockedMs names the blocked end condition.
func (r *RunOptions) PutBlockedMs(ms uint64) {
	r.SetBlockedPresent(true)
	r.SetBlockedMs(ms)
}

// PutQueueTimeoutMs names how long the run may wait for a slot.
func (r *RunOptions) PutQueueTimeoutMs(ms uint64) {
	r.SetQueueTimeoutPresent(true)
	r.SetQueueTimeoutMs(ms)
}

// PutTurnEnd names the turn-end signal.
func (r *RunOptions) PutTurnEnd(s TurnEndSignal) {
	r.SetTurnEndPresent(true)
	r.SetTurnEnd(s)
}

// ConditionsNamed reports whether any end condition of the run is named.
func (r *RunOptions) ConditionsNamed() bool {
	return r.DeadlinePresent() || r.QuietPresent() || r.BlockedPresent() || r.QueueTimeoutPresent() || r.TurnEndPresent()
}

// Named reports whether any part of the authority is named.
func (g *GrantBlock) Named() bool {
	return g.CapsPresent() || g.ScopePresent() || g.DelegateCapsPresent() || g.DelegateScopePresent() ||
		g.SpawnDepthPresent() || g.MaxDescendantsPresent() || g.ConditionsStreamPresent()
}

// Named reports whether any part of the run is named.
func (r *RunOptions) Named() bool {
	return r.KindPresent() || r.SizePresent() || r.RecordSet() || r.PtySet() || r.LayoutPresent() || r.ConditionsNamed()
}
