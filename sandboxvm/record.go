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
	"path/filepath"
	"strings"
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
}

// Record is the worktree at copy-in, keyed by Entry.Path.
type Record map[string]Entry

// skipName reports a path component the sync never carries: .git, at the top
// (a linked worktree's file) or in a nested repository.
func skipName(name string) bool { return name == ".git" }

// BuildRecord walks root and records its regular files and symlinks, skipping
// .git and special files (fifos, sockets, devices), which are never synced.
func BuildRecord(root string) (Record, error) {
	rec := Record{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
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
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		e, ok, err := entryFor(path, filepath.ToSlash(rel), true)
		if err != nil || !ok {
			return err
		}
		rec[e.Path] = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rec, nil
}

// entryFor describes the file at path; ok is false for special files.
func entryFor(path, rel string, hash bool) (Entry, bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return Entry{}, false, err
	}
	e := Entry{Path: rel, Mode: uint32(fi.Mode().Perm()), MtimeNs: fi.ModTime().Truncate(time.Second).UnixNano()}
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
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ChangedPaths compares root against the copy-in record, for the guest: a
// file or symlink is changed when it is new or its size, mode, link target
// or mtime (to the second) differs; a directory is changed when no recorded
// path lies under it (a new directory the sync must create, empty or not).
// deleted lists recorded paths that are gone.
func ChangedPaths(root string, rec Record) (changed, deleted []string, err error) {
	dirs := map[string]bool{}
	for p := range rec {
		for d := filepath.Dir(filepath.FromSlash(p)); d != "."; d = filepath.Dir(d) {
			dirs[filepath.ToSlash(d)] = true
		}
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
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
			return nil
		}
		e, ok, err := entryFor(path, rel, false)
		if err != nil || !ok {
			return err
		}
		old, had := rec[rel]
		if !had || old.Size != e.Size || old.Mode != e.Mode || old.Link != e.Link || old.MtimeNs != e.MtimeNs {
			changed = append(changed, rel)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	for p := range rec {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); errors.Is(err, fs.ErrNotExist) {
			deleted = append(deleted, p)
		} else if err != nil {
			return nil, nil, err
		}
	}
	return changed, deleted, nil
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
