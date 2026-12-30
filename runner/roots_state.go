package runner

import "sync/atomic"

// RootsState is the runner's current roots and max_tasks, one for the
// process: every connection's Session and hello read it, and a reread of the
// roots file swaps it whole (roots-reload spec §5.2). A Session is per
// connection, so a value copied into one would go stale at the next reread.
type RootsState struct {
	cur     atomic.Pointer[RootsConfig]
	flagMax int // --max-tasks: max_tasks when the file has none (R5)
	// onDataRoutes, when set, is told after a Store that changed DataRoutes:
	// the newest connection's Session ends the forwards the new setting
	// refuses.
	onDataRoutes atomic.Pointer[func()]
}

// NewRootsState holds c; maxTasksFlag is --max-tasks.
func NewRootsState(c RootsConfig, maxTasksFlag int) *RootsState {
	s := &RootsState{flagMax: maxTasksFlag}
	s.Store(c)
	return s
}

// Load is the current configuration, MaxTasks the effective value (the
// file's, else the flag's, at least 1).
func (s *RootsState) Load() RootsConfig {
	c := *s.cur.Load()
	c.MaxTasks = EffectiveMaxTasks(c, s.flagMax)
	if c.MaxTasks < 1 {
		c.MaxTasks = 1
	}
	return c
}

// Store replaces the configuration (MaxTasks 0 = the file has none).
func (s *RootsState) Store(c RootsConfig) {
	c.Roots = append([]Root(nil), c.Roots...)
	old := s.cur.Swap(&c)
	if f := s.onDataRoutes.Load(); f != nil && old != nil && old.DataRoutes != c.DataRoutes {
		(*f)()
	}
}
