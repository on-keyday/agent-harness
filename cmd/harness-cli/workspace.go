package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/cli/workspace"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// runWorkspace implements the `workspace` family.
//
// save reads the task's forwards from the server-side REGISTRY, the only source
// a short-lived CLI process has: it holds no forwards of its own. That registry
// also carries forwards other clients established, so a CLI save can capture
// more than a TUI save would — see the spec's "Writing a workspace". Filtering
// by origin_cid is not the fix: this process owns none of them.
// runWorkspaceAction backs the four workspace verbs the CLI declares. It
// reads the config path and the resolved server-cid from the process-level
// values main() installed, because a verb method carries the ACTION and
// nothing about how this process was invoked.
func runWorkspaceAction(ctx context.Context, a verb.WorkspaceAction, cid func() objproto.ConnectionID, out io.Writer) error {
	f, path, err := workspace.Load(workspaceCfgPath)
	if err != nil {
		// A pull is how a new PC gets its file: an explicitly named config
		// that does not exist yet is the file it creates, not an error.
		if !(a.Sub == verb.SubPull && path != "" && errors.Is(err, fs.ErrNotExist)) {
			return err
		}
		f = nil
	}
	inTask := workspaceInTask()
	if path == "" && !inTask {
		path = workspace.DefaultPath
	}
	if handled, err := runWorkspaceServerAction(ctx, a, f, path, cid, out); handled {
		return err
	}

	switch a.Sub {
	case verb.SubLs:
		// Arity is the declaration's now: `workspace ls` takes no positional,
		// so a stray word is refused at the parse rather than by a len(args)
		// test written per sub-verb.
		names := f.Names()
		if len(names) == 0 {
			fmt.Fprintf(out, "no workspaces in %s\n", path)
			return nil
		}
		for _, n := range names {
			fmt.Fprintln(out, n)
		}
		return nil

	case verb.SubRm:
		if f == nil || !f.Remove(a.Name) {
			return fmt.Errorf("no workspace named %q in %s", a.Name, path)
		}
		if err := f.Save(path); err != nil {
			return err
		}
		fmt.Fprintf(out, "workspace %s removed from %s\n", a.Name, path)
		return nil

	case verb.SubShow:
		if f == nil {
			return fmt.Errorf("no config at %s", path)
		}
		if a.Name == "" {
			for _, n := range f.Names() {
				ws, _ := f.Workspace(n)
				out.Write(workspace.Block(ws))
			}
			return nil
		}
		ws, ok := f.Workspace(a.Name)
		if !ok {
			return fmt.Errorf("no workspace named %q in %s", a.Name, path)
		}
		out.Write(workspace.Block(ws))
		return nil

	case verb.SubSave:
		// `ws` is taken below by the workspace.Workspace being built.
		name := a.Name
		taskID, resume, runner, repo := &a.TaskID, &a.Resume, &a.Runner, &a.Repo

		// An empty filter lists every forward the caller may see, so a bare
		// `workspace save <name>` records the same set the TUI would rather than
		// one task. --task narrows it. A save only ADDS forwards: the registry
		// reports presence, never absence, and a declared forward that is down
		// right now is still wanted — `workspace forward rm` drops one.
		// No AskEndpoints: a workspace save records what a forward IS, not how
		// it is performing, so there is nothing here worth a round trip to
		// every endpoint.
		forwards, err := cli.PortForwardList(ctx, cid(), cli.ForwardListQuery{Task: *taskID})
		if err != nil {
			return err
		}
		byTask := map[string]*workspace.Task{}
		var order []string
		skipped := 0
		for i := range forwards {
			spec, ok := cli.PortForwardConfigSpec(&forwards[i])
			if !ok {
				skipped++ // in-process: no local address to write down
				continue
			}
			id := hex.EncodeToString(forwards[i].TaskId.Id[:])
			t, seen := byTask[id]
			if !seen {
				t = &workspace.Task{ID: id, Resume: workspace.Resume(*resume), Runner: workspace.Runner(*runner), ResumePrompt: a.ResumePrompt}
				byTask[id] = t
				order = append(order, id)
			}
			t.Forwards = append(t.Forwards, spec)
		}
		ws := &workspace.Workspace{Name: name, ServerCID: workspaceServerCIDStr, Repo: *repo}
		for _, id := range order {
			ws.Tasks = append(ws.Tasks, *byTask[id])
		}
		// Validate here rather than trusting the flags: --resume / --runner /
		// --resume-prompt are free-form strings at this layer, and an unknown
		// one must be refused before it reaches the file, not on the next
		// client's start-up. (ws.Validate below checks the prompt's grammar.)
		for _, t := range ws.Tasks {
			if err := validateWorkspaceEnums(t); err != nil {
				return err
			}
		}
		if err := workspace.Validate(ws); err != nil {
			return err
		}
		if f == nil {
			f = workspace.New()
		}
		existing, _ := f.Workspace(name)
		ws = workspace.Merge(existing, ws, workspace.MergeDecisions{})
		f.Set(ws)
		if err := f.Save(path); err != nil {
			return err
		}
		fmt.Fprintf(out, "workspace %s saved to %s: %d task(s), %d forward(s), %d in-process skipped\n",
			name, path, len(ws.Tasks), countTaskForwards(ws), skipped)
		return nil

	case verb.SubForwardAdd, verb.SubForwardRm:
		return editWorkspaceForwards(f, path, a, out)
	}
	return fmt.Errorf("workspace: unhandled sub-verb %q", a.Sub)
}

