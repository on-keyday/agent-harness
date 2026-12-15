package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/wsconfig"
)

// Form is one workspace as the WebUI's editor holds it: plain fields a page can
// bind controls to. The page never builds or reads the config's text; it hands
// a Form to Text and gets the one serialization every client writes, and it
// gets a Form back from FormOfText, so the grammar stays here (and in wsconfig)
// and the browser cannot drift from what the CLI and the TUI accept.
//
// Every key is carried as a value plus, where the file distinguishes an absent
// key from an empty one, a Set bit (grid and ssh-gateway: `grid =` with nothing
// after it is an instruction, not the absence of one).
type Form struct {
	Name          string     `json:"name"`
	ServerCID     string     `json:"serverCid"`
	WSPath        string     `json:"wsPath"`
	Repo          string     `json:"repo"`
	Grid          string     `json:"grid"`
	GridSet       bool       `json:"gridSet"`
	SSHGateway    string     `json:"sshGateway"`
	SSHGatewaySet bool       `json:"sshGatewaySet"`
	Tasks         []FormTask `json:"tasks"`
}

// FormTask is one task block of a Form. Forwards are the verbatim `-L …` /
// `-R …` values, in file order.
type FormTask struct {
	ID           string   `json:"id"`
	Resume       string   `json:"resume"`
	Runner       string   `json:"runner"`
	ResumePrompt string   `json:"resumePrompt"`
	Forwards     []string `json:"forwards"`
}

// FormOf is ws as a Form. ServerRev is not carried: it is one client's record
// of the copy it last pulled or pushed, and the server refuses a text holding it.
func FormOf(ws *Workspace) Form {
	f := Form{
		Name: ws.Name, ServerCID: ws.ServerCID, WSPath: ws.WSPath, Repo: ws.Repo,
		Grid: ws.Grid, GridSet: ws.GridSet,
		SSHGateway: ws.SSHGateway, SSHGatewaySet: ws.SSHGatewaySet,
		Tasks: make([]FormTask, 0, len(ws.Tasks)),
	}
	for _, t := range ws.Tasks {
		fw := append([]string{}, t.Forwards...)
		f.Tasks = append(f.Tasks, FormTask{
			ID: t.ID, Resume: string(t.Resume), Runner: string(t.Runner),
			ResumePrompt: t.ResumePrompt, Forwards: fw,
		})
	}
	return f
}

// FormOfText parses a stored copy's text, as `workspace pull` does
// (wsconfig.ParseStored: one workspace, called name, no server-rev), checks its
// values against the parsers that own them (Validate), and returns it as a Form.
func FormOfText(name, text string) (Form, error) {
	ws, err := wsconfig.ParseStored(name, text)
	if err != nil {
		return Form{}, err
	}
	if err := Validate(ws); err != nil {
		return Form{}, err
	}
	return FormOf(ws), nil
}

// Workspace is the form as a workspace, refusing what the file could not hold:
// a bad name, an unknown resume or runner word, a task id that is not 32
// lowercase hex or is listed twice, a forward, grid, gateway or resume-prompt
// that its owning parser rejects. The error names the workspace and, where there
// is one, the task, the way Validate does.
func (f Form) Workspace() (*Workspace, error) {
	if err := wsconfig.ValidateName(f.Name); err != nil {
		return nil, err
	}
	ws := &Workspace{
		Name: f.Name, ServerCID: strings.TrimSpace(f.ServerCID), WSPath: strings.TrimSpace(f.WSPath),
		Repo: strings.TrimSpace(f.Repo),
		Grid: strings.TrimSpace(f.Grid), GridSet: f.GridSet,
		SSHGateway: strings.TrimSpace(f.SSHGateway), SSHGatewaySet: f.SSHGatewaySet,
	}
	seen := map[string]bool{}
	for _, t := range f.Tasks {
		id := strings.ToLower(strings.TrimSpace(t.ID))
		if !wsconfig.IsTaskID(id) {
			return nil, fmt.Errorf("workspace %s: task id %q is not 32 hex characters", f.Name, t.ID)
		}
		if seen[id] {
			return nil, fmt.Errorf("workspace %s: task %s is listed twice", f.Name, id[:8])
		}
		seen[id] = true
		resume, err := resumeOf(t.Resume)
		if err != nil {
			return nil, fmt.Errorf("workspace %s task %s: %w", f.Name, id[:8], err)
		}
		runner, err := runnerOf(t.Runner)
		if err != nil {
			return nil, fmt.Errorf("workspace %s task %s: %w", f.Name, id[:8], err)
		}
		task := Task{ID: id, Resume: resume, Runner: runner, ResumePrompt: t.ResumePrompt}
		for _, fw := range t.Forwards {
			if v := strings.TrimSpace(fw); v != "" {
				task.Forwards = append(task.Forwards, v)
			}
		}
		ws.Tasks = append(ws.Tasks, task)
	}
	if err := Validate(ws); err != nil {
		return nil, err
	}
	return ws, nil
}

