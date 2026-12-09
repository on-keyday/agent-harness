//go:build js

package main

import (
	"bytes"
	"context"
	"strings"
	"syscall/js"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// harnessRestorable() → Promise<{rows, limit, status, emptyText}>: what a restore
// could put back, for the 削除済み list. rows are the same tasks `restore
// --list` prints (newest prune first): taskId, prunedAtMs, createdAtMs, repo,
// prompt. status is the WAL read's outcome (ok / no_data_dir / missing /
// unreadable) and emptyText the words cli.WriteRestorable says for an EMPTY
// list under that status — an empty list is one of four different things, and
// the wording stays in Go so no surface restates them. The ids to restore go to
// harness.restore([...]).
func harnessRestorable(this js.Value, args []js.Value) any {
	return schedulePromise(func(c *cli.Client) (any, error) {
		// A bound on the wait: a lost answer is an error on screen, not a
		// dialog that says 読み込み中 for good.
		ctx, cancel := context.WithTimeout(rootCtx, 30*time.Second)
		defer cancel()
		rows, status, err := c.Restorable(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(rows))
		for _, r := range rows {
			out = append(out, map[string]any{
				"taskId":      r.TaskID,
				"prunedAtMs":  float64(r.PrunedAt.UnixMilli()),
				"createdAtMs": float64(r.CreatedAt.UnixMilli()),
				"repo":        r.RepoPath,
				"prompt":      r.Prompt,
			})
		}
		var empty bytes.Buffer
		if len(rows) == 0 {
			cli.WriteRestorable(nil, status, &empty)
		}
		return map[string]any{
			"rows":      out,
			"limit":     float64(protocol.RestoreListMax),
			"status":    status.String(),
			"emptyText": strings.TrimSpace(empty.String()),
		}, nil
	})
}