// runWorkspaceServerAction serves the verbs that touch the server copies
// (spec 2026-12-14-workspace-server-copy): push, pull, rename, and ls / show /
// rm with --server. It reports whether a was one of them.
//
// path is "" in a task (HARNESS_AUTH_TICKET: no config is read), which is how
// push and pull know to refuse there while the server-only verbs still work.
func runWorkspaceServerAction(ctx context.Context, a verb.WorkspaceAction, f *workspace.File, path string, cid func() objproto.ConnectionID, out io.Writer) (bool, error) {
	server := a.Server || a.Sub == verb.SubPush || a.Sub == verb.SubPull
	if a.Sub == verb.SubRename && !a.Server {
		_, err := renameLocal(f, path, a, out)
		return true, err
	}
	if a.Sub == verb.SubLs && a.JSON && !server {
		// The local list is names only; a typed option either takes effect
		// or errors (surface-parity item 33).
		return true, fmt.Errorf("workspace ls: --json is for --server's rows")
	}
	if !server {
		return false, nil
	}
	switch a.Sub {
	case verb.SubLs, verb.SubShow, verb.SubRm, verb.SubRename, verb.SubPush, verb.SubPull:
	default:
		return true, fmt.Errorf("workspace %s: --server is not an option here", a.Sub)
	}
	c, err := cli.Dial(ctx, cid(), protocol.ClientKind_Cli)
	if err != nil {
		return true, err
	}
	defer c.Close()
	now := time.Now()
	name := a.Name
	if name == "" && (a.Sub == verb.SubPush || a.Sub == verb.SubPull) {
		name = workspaceSelected
		if name == "" {
			return true, fmt.Errorf("workspace %s: name a workspace (or pass --workspace NAME); `workspace ls%s` lists them",
				a.Sub, map[bool]string{true: " --server", false: ""}[a.Sub == verb.SubPull])
		}
	}
	switch a.Sub {
	case verb.SubPush:
		line, err := workspace.Push(ctx, c, f, path, name, a.Force, now)
		if err != nil {
			return true, err
		}
		fmt.Fprintln(out, line)
	case verb.SubPull:
		line, _, err := workspace.Pull(ctx, c, f, path, name, a.As, a.Force, now)
		if err != nil {
			return true, err
		}
		fmt.Fprintln(out, line)
	case verb.SubLs:
		rows, err := c.WorkspaceList(ctx)
		if err != nil {
			return true, err
		}
		if a.JSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if rows == nil {
				rows = []cli.WorkspaceCopyRow{}
			}
			return true, enc.Encode(rows)
		}
		for _, l := range workspace.ServerLsLines(rows, now) {
			fmt.Fprintln(out, l)
		}
	case verb.SubShow:
		names := []string{a.Name}
		if a.Name == "" {
			rows, err := c.WorkspaceList(ctx)
			if err != nil {
				return true, err
			}
			if len(rows) == 0 {
				fmt.Fprintln(out, "no workspaces on the server")
				return true, nil
			}
			names = names[:0]
			for _, r := range rows {
				names = append(names, r.Name)
			}
		}
		for i, n := range names {
			row, text, err := c.WorkspacePull(ctx, n)
			if err != nil {
				return true, err
			}
			if i > 0 {
				fmt.Fprintln(out)
			}
			fmt.Fprint(out, workspace.ServerShowText(row, text, now))
		}
	case verb.SubRm:
		row, err := c.WorkspaceRm(ctx, a.Name)
		if err != nil {
			return true, err
		}
		fmt.Fprintf(out, "workspace rm --server %s: removed rev %d (%d task(s)); the local file is untouched\n", a.Name, row.Rev, row.TaskCount)
	case verb.SubRename:
		row, err := c.WorkspaceRename(ctx, a.Name, a.NewName)
		var ex *cli.ErrWorkspaceExists
		if errors.As(err, &ex) {
			return true, fmt.Errorf("workspace rename --server: refused — the server already keeps %s (%s)", a.NewName, ex.Cur.Summary(now))
		}
		if err != nil {
			return true, err
		}
		fmt.Fprintf(out, "workspace rename --server %s %s: now rev %d; the local file is untouched\n", a.Name, a.NewName, row.Rev)
	}
	return true, nil
}