// Text is the form as the text a server copy holds: Workspace's checks, then
// the one rendering every writer uses (Block), without a server-rev.
func (f Form) Text() (string, error) {
	ws, err := f.Workspace()
	if err != nil {
		return "", err
	}
	return string(Block(ws)), nil
}

func resumeOf(v string) (Resume, error) {
	switch Resume(v) {
	case ResumeNo, ResumeContinue, ResumeFresh:
		return Resume(v), nil
	}
	return "", fmt.Errorf("resume = %q: want no, continue or fresh", v)
}

func runnerOf(v string) (Runner, error) {
	switch Runner(v) {
	case RunnerAssigned, RunnerAny:
		return Runner(v), nil
	}
	return "", fmt.Errorf("runner = %q: want assigned or any", v)
}

// Offer is a push's answer as the WebUI draws it, in the shape ForceOffer gives
// the runner verbs: Text is the line the CLI would print, OK says the copy was
// stored, and NeedsForce is the one refusal a screen may repeat as an overwrite
// (the server's copy is not the one the caller last pulled or pushed).
type Offer struct {
	Text       string `json:"text"`
	OK         bool   `json:"ok"`
	NeedsForce bool   `json:"needsForce"`
	Rev        uint64 `json:"rev"`
}

// PushForm stores f as the server copy of f.Name. expected is the rev the form
// was opened at (0 = a new copy, which the server refuses if one exists), force
// skips that check. A form the file could not hold is an error, not an Offer.
func PushForm(ctx context.Context, c *cli.Client, f Form, expected uint64, force bool, now time.Time) (Offer, error) {
	text, err := f.Text()
	if err != nil {
		return Offer{}, fmt.Errorf("workspace push: %w", err)
	}
	row, err := c.WorkspacePush(ctx, f.Name, text, expected, force)
	var mm *cli.ErrWorkspaceRevMismatch
	if errors.As(err, &mm) {
		return Offer{
			Text:       fmt.Sprintf("workspace push %s: refused — %s; open it again, or overwrite", f.Name, pushRefusal(expected, mm.Cur, now)),
			NeedsForce: true,
		}, nil
	}
	if err != nil {
		return Offer{}, err
	}
	return Offer{Text: fmt.Sprintf("workspace push %s: rev %d (%d task(s))", f.Name, row.Rev, row.TaskCount), OK: true, Rev: row.Rev}, nil
}

// RmServerLine is the line `workspace rm --server` prints for the copy it removed.
func RmServerLine(name string, row cli.WorkspaceCopyRow) string {
	return fmt.Sprintf("workspace rm --server %s: removed rev %d (%d task(s)); the local file is untouched", name, row.Rev, row.TaskCount)
}

// RenameServerLine is the line `workspace rename --server` prints.
func RenameServerLine(from, to string, row cli.WorkspaceCopyRow) string {
	return fmt.Sprintf("workspace rename --server %s %s: now rev %d; the local file is untouched", from, to, row.Rev)
}

// RenameServerRefusal is a server rename refused because `to` is taken.
func RenameServerRefusal(to string, ex *cli.ErrWorkspaceExists, now time.Time) string {
	return fmt.Sprintf("workspace rename --server: refused — the server already keeps %s (%s)", to, ex.Cur.Summary(now))
}
