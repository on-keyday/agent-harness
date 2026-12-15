// Package wsconfig is the grammar of .harness/config: named client-side
// workspaces describing which task to bring back, which forwards to establish
// and which grid to open when a client starts, reconnects, or is asked to
// re-apply. It parses the file and renders it back, and nothing else.
//
// It is its own package, outside cli/, because the SERVER parses it too: a
// workspace pushed to the server is checked with Parse before it is stored
// (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md, W7), and
// the daemons may not build package cli (connauth's
// TestDaemonsDoNotBuildPackageCli). The value grammars inside the file are
// cli's: cli/workspace hands a forward value to cli.ParseForwardSpec /
// cli.ParseRemoteForwardSpec and a grid value to cli.ParseGridArgs
// (workspace.Validate), so the config can never accept a spelling the command
// line rejects. cli/workspace re-exports this package's types.
package wsconfig

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/shlex"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Resume says what an apply does with a task found in a terminal state.
type Resume string

const (
	ResumeNo       Resume = "no"       // leave it alone (default)
	ResumeContinue Resume = "continue" // resume keeping the agent's conversation (r/u)
	ResumeFresh    Resume = "fresh"    // resume without it (R/U)
)

// Runner says which runner may take a resumed task.
type Runner string

const (
	RunnerAssigned Runner = "assigned" // the one it last ran on (r/R); default
	RunnerAny      Runner = "any"      // any runner (u/U)
)

// Task is one [workspace <name> task <id>] block.
type Task struct {
	ID     string // 32 lowercase hex
	Resume Resume
	Runner Runner
	// ResumePrompt is the text an apply passes as the resumed session's
	// initial prompt (`session new --resume ID --prompt TEXT`). "" = none: the
	// resume carries no prompt, as before the key existed. One line, verbatim;
	// see ValidateResumePrompt.
	ResumePrompt string
	Forwards     []string // verbatim "-L …" / "-R …", in file order
}

// ValidateResumePrompt is the grammar of a `resume-prompt` value: non-empty,
// at most protocol.PromptMax bytes (the cap every initial prompt has), and
// free of control characters — the file is line-oriented, so a newline cannot
// be carried, and a tab or an escape byte has no business in a one-line note.
// The CLI flag path calls it too, so the file never holds what the parser
// would refuse on the next start.
func ValidateResumePrompt(v string) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("resume-prompt is empty")
	}
	if len(v) > protocol.PromptMax {
		return fmt.Errorf("resume-prompt is %d bytes, over the %d-byte cap", len(v), protocol.PromptMax)
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return fmt.Errorf("resume-prompt holds a control character (%U); it must be one line of plain text", r)
		}
	}
	return nil
}

// Workspace is one [workspace <name>] block plus its task blocks.
type Workspace struct {
	Name      string
	ServerCID string
	WSPath    string
	Repo      string
	// Grid is the `grid` command's argument string, verbatim. GridSet
	// separates an absent key (do not touch the grid) from `grid =` with an
	// empty value (open the unnarrowed grid) — the empty string is a
	// meaningful value here, so presence needs its own bit.
	Grid    string
	GridSet bool
	// SSHGateway is the ssh gateway's listen address, and SSHGatewaySet
	// separates an absent key (do not touch the gateway) from `ssh-gateway =`
	// with an empty value (bind wherever the gateway defaults to) — the same
	// split Grid needs, for the same reason: the empty string is an
	// instruction here, not the absence of one.
	//
	// Workspace-level rather than per-task because a gateway is
	// process-scoped: it has one address and serves every task the operator
	// can reach. That is also why this file holds the address as a STRING and
	// does not resolve the empty case — the default lives in cli/sshgw, which
	// is //go:build !js while this package is compiled for js/wasm. The
	// caller that can import sshgw resolves it.
	SSHGateway    string
	SSHGatewaySet bool
	// ServerRev is the revision of this workspace's server copy that this
	// file last pulled or pushed (`server-rev`), 0 = never. It is this
	// client's bookkeeping, not part of the workspace: a push strips it and
	// the server refuses a text that carries it, and a pull's comparison
	// ignores it (spec 2026-12-14-workspace-server-copy, W6).
	ServerRev uint64
	Tasks     []Task

	// start, end is the half-open span of File.lines this workspace occupies.
	// end advances only when a line is ASSIGNED to this workspace — a header or
	// a key — so trailing blank lines and the comments that introduce the NEXT
	// workspace stay outside it. Ending the span at the next header instead
	// would make Set delete that preamble.
	start, end int
}

// File is a parsed .harness/config with every source line retained.
type File struct {
	lines []string
	ws    []*Workspace
}

