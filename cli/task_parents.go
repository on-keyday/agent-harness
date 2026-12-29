package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The parents-only view: `ls --parents`, the TUI's ^ and the WebUI's 親のみ.
// A listing shows the tasks that sit at a root of the creator tree and have at
// least one descendant; a tree shows those tasks with everything below them.
// Either way a task nobody created and that created nothing is left out.
//
// Both halves read BuildTaskTree, so "root" is what the tree draws as one: a
// task whose creator was pruned or is out of the caller's sight counts, since
// leaving it out would take its whole subtree out of the view with it.
//
// Whether a root has a descendant is the server's count (TaskInfo.Descendants,
// every record), so one whose children are all among the finished tasks a
// listing left out is still a parent.

// ParentRoots is the descendant count of every root that has a descendant,
// keyed by hex task id.
func ParentRoots(tasks []protocol.TaskInfo) map[string]int {
	out := map[string]int{}
	root, listed := "", 0
	for _, r := range BuildTaskTree(tasks) {
		if r.Depth == 0 {
			root, listed = hex.EncodeToString(r.Task.Id.Id[:]), 0
			if r.Task.Descendants > 0 {
				out[root] = int(r.Task.Descendants)
			}
			continue
		}
		// The rows in hand can be ahead of the count: a child that arrived by an
		// event since the root's row was read.
		listed++
		out[root] = max(out[root], listed)
	}
	return out
}

// ParentRootTasks is the tasks ParentRoots names, in the order given, and its
// counts.
func ParentRootTasks(tasks []protocol.TaskInfo) ([]protocol.TaskInfo, map[string]int) {
	n := ParentRoots(tasks)
	var out []protocol.TaskInfo
	for _, t := range tasks {
		if n[hex.EncodeToString(t.Id.Id[:])] > 0 {
			out = append(out, t)
		}
	}
	return out, n
}

// ParentTreeTasks is the tasks ParentRoots names and all below them, in the order given:
// what a tree view draws with the parents filter on.
func ParentTreeTasks(tasks []protocol.TaskInfo) []protocol.TaskInfo {
	n := ParentRoots(tasks)
	keep := map[protocol.TaskID]bool{}
	in := false
	for _, r := range BuildTaskTree(tasks) {
		if r.Depth == 0 {
			in = n[hex.EncodeToString(r.Task.Id.Id[:])] > 0
		}
		if in {
			keep[r.Task.Id] = true
		}
	}
	var out []protocol.TaskInfo
	for _, t := range tasks {
		if keep[t.Id] {
			out = append(out, t)
		}
	}
	return out
}

// ListParentsOpts is the form `ls --parents` prints. Order is "" for the
// server's order; the verb refuses Tree with Order or JSON.
type ListParentsOpts struct {
	Tree  bool
	JSON  bool
	Order TaskOrder
}

// ListParents snapshots the server and writes `ls --parents`.
func (c *Client) ListParents(ctx context.Context, out io.Writer, o ListParentsOpts, finished uint32) error {
	lr, names, err := c.snapshotForLs(ctx, finished)
	if err != nil {
		return err
	}
	renderListParents(lr, c.listWanted(ctx).with(names), out, o, time.Now())
	return nil
}

// ListParents is the package-level fresh-dial wrapper for (*Client).ListParents.
func ListParents(ctx context.Context, peerCID objproto.ConnectionID, out io.Writer, o ListParentsOpts, finished uint32) error {
	c, err := Dial(ctx, peerCID, protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.ListParents(ctx, out, o, finished)
}

// parentsLine says what the filter left out, as FinishedLine says it of the
// history bound.
func parentsLine(lr *protocol.ListResultBody, parents int) string {
	return fmt.Sprintf("parents: %d of the %d tasks listed", parents, len(lr.Tasks))
}

func renderListParents(lr *protocol.ListResultBody, w listWanted, out io.Writer, o ListParentsOpts, now time.Time) {
	roots, _ := ParentRootTasks(lr.Tasks)
	if o.Tree {
		runnerByID := renderListRunners(lr, w, out)
		fmt.Fprintln(out, "TASKS (by creator, parents only)")
		writeTaskTree(ParentTreeTasks(lr.Tasks), runnerByID, w, out)
		fmt.Fprintf(out, "  %s\n", parentsLine(lr, len(roots)))
		renderListTail(lr, w, out)
		return
	}
	groups := []TaskGroup{{Tasks: roots}}
	if o.Order != "" {
		groups = OrderTasks(roots, o.Order, now)
	}
	if o.JSON {
		var labels []string
		filtered := *lr
		filtered.Tasks = nil
		for _, g := range groups {
			for _, t := range g.Tasks {
				filtered.Tasks = append(filtered.Tasks, t)
				labels = append(labels, g.Label)
			}
		}
		if o.Order == "" {
			labels = nil
		}
		renderListJSONGroups(&filtered, w, out, labels)
		return
	}
	runnerByID := renderListRunners(lr, w, out)
	fmt.Fprintln(out, "TASKS (parents only)")
	if len(roots) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	levels := TaskLevels(lr.Tasks)
	for _, g := range groups {
		if g.Label != "" {
			fmt.Fprintf(out, "  == %s (%d) ==\n", g.Label, len(g.Tasks))
		}
		for _, t := range g.Tasks {
			fmt.Fprintf(out, "  %s\n", taskLine(t, runnerByID, w.of(&t), levels.Of(&t), w.names))
		}
	}
	fmt.Fprintf(out, "  %s\n", parentsLine(lr, len(roots)))
	renderListTail(lr, w, out)
}
