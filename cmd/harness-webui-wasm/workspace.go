//go:build js

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"syscall/js"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/workspace"
	"github.com/on-keyday/agent-harness/wsconfig"
)

// The server-kept workspace copies on the WebUI
// (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md, W10
// amendment). A browser has no .harness/config, so the page edits the SERVER copy
// only: it opens one as a workspace.Form, the operator changes fields, and Push
// writes the form back. Nothing here builds or reads the config's text on the
// page's behalf: the grammar is wsconfig's and cli/workspace's (Form.Text,
// FormOfText), the same one `workspace push` / `pull` use.
//
//   - harness.workspaceCopies() → Promise<{rows, text}>: one row per copy
//     ({name, rev, taskCount, summary}); text is the empty-list line.
//   - harness.workspaceOpen(name) → Promise<{name, rev, summary, form}>: pull,
//     parse, validate. A copy this client could not apply is a rejection.
//   - harness.workspaceBlank(name) → {form} | {error}: an empty form for a new
//     copy; the name is checked here (wsconfig.ValidateName).
//   - harness.workspaceFormCheck(formJSON) → "" | the first rule the form
//     breaks, so a screen refuses what a push would.
//   - harness.workspacePush(formJSON, expectedRev, force) → Promise<Offer>:
//     {text, ok, needsForce, rev}. expectedRev is a decimal string (0 = a new
//     copy); needsForce is the one refusal a screen may repeat as an overwrite.
//   - harness.workspaceRm(name) / workspaceRename(from, to) → Promise<{text}>.
//
// Applying a workspace stays out of the browser: it binds local ports.

func workspaceFormArg(args []js.Value, i int) (workspace.Form, error) {
	var f workspace.Form
	if err := json.Unmarshal([]byte(jsArgString(args, i)), &f); err != nil {
		return f, fmt.Errorf("workspace form: %w", err)
	}
	return f, nil
}

func workspaceRowJS(r cli.WorkspaceCopyRow, now time.Time) map[string]any {
	return map[string]any{
		"name": r.Name, "rev": r.Rev, "taskCount": r.TaskCount, "summary": r.Summary(now),
	}
}

func harnessWorkspaceCopies(this js.Value, args []js.Value) any {
	return jsonPromise(func(c *cli.Client) (any, error) {
		rows, err := c.WorkspaceList(rootCtx)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		out := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			out = append(out, workspaceRowJS(r, now))
		}
		text := ""
		if len(rows) == 0 {
			text = workspace.ServerLsLines(rows, now)[0]
		}
		return map[string]any{"rows": out, "text": text}, nil
	})
}

func harnessWorkspaceOpen(this js.Value, args []js.Value) any {
	name := jsArgString(args, 0)
	return jsonPromise(func(c *cli.Client) (any, error) {
		row, text, err := c.WorkspacePull(rootCtx, name)
		if err != nil {
			return nil, err
		}
		form, err := workspace.FormOfText(name, text)
		if err != nil {
			return nil, fmt.Errorf("workspace %s: the server copy is not one this client can edit: %w", name, err)
		}
		return map[string]any{"name": row.Name, "rev": row.Rev, "summary": row.Summary(time.Now()), "form": form}, nil
	})
}

func harnessWorkspaceBlank(this js.Value, args []js.Value) any {
	name := jsArgString(args, 0)
	var out map[string]any
	if err := wsconfig.ValidateName(name); err != nil {
		out = map[string]any{"error": err.Error()}
	} else {
		out = map[string]any{"form": workspace.Form{Name: name, Tasks: []workspace.FormTask{}}}
	}
	b, _ := json.Marshal(out)
	return js.Global().Get("JSON").Call("parse", string(b))
}

func harnessWorkspaceFormCheck(this js.Value, args []js.Value) any {
	f, err := workspaceFormArg(args, 0)
	if err != nil {
		return err.Error()
	}
	if _, err := f.Workspace(); err != nil {
		return err.Error()
	}
	return ""
}

func harnessWorkspacePush(this js.Value, args []js.Value) any {
	f, ferr := workspaceFormArg(args, 0)
	expected, perr := strconv.ParseUint(jsArgString(args, 1), 10, 64)
	force := len(args) > 2 && args[2].Truthy()
	return jsonPromise(func(c *cli.Client) (any, error) {
		if ferr != nil {
			return nil, ferr
		}
		if perr != nil {
			return nil, fmt.Errorf("workspace push: the expected rev is not a number")
		}
		return workspace.PushForm(rootCtx, c, f, expected, force, time.Now())
	})
}

func harnessWorkspaceRm(this js.Value, args []js.Value) any {
	name := jsArgString(args, 0)
	return jsonPromise(func(c *cli.Client) (any, error) {
		row, err := c.WorkspaceRm(rootCtx, name)
		if err != nil {
			return nil, err
		}
		return map[string]any{"text": workspace.RmServerLine(name, row)}, nil
	})
}

func harnessWorkspaceRename(this js.Value, args []js.Value) any {
	from, to := jsArgString(args, 0), jsArgString(args, 1)
	return jsonPromise(func(c *cli.Client) (any, error) {
		if err := wsconfig.ValidateName(to); err != nil {
			return nil, fmt.Errorf("workspace rename --server: %w", err)
		}
		row, err := c.WorkspaceRename(rootCtx, from, to)
		var ex *cli.ErrWorkspaceExists
		if errors.As(err, &ex) {
			return nil, errors.New(workspace.RenameServerRefusal(to, ex, time.Now()))
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"text": workspace.RenameServerLine(from, to, row)}, nil
	})
}
