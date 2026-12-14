package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/wsconfig"
)

// Push and Pull move one workspace between the local file and its server copy
// (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md). They
// are the one implementation the CLI and the TUI call; each returns the result
// line the surface prints, and writes the file itself.

// ErrNoLocalFile is a push or pull with no config to read or write: a task's
// harness-cli reads none (HARNESS_AUTH_TICKET), so this is what they answer
// there.
var ErrNoLocalFile = errors.New("no local .harness/config to read or write here (a task's harness-cli reads none); `workspace ls --server` and `show --server` still work")

// stripped is ws without this client's bookkeeping, as it is sent and compared.
func stripped(ws *Workspace) *Workspace {
	c := wsconfig.WithName(ws, ws.Name)
	c.ServerRev = 0
	return c
}

// Push sends the local workspace `name` to the server and records the
// answered rev in the file. A stale rev is refused with the server copy's
// row, unless force.
func Push(ctx context.Context, c *cli.Client, f *File, path, name string, force bool, now time.Time) (string, error) {
	if f == nil {
		if path == "" {
			return "", ErrNoLocalFile
		}
		return "", fmt.Errorf("workspace push: no config at %s", path)
	}
	ws, ok := f.Workspace(name)
	if !ok {
		return "", fmt.Errorf("workspace push: no workspace named %q in %s", name, path)
	}
	if err := wsconfig.ValidateName(name); err != nil {
		return "", fmt.Errorf("workspace push: %w", err)
	}
	if err := Validate(ws); err != nil {
		return "", fmt.Errorf("workspace push: %w", err)
	}
	row, err := c.WorkspacePush(ctx, name, string(Block(stripped(ws))), ws.ServerRev, force)
	var mm *cli.ErrWorkspaceRevMismatch
	if errors.As(err, &mm) {
		return "", fmt.Errorf("workspace push %s: refused — %s; pull it, or push --force to overwrite", name, pushRefusal(ws.ServerRev, mm.Cur, now))
	}
	if err != nil {
		return "", err
	}
	updated := *ws
	updated.ServerRev = row.Rev
	f.Set(&updated)
	if err := f.Save(path); err != nil {
		return "", fmt.Errorf("workspace push %s: stored as rev %d, but writing server-rev to %s failed (the next push will be refused; pull to recover): %w", name, row.Rev, path, err)
	}
	return fmt.Sprintf("workspace push %s: rev %d (%d task(s))", name, row.Rev, row.TaskCount), nil
}

// pushRefusal names the other side: the server copy's count and last update.
func pushRefusal(expected uint64, cur *cli.WorkspaceCopyRow, now time.Time) string {
	var mine string
	if expected == 0 {
		mine = "you have never pulled or pushed it"
	} else {
		mine = fmt.Sprintf("it changed since rev %d", expected)
	}
	if cur == nil {
		return mine + " (the server no longer keeps it: removed or renamed)"
	}
	return fmt.Sprintf("%s (server: %s)", mine, cur.Summary(now))
}

// Pull fetches the server copy of `name` into the file at path, as `as` when
// it is set. f may be nil (no file yet); the returned file is what was
// written. A local block of that name with other content is refused, unless
// force.
func Pull(ctx context.Context, c *cli.Client, f *File, path, name, as string, force bool, now time.Time) (string, *File, error) {
	if path == "" {
		return "", f, ErrNoLocalFile
	}
	if as != "" && force {
		return "", f, fmt.Errorf("workspace pull: --as and --force together: a copy under another name replaces nothing")
	}
	target := name
	if as != "" {
		if err := wsconfig.ValidateName(as); err != nil {
			return "", f, fmt.Errorf("workspace pull: --as: %w", err)
		}
		target = as
	}
	row, text, err := c.WorkspacePull(ctx, name)
	if err != nil {
		return "", f, err
	}
	pulled, err := wsconfig.ParseStored(name, text)
	if err != nil {
		return "", f, fmt.Errorf("workspace pull %s: the server copy does not parse: %w", name, err)
	}
	if err := Validate(pulled); err != nil {
		return "", f, fmt.Errorf("workspace pull %s: the server copy is not one this client can apply: %w", name, err)
	}
	in := wsconfig.WithName(pulled, target)
	if as == "" {
		// The rev tracks the copy named `name`; a copy taken under another
		// name is a copy, and pushing it goes to that other name (W6).
		in.ServerRev = row.Rev
	}
	if f == nil {
		f = New()
	}
	verb := "added"
	if cur, ok := f.Workspace(target); ok {
		same := bytes.Equal(Block(stripped(cur)), Block(stripped(in)))
		switch {
		case same && cur.ServerRev == in.ServerRev:
			return fmt.Sprintf("workspace pull %s: already the same as rev %d; nothing written", name, row.Rev), f, nil
		case same:
			verb = "already the same; server-rev recorded"
		case !force:
			return "", f, fmt.Errorf("workspace pull %s: refused — local %s differs from server %s (local: %s); push it, pull --force to replace, or pull --as OTHER",
				name, target, row.Summary(now), localSummary(cur, path, now))
		default:
			verb = "replaced"
		}
	}
	f.Set(in)
	if err := f.Save(path); err != nil {
		return "", f, err
	}
	into := ""
	if as != "" {
		into = " as " + as
	}
	return fmt.Sprintf("workspace pull %s%s: %s from rev %d (%d task(s)) into %s", name, into, verb, row.Rev, row.TaskCount, path), f, nil
}

// localSummary names the local side of a refused pull: its task count, the
// rev it last synced and when the file last changed.
func localSummary(ws *Workspace, path string, now time.Time) string {
	parts := []string{fmt.Sprintf("%d task(s)", len(ws.Tasks))}
	if ws.ServerRev != 0 {
		parts = append(parts, fmt.Sprintf("server-rev %d", ws.ServerRev))
	} else {
		parts = append(parts, "never pulled or pushed")
	}
	if fi, err := os.Stat(path); err == nil {
		parts = append(parts, "file modified "+cli.WhenAgo(fi.ModTime(), now))
	}
	return strings.Join(parts, ", ")
}

// RenameLocal renames a workspace in the file at path. server-rev is dropped:
// the new name has never been pushed.
func RenameLocal(f *File, path, from, to string) (string, error) {
	if f == nil {
		if path == "" {
			return "", ErrNoLocalFile
		}
		return "", fmt.Errorf("workspace rename: no config at %s", path)
	}
	if err := f.Rename(from, to); err != nil {
		return "", fmt.Errorf("workspace rename: %w in %s", err, path)
	}
	if err := f.Save(path); err != nil {
		return "", err
	}
	return fmt.Sprintf("workspace %s renamed to %s in %s (server copy untouched; push %s to store it under the new name)", from, to, path, to), nil
}

// ServerLsLines renders `workspace ls --server`.
func ServerLsLines(rows []cli.WorkspaceCopyRow, now time.Time) []string {
	if len(rows) == 0 {
		return []string{"no workspaces on the server"}
	}
	width := 0
	for _, r := range rows {
		width = max(width, len(r.Name))
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%-*s  %s", width, r.Name, r.Summary(now)))
	}
	return out
}

// ServerShowText renders one copy for `workspace show --server`: a comment
// line naming its row, then its text — which parses back as a config.
func ServerShowText(row cli.WorkspaceCopyRow, text string, now time.Time) string {
	return fmt.Sprintf("# server copy: %s\n%s", row.Summary(now), text)
}
