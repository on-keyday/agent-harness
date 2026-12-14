package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// New returns an empty file, for a first `workspace save`.
func New() *File { return &File{} }

// Set replaces the named workspace's lines with a rendering of ws, leaving
// every other line — including comments and whatever spacing the operator
// chose — byte-identical. An unknown name is appended at the end.
//
// Replacing a line SPAN rather than rewriting the whole file is why this format
// is line-oriented: a structured encoder would have to reproduce the operator's
// own text, and would not.
func (f *File) Set(ws *Workspace) {
	block := renderWorkspace(ws)
	old, exists := f.Workspace(ws.Name)
	if !exists {
		if len(f.lines) > 0 && strings.TrimSpace(f.lines[len(f.lines)-1]) != "" {
			f.lines = append(f.lines, "")
		}
		start := len(f.lines)
		f.lines = append(f.lines, block...)
		clone := *ws
		clone.start, clone.end = start, len(f.lines)
		f.ws = append(f.ws, &clone)
		return
	}
	// Rebuild the slice rather than appending into f.lines[:old.start]: that
	// would alias the tail it is about to overwrite.
	delta := len(block) - (old.end - old.start)
	next := make([]string, 0, len(f.lines)+delta)
	next = append(next, f.lines[:old.start]...)
	next = append(next, block...)
	next = append(next, f.lines[old.end:]...)
	f.lines = next

	for _, w := range f.ws {
		if w.start > old.start {
			w.start += delta
			w.end += delta
		}
	}
	clone := *ws
	clone.start, clone.end = old.start, old.start+len(block)
	*old = clone
}

// renderWorkspace emits the block for one workspace: its own keys, then one
// task block per task. A key whose value is empty is omitted — a bare `repo =`
// line would parse back as an explicit empty repo, which is not the same as
// never having written one. `grid` and `ssh-gateway` are the exceptions: for
// both, the empty value is a real instruction — the unnarrowed grid, and the
// gateway's default bind — so their presence bits decide instead of emptiness.
// The workspace-level keys pad to 11 so the `=` column lines up: `ssh-gateway`
// is the longest of them, and a width shorter than the longest key makes that
// key alone stick out in a file the operator reads.
func renderWorkspace(ws *Workspace) []string {
	out := []string{fmt.Sprintf("[workspace %s]", ws.Name)}
	for _, kv := range [][2]string{
		{"server-cid", ws.ServerCID},
		{"ws-path", ws.WSPath},
		{"repo", ws.Repo},
	} {
		if kv[1] != "" {
			out = append(out, fmt.Sprintf("%-11s = %s", kv[0], kv[1]))
		}
	}
	if ws.GridSet {
		out = append(out, strings.TrimRight(fmt.Sprintf("%-11s = %s", "grid", ws.Grid), " "))
	}
	if ws.SSHGatewaySet {
		out = append(out, strings.TrimRight(fmt.Sprintf("%-11s = %s", "ssh-gateway", ws.SSHGateway), " "))
	}
	for _, t := range ws.Tasks {
		resume := t.Resume
		if resume == "" {
			resume = ResumeNo
		}
		runner := t.Runner
		if runner == "" {
			runner = RunnerAssigned
		}
		out = append(out, "",
			fmt.Sprintf("[workspace %s task %s]", ws.Name, t.ID),
			fmt.Sprintf("%-8s = %s", "resume", resume),
			fmt.Sprintf("%-8s = %s", "runner", runner))
		if t.ResumePrompt != "" {
			// Not padded to the 8-wide column: the key is longer than it, and
			// widening the column would rewrite every existing block on a save.
			out = append(out, "resume-prompt = "+t.ResumePrompt)
		}
		for _, fw := range t.Forwards {
			out = append(out, fmt.Sprintf("%-8s = %s", "forward", fw))
		}
	}
	return out
}

// Block renders one workspace exactly as Set would write it, so `workspace
// show` and the file cannot disagree.
func Block(ws *Workspace) []byte {
	return []byte(strings.Join(renderWorkspace(ws), "\n") + "\n")
}

// Save writes the file, creating the parent directory. 0o600: a workspace
// carries a server address and repository paths rather than secrets, but it is
// the operator's own file and there is no reason for it to be group-readable.
func (f *File) Save(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return os.WriteFile(path, f.Render(), 0o600)
}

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
// Policy block takes observed's resume/runner, an Observed block has its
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
		seen := observed.task(old.ID)
		if d.Policy[old.ID] && seen != nil {
			merged.Resume, merged.Runner = seen.Resume, seen.Runner
			// ResumePrompt is deliberately NOT taken: no picker row carries
			// one, so copying it would reset a hand-written note to "" on
			// every picker save — the incident this function exists for.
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
		if existing.task(t.ID) == nil && !d.Drop[t.ID] {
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
	Policy   map[string]bool // resume / runner taken from observed
}

// Remove deletes a workspace's lines from the file, reporting whether it was
// there. Blank lines and comments outside its span are untouched, the same as
// Set — the two are the only writers and share that rule.
//
// It exists because the file was otherwise append-only through the tools: a
// workspace could be created and rewritten but never dropped, so removing one
// meant opening an editor, which is the thing these verbs exist to avoid.
func (f *File) Remove(name string) bool {
	old, ok := f.Workspace(name)
	if !ok {
		return false
	}
	span := old.end - old.start
	next := make([]string, 0, len(f.lines)-span)
	next = append(next, f.lines[:old.start]...)
	next = append(next, f.lines[old.end:]...)
	f.lines = next

	kept := f.ws[:0]
	for _, w := range f.ws {
		if w == old {
			continue
		}
		if w.start > old.start {
			w.start -= span
			w.end -= span
		}
		kept = append(kept, w)
	}
	f.ws = kept
	return true
}
