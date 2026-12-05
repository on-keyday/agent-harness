// Package sandboxvm holds what the Firecracker runtime's host side
// (cmd/sandbox-vm) and guest side (cmd/sandbox-vm-init) share: the copy-in
// record of the task's worktree, the receiver that turns the guest's changes
// back into host files, and the vsock frames between the two. Design:
// docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md.
package sandboxvm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Entry is one file or symlink of the worktree as it was copied in. Path is
// relative and slash-separated. MtimeNs is whole seconds: the disk image keeps
// no finer mtime (mkfs.ext4 -d, measured), and the guest compares against it.
type Entry struct {
	Path    string `json:"path"`
	Mode    uint32 `json:"mode"`
	Size    int64  `json:"size"`
	MtimeNs int64  `json:"mtime_ns"`
	SHA256  string `json:"sha256,omitempty"`
	Link    string `json:"link,omitempty"`
	// CtimeNs is set by the guest's own baseline (Note), never by the
	// copy-in: a same-size rewrite that restores its mtime (npm's fixed
	// mtime, cp -p, tar x) still moves it (final review of stage 3, I-3).
	CtimeNs int64 `json:"ctime_ns,omitempty"`
}

// Record is the worktree at copy-in, keyed by Entry.Path.
type Record map[string]Entry

// skipName reports a path component the sync never carries: .git, at the top
// (a linked worktree's file) or in a nested repository.
func skipName(name string) bool { return name == ".git" }

// BuildRecord is BuildRecordSkipping without the list of skipped paths.
func BuildRecord(root string) (Record, error) {
	rec, _, err := BuildRecordSkipping(root)
	return rec, err
}

// BuildRecordSkipping walks root and records its regular files and symlinks,
// skipping .git and special files (fifos, sockets, devices), which are never
// synced, and entries it may not read, which it returns (sorted) for the log.
func BuildRecordSkipping(root string) (Record, []string, error) {
	rec := Record{}
	var skipped []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) && path != root {
				skipped = append(skipped, rel)
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return err
		}
		if path == root {
			return nil
		}
		if skipName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		e, ok, err := entryFor(path, rel, true)
		if errors.Is(err, fs.ErrPermission) {
			skipped = append(skipped, rel)
			return nil
		}
		if err != nil || !ok {
			return err
		}
		rec[e.Path] = e
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(skipped)
	return rec, skipped, nil
}

// entryFor describes the file at path; ok is false for special files.
func entryFor(path, rel string, hash bool) (Entry, bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return Entry{}, false, err
	}
	e := Entry{Path: rel, Mode: uint32(fi.Mode().Perm()), MtimeNs: fi.ModTime().Truncate(time.Second).UnixNano()}
	if !hash {
		// Not the copy-in (which hashes): a ctime of the host's would never
		// match the guest's disk.
		e.CtimeNs = ctimeNs(fi)
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		if e.Link, err = os.Readlink(path); err != nil {
			return Entry{}, false, err
		}
	case fi.Mode().IsRegular():
		e.Size = fi.Size()
		if hash {
			if e.SHA256, err = fileHash(path); err != nil {
				return Entry{}, false, err
			}
		}
	default:
		return Entry{}, false, nil
	}
	return e, true, nil
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return hashReader(f)
}

func hashReader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// recordedDirs is every directory a recorded path lies under.
func recordedDirs(rec Record) map[string]bool {
	dirs := map[string]bool{}
	for p := range rec {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return dirs
}

// ChangedPaths compares root against the copy-in record, for the guest: a
// file or symlink is changed when it is new or its size, mode, link target
// or mtime (to the second) differs; a directory is changed when no recorded
// path lies under it (a new directory the sync must create, empty or not).
// deleted lists recorded paths that are gone, or that are now a directory
// (such a path is then both deleted and changed). Send deleted first, in
// SortDeletes order, then changed, sorted.
func ChangedPaths(root string, rec Record) (changed, deleted []string, err error) {
	dirs := recordedDirs(rec)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path != root {
			return nil // gone during the walk (the agent still deleting)
		}
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if skipName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if !dirs[rel] {
				changed = append(changed, rel)
			}
			if _, was := rec[rel]; was {
				deleted = append(deleted, rel)
			}
			return nil
		}
		e, ok, err := entryFor(path, rel, false)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !ok {
			return err
		}
		old, had := rec[rel]
		if !had || old.Size != e.Size || old.Mode != e.Mode || old.Link != e.Link || old.MtimeNs != e.MtimeNs ||
			(old.CtimeNs != 0 && old.CtimeNs != e.CtimeNs) {
			changed = append(changed, rel)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	for p := range rec {
		_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		// ENOTDIR: a parent became a file.
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) { //nolint:syscallerrno ChangedPaths runs only in the Linux guest and the Linux rescue
			deleted = append(deleted, p)
		} else if err != nil {
			return nil, nil, err
		}
	}
	return changed, deleted, nil
}

// SortDeletes orders deleted paths deepest first, so a directory's contents
// go before it.
func SortDeletes(deleted []string) []string {
	out := append([]string(nil), deleted...)
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}

// underAny reports whether rel is one of dirs or lies under one of them,
// whole components only.
func underAny(rel string, dirs []string) bool {
	for _, d := range dirs {
		d = strings.Trim(filepath.ToSlash(d), "/")
		if rel == d || strings.HasPrefix(rel, d+"/") {
			return true
		}
	}
	return false
}

// Note refreshes rel's entry from the disk under root, without a hash: the
// guest's baseline after it sent the path whole (live sync, stage 3). A path
// that is gone, or no longer a file or symlink, leaves the record.
func (r Record) Note(root, rel string) error {
	e, ok, err := entryFor(filepath.Join(root, filepath.FromSlash(rel)), rel, false)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !ok) {
		delete(r, rel)
		return nil
	}
	if err != nil {
		return err
	}
	r[rel] = e
	return nil
}
