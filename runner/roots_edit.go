package runner

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Editing the roots file for a client
// (docs/superpowers/specs/2026-12-24-runner-roots-remote-edit-design.md §4).

// applyRootsEdit is c after e, and the root e concerns as it is then (as it
// was, for a removal; zero for max_tasks and the data routes). An error is why the edit is
// refused. It reads the machine (is path a directory, a usable git
// repository) and writes nothing.
func applyRootsEdit(c RootsConfig, e protocol.RootsEdit) (RootsConfig, Root, error) {
	if e.Op == protocol.RootsEditOp_SetMaxTasks {
		if e.MaxTasks < 1 || int(e.MaxTasks) > maxMaxTasks {
			return c, Root{}, fmt.Errorf("max_tasks %d, want 1..%d", e.MaxTasks, maxMaxTasks)
		}
		c.MaxTasks = int(e.MaxTasks)
		return c, Root{}, nil
	}
	if e.Op == protocol.RootsEditOp_SetDataRoutes {
		c.DataRoutes = e.DataRoutes()
		return c, Root{}, nil
	}
	typed := string(e.Path)
	switch {
	case typed == "":
		return c, Root{}, errors.New("no path given")
	case len(typed) > protocol.MaxRootsEditPathLen:
		return c, Root{}, fmt.Errorf("the path is %d bytes, at most %d", len(typed), protocol.MaxRootsEditPathLen)
	case !utf8.ValidString(typed): // JSON would store another path in its place
		return c, Root{}, fmt.Errorf("path %q is not valid UTF-8", typed)
	case !filepath.IsAbs(typed):
		return c, Root{}, fmt.Errorf("%s is not an absolute path on this runner's machine", typed)
	}
	path := cleanRoot(typed)
	at := -1
	for i, r := range c.Roots {
		if r.Path == path {
			at = i
		}
	}
	roots := append([]Root(nil), c.Roots...)
	switch e.Op {
	case protocol.RootsEditOp_AddRoot:
		if at >= 0 {
			return c, Root{}, fmt.Errorf("%s is already a root", path)
		}
		if fi, err := os.Stat(path); err != nil {
			return c, Root{}, fmt.Errorf("%s: %w", path, pathErrCause(err))
		} else if !fi.IsDir() {
			return c, Root{}, fmt.Errorf("%s is not a directory", path)
		}
		// The file's defaults: worktree on, inject as worktree.
		r := Root{Path: path, Worktree: true}
		if e.WorktreePresent() {
			r.Worktree = e.Worktree()
		}
		r.Inject = r.Worktree
		if e.InjectPresent() {
			r.Inject = e.Inject()
		}
		if r.Worktree {
			if p := worktreeRootProblem(path); p != "" {
				return c, Root{}, fmt.Errorf("%s; with worktree=off its tasks run in the directory itself", p)
			}
		}
		c.Roots = append(roots, r)
		return c, r, nil
	case protocol.RootsEditOp_SetRoot:
		if at < 0 {
			return c, Root{}, fmt.Errorf("%s is not a root", path)
		}
		if !e.WorktreePresent() && !e.InjectPresent() {
			return c, Root{}, errors.New("nothing to change: name worktree, inject or both")
		}
		r := roots[at]
		if e.WorktreePresent() {
			if e.Worktree() && !r.Worktree {
				if p := worktreeRootProblem(path); p != "" {
					return c, Root{}, errors.New(p)
				}
			}
			r.Worktree = e.Worktree()
		}
		if e.InjectPresent() {
			r.Inject = e.Inject()
		}
		roots[at] = r
		c.Roots = roots
		return c, r, nil
	case protocol.RootsEditOp_RemoveRoot:
		if at < 0 {
			return c, Root{}, fmt.Errorf("%s is not a root", path)
		}
		if len(roots) == 1 {
			return c, Root{}, fmt.Errorf("%s is the only root, and a roots file must list one", path)
		}
		r := roots[at]
		c.Roots = append(roots[:at], roots[at+1:]...)
		return c, r, nil
	}
	return c, Root{}, fmt.Errorf("unknown operation %d", e.Op)
}

