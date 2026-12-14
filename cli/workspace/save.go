package workspace

// Merge returns the workspace a save should write.
//
// `observed` carries what the client could SEE: the connection values, the grid
// selection, and the forwards of the tasks in `observedTasks`. `existing` is
// what the file already holds. The merge exists because a save that simply
// replaced the workspace destroyed two things it had no business touching:
//
//   - **Task blocks it never looked at.** Saving one task wiped every sibling
//     block, so `harness-cli workspace save default --task X` silently deleted
//     the operator's other tasks.
//   - **`resume`, `runner` and `resume-prompt`.** Those are POLICY, not observable state — this
//     spec's own text calls them "the two values an operator is expected to
//     hand-edit afterwards" — and a save reset them to the defaults every time.
//
// What the caller DECIDED is passed in d rather than inferred, because two
// callers decide different things. The picker states, per listed row, whether
// the task stays and what its policy is; the CLI save and `save --all` state
// nothing and only report what is running. So: a Drop block is removed, a
// Policy block takes observed's resume/runner/resume-prompt, an Observed block has its
// `forward` lines replaced by observed's, and every other block keeps its own
// lines and gains observed's forwards it does not already declare (by
// ForwardIdentity). A save with no decisions therefore never removes a
// declared forward — "will this come back" is a property of the file, and a
// forward down at the moment of the save is still wanted. A task appearing
// for the first time takes the values `observed` gives it.
func Merge(existing, observed *Workspace, d MergeDecisions) *Workspace {
	out := &Workspace{Name: observed.Name}
	pick := func(newVal, oldVal string) string {
		if newVal != "" {
			return newVal
		}
		return oldVal
	}
	if existing == nil {
		existing = &Workspace{}
	}
	out.ServerCID = pick(observed.ServerCID, existing.ServerCID)
	out.WSPath = pick(observed.WSPath, existing.WSPath)
	out.Repo = pick(observed.Repo, existing.Repo)
	if observed.GridSet {
		out.Grid, out.GridSet = observed.Grid, true
	} else {
		out.Grid, out.GridSet = existing.Grid, existing.GridSet
	}
	// server-rev is this file's record of the server copy, which no save
	// observes: it is carried, never reset.
	out.ServerRev = existing.ServerRev
	if observed.SSHGatewaySet {
		out.SSHGateway, out.SSHGatewaySet = observed.SSHGateway, true
	} else {
		out.SSHGateway, out.SSHGatewaySet = existing.SSHGateway, existing.SSHGatewaySet
	}

	// Existing blocks first, in file order, so a save never reshuffles the file.
	for _, old := range existing.Tasks {
		if d.Drop[old.ID] {
			continue
		}
		merged := old
		merged.Forwards = append([]string(nil), old.Forwards...)
		seen := observed.TaskByID(old.ID)
		if d.Policy[old.ID] && seen != nil {
			// The picker's row starts from the file's resume-prompt and `p`
			// edits it, so the observed value IS the operator's statement —
			// "" included, which removes the key. A caller that states no
			// Policy (the CLI save, --all) never reaches here, so a
			// hand-written note survives those.
			merged.Resume, merged.Runner, merged.ResumePrompt = seen.Resume, seen.Runner, seen.ResumePrompt
		}
		switch {
		case d.Observed[old.ID]:
			merged.Forwards = nil
			if seen != nil {
				merged.Forwards = seen.Forwards
			}
		case seen != nil:
			for _, v := range seen.Forwards {
				if k, err := ForwardIdentity(v); err == nil && !declaresKey(merged.Forwards, k) {
					merged.Forwards = append(merged.Forwards, v)
				}
			}
		}
		out.Tasks = append(out.Tasks, merged)
	}
	// Then tasks this save saw for the first time.
	for _, t := range observed.Tasks {
		if existing.TaskByID(t.ID) == nil && !d.Drop[t.ID] {
			out.Tasks = append(out.Tasks, t)
		}
	}
	return out
}

// MergeDecisions is what a save's caller stated, keyed by task id. Nil maps
// state nothing.
type MergeDecisions struct {
	Observed map[string]bool // forward lines replaced by observed's
	Drop     map[string]bool // block removed
	Policy   map[string]bool // resume / runner / resume-prompt taken from observed
}