// Parse reads a config. Every unrecognised header, key or enum value is an
// error: a typo that silently established nothing is the failure this rejects.
func Parse(r io.Reader) (*File, error) {
	f := &File{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var cur *Workspace
	var curTask *Task // points into cur.Tasks
	lineNo := 0
	for sc.Scan() {
		raw := sc.Text()
		f.lines = append(f.lines, raw)
		lineNo++
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: unterminated section header %q", lineNo, line)
			}
			name, taskID, err := parseHeader(strings.TrimSuffix(strings.TrimPrefix(line, "["), "]"), lineNo)
			if err != nil {
				return nil, err
			}
			if taskID == "" {
				if _, dup := f.Workspace(name); dup {
					return nil, fmt.Errorf("line %d: workspace %q declared twice", lineNo, name)
				}
				cur = &Workspace{Name: name, start: lineNo - 1, end: lineNo}
				f.ws = append(f.ws, cur)
				curTask = nil
				continue
			}
			if cur == nil || cur.Name != name {
				return nil, fmt.Errorf("line %d: task block names workspace %q, which is not the open one", lineNo, name)
			}
			cur.Tasks = append(cur.Tasks, Task{ID: taskID, Resume: ResumeNo, Runner: RunnerAssigned})
			curTask = &cur.Tasks[len(cur.Tasks)-1]
			cur.end = lineNo
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("line %d: %q appears before any [workspace …] header", lineNo, line)
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: %q is not `key = value`", lineNo, line)
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if err := assign(cur, curTask, key, val, lineNo); err != nil {
			return nil, err
		}
		cur.end = lineNo
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return f, nil
}

// parseHeader accepts "workspace <name>" and "workspace <name> task <32hex>".
func parseHeader(body string, lineNo int) (name, taskID string, err error) {
	tok := strings.Fields(body)
	switch {
	case len(tok) == 2 && tok[0] == "workspace":
		return tok[1], "", nil
	case len(tok) == 4 && tok[0] == "workspace" && tok[2] == "task":
		id := strings.ToLower(tok[3])
		if !isHex32(id) {
			return "", "", fmt.Errorf("line %d: %q is not a 32-hex task id", lineNo, tok[3])
		}
		return tok[1], id, nil
	}
	return "", "", fmt.Errorf("line %d: unknown section header [%s] (want [workspace <name>] or [workspace <name> task <32-hex>])", lineNo, body)
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// assign writes one key into the workspace or the open task block. Which keys
// are legal depends on which block is open, so an operator who puts `forward`
// under [workspace w] is told where it belongs rather than silently ignored.
func assign(ws *Workspace, tk *Task, key, val string, lineNo int) error {
	if tk != nil {
		switch key {
		case "resume":
			switch Resume(val) {
			case ResumeNo, ResumeContinue, ResumeFresh:
				tk.Resume = Resume(val)
				return nil
			}
			return fmt.Errorf("line %d: resume = %q (want no, continue or fresh)", lineNo, val)
		case "runner":
			switch Runner(val) {
			case RunnerAssigned, RunnerAny:
				tk.Runner = Runner(val)
				return nil
			}
			return fmt.Errorf("line %d: runner = %q (want assigned or any)", lineNo, val)
		case "resume-prompt":
			if err := ValidateResumePrompt(val); err != nil {
				return fmt.Errorf("line %d: %w", lineNo, err)
			}
			tk.ResumePrompt = val
			return nil
		case "forward":
			tk.Forwards = append(tk.Forwards, val)
			return nil
		}
		return fmt.Errorf("line %d: unknown key %q in a task block (want resume, runner, resume-prompt or forward)", lineNo, key)
	}
	switch key {
	case "server-cid":
		ws.ServerCID = val
	case "ws-path":
		ws.WSPath = val
	case "repo":
		ws.Repo = val
	case "grid":
		ws.Grid, ws.GridSet = val, true
	case "ssh-gateway":
		ws.SSHGateway, ws.SSHGatewaySet = val, true
	case "server-rev":
		n, err := strconv.ParseUint(val, 10, 64)
		if err != nil || n == 0 {
			return fmt.Errorf("line %d: server-rev = %q (want a positive revision number)", lineNo, val)
		}
		ws.ServerRev = n
	default:
		return fmt.Errorf("line %d: unknown key %q in a workspace block (want server-cid, ws-path, repo, grid, ssh-gateway or server-rev)", lineNo, key)
	}
	return nil
}

// Workspace returns the named workspace. A nil receiver reports absence rather
// than panicking, so a client with no config file needs no guard at each use.
func (f *File) Workspace(name string) (*Workspace, bool) {
	if f == nil {
		return nil, false
	}
	for _, w := range f.ws {
		if w.Name == name {
			return w, true
		}
	}
	return nil, false
}

// Names lists the workspaces in file order.
func (f *File) Names() []string {
	if f == nil {
		return nil
	}
	out := make([]string, 0, len(f.ws))
	for _, w := range f.ws {
		out = append(out, w.Name)
	}
	return out
}

// Render returns the file's bytes. Lines this package never modified come back
// exactly as they were read, comments included.
//
// Parse drops each line's trailing newline and Render adds exactly one back, so
// a source file that did not end in a newline gains one.
func (f *File) Render() []byte {
	if f == nil || len(f.lines) == 0 {
		return nil
	}
	return []byte(strings.Join(f.lines, "\n") + "\n")
}

// TaskByID returns the named task block, nil when the workspace has none.
func (ws *Workspace) TaskByID(taskID string) *Task {
	for i := range ws.Tasks {
		if ws.Tasks[i].ID == taskID {
			return &ws.Tasks[i]
		}
	}
	return nil
}

// GridArgs splits the workspace's grid value the way a shell would, so the
// value is written exactly as it is typed after `grid`.
func (ws *Workspace) GridArgs() ([]string, error) {
	if !ws.GridSet || strings.TrimSpace(ws.Grid) == "" {
		return nil, nil
	}
	return shlex.Split(ws.Grid)
}

// IsTaskID reports whether s is a task id as a header writes it: 32 lowercase hex.
func IsTaskID(s string) bool { return isHex32(s) }
