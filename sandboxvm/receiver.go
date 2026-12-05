package sandboxvm

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Outcome is what the receiver did with one change from the guest.
type Outcome int

const (
	Written  Outcome = iota // applied (or already so on the host)
	Conflict                // the host's copy changed since copy-in: kept, logged
	Refused                 // not allowed (path, link target, byte limit): logged
)

func (o Outcome) String() string {
	return [...]string{"written", "conflict", "refused"}[o]
}

// Receiver applies the guest's changes to the host worktree. A host file
// that changed since copy-in is never overwritten (spec D7); paths are
// checked by ValidatePath; Limit bounds the bytes taken in one run. Writable,
// when set, lists the directories (relative to Worktree) a change may touch.
type Receiver struct {
	Worktree string
	Record   Record
	Writable []string
	Limit    int64
	Log      func(format string, args ...any)

	received int64
	partial  map[string]*partialFile
}

type partialFile struct {
	f      *os.File
	next   int64
	total  int64
	mode   uint32
	failed bool
}

// ValidatePath checks a guest-supplied relative path: local (no .., not
// absolute, not empty), no .git component, no symlinked directory on the way
// (which could lead out of the worktree), and inside writable when set.
func ValidatePath(worktree, rel string, writable []string) error {
	if rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) || path.Clean(rel) != rel {
		return fmt.Errorf("%q is not a plain relative path", rel)
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if skipName(p) {
			return fmt.Errorf("%q is under .git", rel)
		}
	}
	if len(writable) > 0 && !underAny(rel, writable) {
		return fmt.Errorf("%q is outside the writable directories", rel)
	}
	dir := worktree
	for _, p := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, p)
		fi, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%q passes through %s, which is not a directory", rel, dir)
		}
	}
	return nil
}

func (r *Receiver) logf(format string, args ...any) {
	if r.Log != nil {
		r.Log(format, args...)
	}
}

func (r *Receiver) refuse(rel string, err error) (Outcome, error) {
	r.logf("sync: refused %s: %v", rel, err)
	return Refused, nil
}

func (r *Receiver) host(rel string) string { return filepath.Join(r.Worktree, filepath.FromSlash(rel)) }

// unchangedOnHost reports whether the host still holds what copy-in recorded
// for rel (nothing, when rel was not recorded).
func (r *Receiver) unchangedOnHost(rel string) (bool, error) {
	old, had := r.Record[rel]
	fi, err := os.Lstat(r.host(rel))
	if errors.Is(err, fs.ErrNotExist) {
		return !had, nil
	}
	if err != nil {
		return false, err
	}
	if !had {
		return false, nil
	}
	switch {
	case old.Link != "":
		if fi.Mode()&fs.ModeSymlink == 0 {
			return false, nil
		}
		target, err := os.Readlink(r.host(rel))
		return err == nil && target == old.Link, err
	case fi.Mode().IsRegular():
		if fi.Size() != old.Size {
			return false, nil
		}
		h, err := fileHash(r.host(rel))
		return err == nil && h == old.SHA256, err
	}
	return false, nil
}

func (r *Receiver) conflict(rel string) (Outcome, error) {
	r.logf("sync: conflict %s: changed on the host since copy-in; the host's copy is kept", rel)
	return Conflict, nil
}