// pathErrCause is err without the operation and path a *PathError repeats.
func pathErrCause(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// Edit makes one change to the roots file, takes it into use and reports the
// configuration to the server, then answers. The file is read again first: it
// is changed as it is now, and only when it says "remote_edit": true now. by
// names who asked, for the log.
func (w *RootsWatcher) Edit(e protocol.RootsEdit, by string) protocol.RootsEditResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	refuse := func(st protocol.RootsEditStatus, format string, args ...any) protocol.RootsEditResult {
		msg := fmt.Sprintf(format, args...)
		w.Logger.Warn("roots file edit refused", "path", w.Path, "op", e.Op.String(), "root", string(e.Path), "by", by, "reason", msg)
		return rootsEditRefusal(st, msg)
	}

	before := w.stamp()
	if !before.ok {
		return refuse(protocol.RootsEditStatus_Refused, "roots file %s: %s", w.Path, before.err)
	}
	data, err := w.Read(w.Path)
	if err != nil {
		return refuse(protocol.RootsEditStatus_Refused, "roots file %s: %v", w.Path, err)
	}
	cur, err := ParseRootsConfig(data)
	if err != nil {
		return refuse(protocol.RootsEditStatus_Refused, "%s does not read, and is left as it is: %v", w.Path, err)
	}
	if !cur.RemoteEdit {
		return refuse(protocol.RootsEditStatus_NotEditable,
			"this runner does not take edits; to allow them, put \"remote_edit\": true at the top level of %s on its machine (reread within seconds, no restart)", w.Path)
	}
	next, root, err := applyRootsEdit(cur, e)
	if err != nil {
		return refuse(protocol.RootsEditStatus_Refused, "%v", err)
	}
	out := MarshalRootsConfig(next)
	// What is written is what a reread and the next start will read: the
	// file's own checks, on the bytes themselves.
	back, err := ParseRootsConfig(out)
	if err != nil {
		return refuse(protocol.RootsEditStatus_Refused, "%v", err)
	}
	if !bytes.Equal(MarshalRootsConfig(back), out) {
		return refuse(protocol.RootsEditStatus_Refused, "the changed file would not read back as written; nothing was changed")
	}
	after, err := w.replaceFile(out, before)
	if err != nil {
		return refuse(protocol.RootsEditStatus_Refused, "%s was not changed: %v", w.Path, err)
	}
	w.applied, w.last = after, after // this change is not the next poll's

	old, _ := LookupRoot(cur.Roots, root.Path)
	w.Logger.Warn("roots file edited", "path", w.Path, "op", e.Op.String(), "by", by, "root", root.Path,
		"worktree", root.Worktree, "inject", root.Inject, "worktree_before", old.Worktree, "inject_before", old.Inject,
		"max_tasks", next.MaxTasks, "max_tasks_before", cur.MaxTasks,
		"file_and_forward_routes", next.DataRoutes.String(), "file_and_forward_routes_before", cur.DataRoutes.String())
	w.apply(next)

	var res protocol.RootsEditResult
	res.Status = protocol.RootsEditStatus_Done
	res.Mode.SetNoWorktree(!root.Worktree)
	res.Mode.SetInject(root.Inject)
	res.MaxTasks = uint16(w.State.Load().MaxTasks)
	res.SetPath([]byte(root.Path))
	return res
}

// replaceFile puts data in the roots file's place by a rename, so a reader
// sees the old file or the new one. A symlink stays, and what it names is
// replaced. It refuses when the file is no longer as before saw it. The stamp
// returned is the new file's, taken before the rename: a save by hand right
// after it then still reads as a change.
func (w *RootsWatcher) replaceFile(data []byte, before fileStamp) (fileStamp, error) {
	target, err := filepath.EvalSymlinks(w.Path)
	if err != nil {
		return fileStamp{}, err
	}
	fi, err := os.Stat(target)
	if err != nil {
		return fileStamp{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".roots-edit-*.tmp")
	if err != nil {
		return fileStamp{}, err
	}
	renamed := false
	defer func() {
		if !renamed {
			os.Remove(tmp.Name())
		}
	}()
	_, werr := tmp.Write(data)
	if werr == nil {
		werr = tmp.Sync()
	}
	if err := errors.Join(werr, tmp.Close()); err != nil {
		return fileStamp{}, err
	}
	if err := os.Chmod(tmp.Name(), fi.Mode().Perm()); err != nil {
		return fileStamp{}, err
	}
	nfi, err := os.Stat(tmp.Name()) // after the close: Windows may set the time there
	if err != nil {
		return fileStamp{}, err
	}
	if now := w.stamp(); now != before {
		return fileStamp{}, errors.New("somebody else changed it meanwhile; look at it and try again")
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return fileStamp{}, err
	}
	renamed = true
	return fileStamp{ok: true, mod: nfi.ModTime(), size: nfi.Size()}, nil
}

// rootsEditRefusal is an answer that changed nothing, its reason cut to what
// one datagram holds.
func rootsEditRefusal(st protocol.RootsEditStatus, msg string) protocol.RootsEditResult {
	if len(msg) > protocol.MaxRootsEditMessageLen {
		const more = "…"
		msg = strings.ToValidUTF8(msg[:protocol.MaxRootsEditMessageLen-len(more)], "") + more
	}
	res := protocol.RootsEditResult{Status: st}
	res.SetMessage([]byte(msg))
	return res
}

// handleEditRoots answers an edit_roots on the connection it came on, never on
// a later one: the server takes the answer from no other, and one sent before
// that connection's hello is answered would close it.
func (s *Session) handleEditRoots(req *protocol.EditRootsRequest) {
	var res protocol.RootsEditResult
	if s.rootsWatcher == nil {
		res = rootsEditRefusal(protocol.RootsEditStatus_NotEditable,
			"this runner was not started with --roots-file, so there is no file to change; its roots are its --roots flag")
	} else {
		res = s.rootsWatcher.Edit(req.Edit, string(req.By))
	}
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RootsEdited}
	m.SetRootsEdited(protocol.RootsEdited{RequestId: req.RequestId, Result: res})
	data, err := m.Append([]byte{byte(appwire.AppKind_RunnerControl)})
	if err == nil {
		err = sendControlOn(s.Sender, data)
	}
	if err != nil {
		s.logger().Warn("roots file edit: not answered", "status", res.Status.String(), "err", err)
	}
}
