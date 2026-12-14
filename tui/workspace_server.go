package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/cli/workspace"
)

// runWorkspaceServerAction serves the verbs that touch the server copies
// (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md): push,
// pull, rename, and ls / show / rm with --server. It reports whether v was one
// of them. The work is cli/workspace's Push / Pull, the same functions the CLI
// calls; here they run off the update loop on the long-lived a.client.
//
// Push and pull read the file inside the command, through loadWorkspaceFile,
// rather than a.workspaceFile: the D10 rule (the file is read at each use),
// and the copy they read is the one they write. A pull of the INSTALLED
// workspace is not applied: the next workspace operation re-reads the file
// and installs it, and `workspace apply` applies it.
func (a *App) runWorkspaceServerAction(v verb.WorkspaceAction) (bool, tea.Cmd) {
	if v.Sub == verb.SubRename && !v.Server {
		return true, a.renameWorkspaceLocal(v)
	}
	server := v.Server || v.Sub == verb.SubPush || v.Sub == verb.SubPull
	if !server {
		return false, nil
	}
	label := "workspace " + v.Sub
	if v.Server {
		label += " --server"
	}
	if a.client == nil {
		a.cmdresult.Append(ErrorStyle.Render(label + ": not connected to server"))
		return true, nil
	}
	name := v.Name
	if name == "" && (v.Sub == verb.SubPush || v.Sub == verb.SubPull) {
		if a.workspace == nil {
			a.cmdresult.Append(ErrorStyle.Render(label + ": name a workspace (none is installed); `workspace ls` / `workspace ls --server` list them"))
			return true, nil
		}
		name = a.workspace.Name
	}
	load, path := a.loadWorkspaceFile, a.workspaceConfigPath()
	asIs := func(err error) string { return err.Error() }
	run := func(fn func(ctx context.Context, c *cli.Client, out io.Writer) error) tea.Cmd {
		return DoRecord(a.client, label, fn, asIs)
	}
	switch v.Sub {
	case verb.SubPush:
		return true, run(func(ctx context.Context, c *cli.Client, out io.Writer) error {
			f, p, err := load()
			if err != nil {
				return err
			}
			if p != "" {
				path = p
			}
			line, err := workspace.Push(ctx, c, f, path, name, v.Force, time.Now())
			fmt.Fprint(out, line)
			return err
		})
	case verb.SubPull:
		return true, run(func(ctx context.Context, c *cli.Client, out io.Writer) error {
			f, p, err := load()
			if err != nil {
				return err
			}
			if p != "" {
				path = p
			}
			line, _, err := workspace.Pull(ctx, c, f, path, name, v.As, v.Force, time.Now())
			fmt.Fprint(out, line)
			return err
		})
	case verb.SubLs:
		// The screen, not lines: push, pull, rename and rm are a key there.
		return true, a.openWorkspaceCopies()
	case verb.SubShow:
		if name == "" && a.workspace != nil {
			name = a.workspace.Name
		}
		return true, run(func(ctx context.Context, c *cli.Client, out io.Writer) error {
			names := []string{name}
			if name == "" {
				rows, err := c.WorkspaceList(ctx)
				if err != nil {
					return err
				}
				if len(rows) == 0 {
					fmt.Fprint(out, "no workspaces on the server")
					return nil
				}
				names = names[:0]
				for _, r := range rows {
					names = append(names, r.Name)
				}
			}
			for i, n := range names {
				row, text, err := c.WorkspacePull(ctx, n)
				if err != nil {
					return err
				}
				if i > 0 {
					fmt.Fprintln(out)
				}
				fmt.Fprint(out, workspace.ServerShowText(row, text, time.Now()))
			}
			return nil
		})
	case verb.SubRm:
		return true, run(func(ctx context.Context, c *cli.Client, out io.Writer) error {
			row, err := c.WorkspaceRm(ctx, name)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "workspace rm --server %s: removed rev %d (%d task(s)); the local file is untouched", name, row.Rev, row.TaskCount)
			return nil
		})
	case verb.SubRename:
		return true, run(func(ctx context.Context, c *cli.Client, out io.Writer) error {
			row, err := c.WorkspaceRename(ctx, name, v.NewName)
			var ex *cli.ErrWorkspaceExists
			if errors.As(err, &ex) {
				return fmt.Errorf("workspace rename --server: refused — the server already keeps %s (%s)", v.NewName, ex.Cur.Summary(time.Now()))
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "workspace rename --server %s %s: now rev %d; the local file is untouched", name, v.NewName, row.Rev)
			return nil
		})
	}
	a.cmdresult.Append(ErrorStyle.Render(fmt.Sprintf("workspace %s: --server is not an option here", v.Sub)))
	return true, nil
}

// renameWorkspaceLocal is `workspace rename OLD NEW` on the file. Renaming the
// installed workspace keeps it installed, under NEW: the apply on the next
// reconnect must find it, and reloadWorkspace would otherwise read the missing
// OLD as "removed by hand" and uninstall it.
func (a *App) renameWorkspaceLocal(v verb.WorkspaceAction) tea.Cmd {
	if !a.reloadWorkspace("workspace rename") {
		return nil
	}
	path := a.workspaceConfigPath()
	f := a.workspaceFile
	line, err := workspace.RenameLocal(f, path, v.Name, v.NewName)
	if err != nil {
		a.cmdresult.Append(ErrorStyle.Render(err.Error()))
		return nil
	}
	a.workspacePath = path
	if a.workspace != nil && a.workspace.Name == v.Name {
		if ws, ok := f.Workspace(v.NewName); ok {
			a.SetWorkspace(ws)
			line += "; still installed"
		}
	}
	a.cmdresult.Append(line)
	return nil
}