// File takes one chunk of a regular file; the file is applied when the last
// chunk (offset+len(data) == total) arrives. Chunks of one file arrive in
// order.
func (r *Receiver) File(rel string, mode uint32, offset, total int64, data []byte) (Outcome, error) {
	if r.partial == nil {
		r.partial = map[string]*partialFile{}
	}
	p := r.partial[rel]
	if p == nil {
		if offset != 0 {
			return Refused, fmt.Errorf("sync: %s starts at offset %d", rel, offset)
		}
		if err := ValidatePath(r.Worktree, rel, r.Writable); err != nil {
			p = &partialFile{failed: true, total: total}
			r.partial[rel] = p
			out, _ := r.refuse(rel, err)
			return r.finishFailed(rel, p, offset, data, out)
		}
		dir := filepath.Dir(r.host(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return Refused, err
		}
		f, err := os.CreateTemp(dir, ".sandboxvm-sync-*")
		if err != nil {
			return Refused, err
		}
		p = &partialFile{f: f, total: total, mode: mode}
		r.partial[rel] = p
	}
	if p.failed {
		return r.finishFailed(rel, p, offset, data, Refused)
	}
	if offset != p.next || offset+int64(len(data)) > p.total {
		r.drop(rel, p)
		return Refused, fmt.Errorf("sync: %s chunk at %d, expected %d of %d", rel, offset, p.next, p.total)
	}
	r.received += int64(len(data))
	if r.Limit > 0 && r.received > r.Limit {
		r.drop(rel, p)
		r.partial[rel] = &partialFile{failed: true, total: p.total, next: offset + int64(len(data))}
		out, _ := r.refuse(rel, fmt.Errorf("the run's sync byte limit (%d) is reached", r.Limit))
		return r.finishFailed(rel, r.partial[rel], offset+int64(len(data)), nil, out)
	}
	if _, err := p.f.Write(data); err != nil {
		r.drop(rel, p)
		return Refused, err
	}
	p.next += int64(len(data))
	if p.next < p.total {
		return Written, nil
	}
	delete(r.partial, rel)
	return r.commitFile(rel, p)
}

// finishFailed swallows the chunks of a file already refused, so the stream
// stays in step; the outcome is reported once, on the first chunk.
func (r *Receiver) finishFailed(rel string, p *partialFile, offset int64, data []byte, out Outcome) (Outcome, error) {
	p.next = offset + int64(len(data))
	if p.next >= p.total {
		delete(r.partial, rel)
	}
	return out, nil
}

func (r *Receiver) drop(rel string, p *partialFile) {
	if p.f != nil {
		name := p.f.Name()
		p.f.Close()
		os.Remove(name)
	}
	delete(r.partial, rel)
}

func (r *Receiver) commitFile(rel string, p *partialFile) (Outcome, error) {
	tmp := p.f.Name()
	defer os.Remove(tmp)
	if err := p.f.Close(); err != nil {
		return Refused, err
	}
	same, err := r.unchangedOnHost(rel)
	if err != nil {
		return Refused, err
	}
	if !same {
		// New on both sides with identical content is not a conflict.
		if _, had := r.Record[rel]; !had {
			if a, aerr := os.ReadFile(tmp); aerr == nil {
				if b, berr := os.ReadFile(r.host(rel)); berr == nil && bytes.Equal(a, b) {
					return Written, nil
				}
			}
		}
		return r.conflict(rel)
	}
	if err := os.Chmod(tmp, fs.FileMode(p.mode&0o777)); err != nil {
		return Refused, err
	}
	if err := os.Rename(tmp, r.host(rel)); err != nil {
		return Refused, err
	}
	return Written, nil
}

// Symlink applies a symlink whose target is relative and stays inside the
// worktree; any other target is refused.
func (r *Receiver) Symlink(rel, target string) (Outcome, error) {
	if err := ValidatePath(r.Worktree, rel, r.Writable); err != nil {
		return r.refuse(rel, err)
	}
	resolved := path.Join(path.Dir(rel), target)
	if target == "" || path.IsAbs(target) || !filepath.IsLocal(filepath.FromSlash(resolved)) {
		return r.refuse(rel, fmt.Errorf("link target %q leaves the worktree", target))
	}
	same, err := r.unchangedOnHost(rel)
	if err != nil {
		return Refused, err
	}
	if !same {
		if cur, err := os.Readlink(r.host(rel)); err == nil && cur == target {
			return Written, nil
		}
		return r.conflict(rel)
	}
	if err := os.MkdirAll(filepath.Dir(r.host(rel)), 0o755); err != nil {
		return Refused, err
	}
	tmp := filepath.Join(filepath.Dir(r.host(rel)), ".sandboxvm-link-"+path.Base(rel))
	os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return Refused, err
	}
	if err := os.Rename(tmp, r.host(rel)); err != nil {
		os.Remove(tmp)
		return Refused, err
	}
	return Written, nil
}

// Dir creates a directory the guest made (with its mode, when new).
func (r *Receiver) Dir(rel string, mode uint32) (Outcome, error) {
	if err := ValidatePath(r.Worktree, rel, r.Writable); err != nil {
		return r.refuse(rel, err)
	}
	fi, err := os.Lstat(r.host(rel))
	if err == nil {
		if fi.IsDir() {
			return Written, nil
		}
		return r.conflict(rel)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return Refused, err
	}
	if err := os.MkdirAll(r.host(rel), 0o755); err != nil {
		return Refused, err
	}
	return Written, os.Chmod(r.host(rel), fs.FileMode(mode&0o777))
}

// Delete removes a recorded path the guest deleted, unless the host's copy
// changed since copy-in.
func (r *Receiver) Delete(rel string) (Outcome, error) {
	if err := ValidatePath(r.Worktree, rel, r.Writable); err != nil {
		return r.refuse(rel, err)
	}
	if _, err := os.Lstat(r.host(rel)); errors.Is(err, fs.ErrNotExist) {
		return Written, nil
	}
	if _, had := r.Record[rel]; !had {
		return r.conflict(rel)
	}
	same, err := r.unchangedOnHost(rel)
	if err != nil {
		return Refused, err
	}
	if !same {
		return r.conflict(rel)
	}
	return Written, os.Remove(r.host(rel))
}
