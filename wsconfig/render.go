package wsconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/on-keyday/agent-harness/runner/protocol"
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
	f.replace(old, ws, block)
}

// replace puts block, the rendering of ws, where old's span was, and makes old
// describe ws. Set and Rename share it.
func (f *File) replace(old, ws *Workspace, block []string) {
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
	if ws.ServerRev != 0 {
		out = append(out, fmt.Sprintf("%-11s = %d", "server-rev", ws.ServerRev))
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

// Rename gives the workspace `from` the name `to`: its header and every task
// block's header follow, because the name is written in each of them. The
// span is re-rendered, so — as with every write through Set — a comment inside
// it is lost. server-rev is dropped: it was the revision of the server copy
// named `from`, and a workspace named `to` has never been pushed under that
// name (spec 2026-12-14-workspace-server-copy, W6).
func (f *File) Rename(from, to string) error {
	if err := ValidateName(to); err != nil {
		return err
	}
	old, ok := f.Workspace(from)
	if !ok {
		return fmt.Errorf("no workspace named %q", from)
	}
	if _, taken := f.Workspace(to); taken {
		return fmt.Errorf("a workspace named %q already exists", to)
	}
	renamed := WithName(old, to)
	renamed.ServerRev = 0
	f.replace(old, renamed, renderWorkspace(renamed))
	return nil
}

// NameMax is the longest workspace name the server keeps (W9).
const NameMax = protocol.WorkspaceNameMax

// ValidateName is the grammar of a workspace name: a header token — one word,
// no whitespace, no control character, no bracket — of at most NameMax bytes.
// Parse accepts any whitespace-free token in a header; this is the stricter
// rule a name must meet to be stored on the server or given by rename, so a
// name that leaves this file can always be written back into one.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("a workspace name is required")
	}
	if len(name) > NameMax {
		return fmt.Errorf("workspace name is %d bytes (at most %d)", len(name), NameMax)
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '[' || r == ']' {
			return fmt.Errorf("workspace name %q: no whitespace, control character or bracket", name)
		}
	}
	return nil
}

// TextMax is the largest workspace text the server keeps (W9).
const TextMax = protocol.WorkspaceTextMax

// ParseStored checks a workspace text as the server stores it: it parses, it
// holds exactly one workspace, that workspace is called `name`, and it carries
// no server-rev — that key is one client's bookkeeping about the server copy,
// and a copy that held one would hand that client's number to every other
// client that pulls it.
//
// The value grammars (forward specs, the grid, the ssh-gateway address) are
// NOT checked here: they belong to package cli, which the server may not
// build. The pushing and the pulling client both run workspace.Validate.
func ParseStored(name, text string) (*Workspace, error) {
	if len(text) > TextMax {
		return nil, fmt.Errorf("workspace text is %d bytes (at most %d)", len(text), TextMax)
	}
	f, err := Parse(strings.NewReader(text))
	if err != nil {
		return nil, err
	}
	if len(f.ws) != 1 {
		return nil, fmt.Errorf("the text holds %d workspaces (want exactly one)", len(f.ws))
	}
	ws := f.ws[0]
	if ws.Name != name {
		return nil, fmt.Errorf("the text is workspace %q, not %q", ws.Name, name)
	}
	if ws.ServerRev != 0 {
		return nil, fmt.Errorf("the text carries server-rev, which is a client's own record and is never stored")
	}
	return ws, nil
}

// WithName returns a copy of ws renamed to `name`; rendering it writes the new
// name into every header.
func WithName(ws *Workspace, name string) *Workspace {
	c := *ws
	c.Tasks = append([]Task(nil), ws.Tasks...)
	c.Name = name
	return &c
}