func renameLocal(f *workspace.File, path string, a verb.WorkspaceAction, out io.Writer) (bool, error) {
	line, err := workspace.RenameLocal(f, path, a.Name, a.NewName)
	if err != nil {
		return true, err
	}
	fmt.Fprintln(out, line)
	return true, nil
}

// workspaceInTask is whether this process is an in-task agent, which reads no
// config (workspace.Load's rule).
func workspaceInTask() bool { return os.Getenv("HARNESS_AUTH_TICKET") != "" }

// editWorkspaceForwards is `workspace forward add/rm`: the file only. A CLI
// process holds no forward, so there is nothing for it to start, stop, adopt
// or release — which is also why this verb, unlike `apply`, exists here.
func editWorkspaceForwards(f *workspace.File, path string, a verb.WorkspaceAction, out io.Writer) error {
	cur, ok := f.Workspace(a.Name)
	if !ok {
		// A header-only workspace made here would apply against whatever
		// connection the next client had: the connection keys are what a save
		// records, so creating one is `workspace save`'s job.
		return fmt.Errorf("no workspace named %q in %s — create it with `workspace save %s`", a.Name, path, a.Name)
	}
	ws := *cur
	ws.Tasks = append([]workspace.Task(nil), cur.Tasks...)
	for i := range ws.Tasks {
		ws.Tasks[i].Forwards = append([]string(nil), ws.Tasks[i].Forwards...)
	}
	changed, unchanged := 0, 0
	for _, v := range workspaceForwardValues(a) {
		var did bool
		var err error
		if a.Sub == verb.SubForwardAdd {
			did, err = workspace.AddForward(&ws, a.TaskID, v)
		} else {
			did, err = workspace.RemoveForward(&ws, a.TaskID, v)
		}
		if err != nil {
			return err
		}
		if did {
			changed++
		} else {
			unchanged++
		}
	}
	if changed > 0 {
		f.Set(&ws)
		if err := f.Save(path); err != nil {
			return err
		}
	}
	if a.Sub == verb.SubForwardAdd {
		fmt.Fprintf(out, "workspace %s: %d added, %d already present (task %s)\n", a.Name, changed, unchanged, a.TaskID)
	} else {
		fmt.Fprintf(out, "workspace %s: %d removed, %d not declared (task %s)\n", a.Name, changed, unchanged, a.TaskID)
	}
	return nil
}

// workspaceForwardValues turns the verb's -L / -R flags into `forward` values.
func workspaceForwardValues(a verb.WorkspaceAction) []string {
	var out []string
	for _, s := range a.L {
		out = append(out, "-L "+s)
	}
	for _, s := range a.R {
		out = append(out, "-R "+s)
	}
	return out
}

// workspaceCfgPath and workspaceServerCIDStr are what `workspace save` needs
// from the invocation rather than from the verb: which config file to write
// and the server-cid string to record in it. Installed by main() once, for
// the reason verb.EnvLookup is -- a dispatch method takes the action and
// nothing else, and threading two process-level strings through 74 signatures
// to reach one of them is worse than naming them here.
var (
	workspaceCfgPath      string
	workspaceServerCIDStr string
	// workspaceSelected is the global --workspace value: the default NAME of
	// push and pull.
	workspaceSelected string
)

func countTaskForwards(ws *workspace.Workspace) int {
	n := 0
	for _, t := range ws.Tasks {
		n += len(t.Forwards)
	}
	return n
}

// validateWorkspaceEnums rejects a --resume / --runner value the file's grammar
// does not accept. Workspace.Validate checks the VALUES a workspace carries
// (forward specs, the grid string) but not these two, because a parsed file
// cannot hold a bad one — only this flag path can produce it.
func validateWorkspaceEnums(tk workspace.Task) error {
	switch tk.Resume {
	case workspace.ResumeNo, workspace.ResumeContinue, workspace.ResumeFresh:
	default:
		return fmt.Errorf("workspace save: --resume %q (want no, continue or fresh)", tk.Resume)
	}
	switch tk.Runner {
	case workspace.RunnerAssigned, workspace.RunnerAny:
	default:
		return fmt.Errorf("workspace save: --runner %q (want assigned or any)", tk.Runner)
	}
	return nil
}
