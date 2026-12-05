//go:build unix

package sandboxvm

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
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

// entryCost is what each created entry (file, directory, symlink) is charged
// against Limit besides its bytes, so a stream of empty entries cannot fill
// the host's disk or inodes either.
const entryCost = 4096

// Receiver applies the guest's changes to the host worktree. The guest is
// not trusted: every path goes through ValidatePath, symlink targets must
// stay inside, nothing is read through a link, and Limit bounds what one run
// may create. A host entry that changed since copy-in (content, mode, link,
// type) is never overwritten (spec D7). Writable, when set, lists the
// directories, relative to Worktree, a change may touch. One goroutine calls
// it; Close drops what an interrupted stream left half-written.
type Receiver struct {
	Worktree string
	Record   Record
	Writable []string
	Limit    int64
	Log      func(format string, args ...any)
	// RecordPath, when set, is where SaveRecord keeps the moving record at
	// each live round (the reaper's rescue reads it).
	RecordPath string

	received   int64
	partial    map[string]*partialFile
	recordDirs map[string]bool
	// Live sync (stage 3): what each path's last accepted version is
	// charged, so a path sent again replaces its charge; the paths whose
	// conflict was already logged.
	charged    map[string]int64
	pending    map[string]int64 // the version in flight's charge, until it is settled or forgotten
	conflicted map[string]bool
	madeDirs   map[string]bool // directories this receiver made: a guest delete removes them once empty
	dirty      bool            // Record changed since SaveRecord
}

type partialFile struct {
	f      *os.File
	next   int64
	total  int64
	mode   uint32
	failed bool
}

// ValidatePath checks a guest-supplied relative path: plain and local (no
// .., not absolute, not empty, already clean), no .git component, no
// non-directory (a symlink included) on the way, and inside writable when set.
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

// symlinkTargetOK reports whether a link at rel to target stays inside the
// worktree whatever the links it passes through: target is clean and
// relative, its `..` steps come first and climb no higher than rel's own
// directory (whose components ValidatePath found to be real directories),
// and it names no .git. Descending from there with no later `..` cannot leave
// the tree, inductively over the links this receiver itself creates.
func symlinkTargetOK(rel, target string) error {
	if target == "" || path.IsAbs(target) || path.Clean(target) != target {
		return fmt.Errorf("link target %q is not a clean relative path", target)
	}
	up, descending := 0, false
	for _, c := range strings.Split(target, "/") {
		switch {
		case c == "..":
			if descending {
				return fmt.Errorf("link target %q climbs after descending", target)
			}
			up++
		case skipName(c):
			return fmt.Errorf("link target %q names .git", target)
		default:
			descending = true
		}
	}
	depth := 0
	if d := path.Dir(rel); d != "." {
		depth = strings.Count(d, "/") + 1
	}
	if up > depth {
		return fmt.Errorf("link target %q leaves the worktree", target)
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

// conflict keeps the host's copy and logs it, once per path: under live
// sync the guest may send the path again every round.
func (r *Receiver) conflict(rel string) (Outcome, error) {
	if !r.conflicted[rel] {
		if r.conflicted == nil {
			r.conflicted = map[string]bool{}
		}
		r.conflicted[rel] = true
		r.logf("sync: conflict %s: changed on the host since the guest's copy; the host's copy is kept", rel)
	}
	return Conflict, nil
}

// charge counts n bytes of rel's version in flight against Limit; false
// once it is exceeded. The bytes stay counted when that version is refused:
// only a version that replaced what the host held (settle) or a removal
// (release) frees bytes, so refused entries cannot be traded for room
// (review of stage 3, I3).
func (r *Receiver) charge(rel string, n int64) bool {
	if r.pending == nil {
		r.pending = map[string]int64{}
	}
	r.pending[rel] += n
	r.received += n
	// Admitted without rel's own earlier version, which this one replaces:
	// both are on the host only until the rename, and only one file is in
	// flight at a time (final review of stage 3, I-1).
	return r.Limit <= 0 || r.received-r.charged[rel] <= r.Limit
}

// chargeFixed counts n bytes that stay counted for the run (a directory).
func (r *Receiver) chargeFixed(n int64) bool {
	r.received += n
	return r.Limit <= 0 || r.received <= r.Limit
}

// settle makes rel's version in flight the one the host holds: the version
// it replaced stops counting.
func (r *Receiver) settle(rel string) {
	if r.charged == nil {
		r.charged = map[string]int64{}
	}
	r.received -= r.charged[rel]
	r.charged[rel] = r.pending[rel]
	delete(r.pending, rel)
}

// forget drops rel's version in flight and frees its bytes: it never
// reached the host (its temp file is gone), so a refused or conflicting
// version cannot fill the limit (final review of stage 3, I-1).
func (r *Receiver) forget(rel string) {
	r.received -= r.pending[rel]
	delete(r.pending, rel)
}

// release frees what the host held for rel: it is gone.
func (r *Receiver) release(rel string) {
	r.received -= r.charged[rel]
	delete(r.charged, rel)
}

// copyInDirs fixes the directories that existed at copy-in before the
// record starts moving with the guest's writes (live sync): Delete removes
// only those once they are empty.
func (r *Receiver) copyInDirs() {
	if r.recordDirs == nil {
		r.recordDirs = recordedDirs(r.Record)
	}
}

func (r *Receiver) overLimit(rel string) (Outcome, error) {
	return r.refuse(rel, fmt.Errorf("the run's sync byte limit (%d) is reached", r.Limit))
}

func (r *Receiver) host(rel string) string { return filepath.Join(r.Worktree, filepath.FromSlash(rel)) }

// hashNoFollow hashes a regular file without following a final symlink.
func hashNoFollow(p string) (string, error) {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(fd), p)
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", p)
	}
	return hashReader(f)
}

// unchangedOnHost reports whether the host still holds what copy-in recorded
// for rel (nothing, when rel was not recorded): same type, link target, or
// mode and content.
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
		if fi.Size() != old.Size || uint32(fi.Mode().Perm()) != old.Mode {
			return false, nil
		}
		// What this receiver wrote carries its exact mtime: unchanged since
		// then without reading it, which a mode-000 file would not allow
		// (final review of stage 3, C-1).
		if old.MtimeNs != 0 && fi.ModTime().UnixNano() == old.MtimeNs {
			return true, nil
		}
		h, err := hashNoFollow(r.host(rel))
		if errors.Is(err, fs.ErrPermission) {
			return false, nil // cannot tell: kept, as a host change would be
		}
		return err == nil && h == old.SHA256, err
	}
	return false, nil
}

// File takes one chunk of a regular file; the file is applied when the last
// chunk (offset+len(data) == total) arrives. The guest sends one file at a
// time, in order; a second file opened before the first is complete is
// refused.
func (r *Receiver) File(rel string, mode uint32, offset, total int64, data []byte) (Outcome, error) {
	r.copyInDirs()
	if r.partial == nil {
		r.partial = map[string]*partialFile{}
	}
	p := r.partial[rel]
	if p != nil && offset == 0 {
		// The same file again from its start: the guest gave up the earlier
		// send (torn in a live round, review of stage 3, C1).
		r.drop(rel, p)
		p = nil
	}
	if p == nil {
		if offset != 0 {
			return Refused, fmt.Errorf("sync: %s starts at offset %d", rel, offset)
		}
		// Another file left incomplete was given up the same way.
		for other, q := range r.partial {
			r.drop(other, q)
		}
		p = &partialFile{total: total, mode: mode}
		r.partial[rel] = p
		var out Outcome
		switch err := ValidatePath(r.Worktree, rel, r.Writable); {
		case err != nil:
			out, _ = r.refuse(rel, err)
		case !r.charge(rel, entryCost+int64(len(rel))):
			out, _ = r.overLimit(rel)
		default:
			dir := filepath.Dir(r.host(rel))
			over, err := r.makeParents(rel)
			if err != nil {
				return r.abandon(rel, p, err)
			}
			if over {
				out, _ = r.overLimit(rel)
				break
			}
			f, err := os.CreateTemp(dir, ".sandboxvm-sync-*")
			if err != nil {
				return r.abandon(rel, p, err)
			}
			p.f = f
		}
		if p.f == nil {
			r.forget(rel)
			p.failed = true
			r.swallow(rel, p, offset, data)
			return out, nil
		}
	}
	if p.failed {
		r.swallow(rel, p, offset, data)
		return Refused, nil
	}
	if offset != p.next || offset+int64(len(data)) > p.total {
		return r.abandon(rel, p, fmt.Errorf("sync: %s chunk at %d, expected %d of %d", rel, offset, p.next, p.total))
	}
	if !r.charge(rel, int64(len(data))) {
		r.drop(rel, p)
		r.forget(rel)
		p = &partialFile{failed: true, total: p.total}
		r.partial[rel] = p
		r.swallow(rel, p, offset, data)
		return r.overLimit(rel)
	}
	if _, err := p.f.Write(data); err != nil {
		return r.abandon(rel, p, err)
	}
	p.next += int64(len(data))
	if p.next < p.total {
		return Written, nil
	}
	delete(r.partial, rel)
	return r.commitFile(rel, p)
}

// swallow takes the chunks of a file already refused, so the stream stays in
// step; the file is forgotten once its last chunk is in.
func (r *Receiver) swallow(rel string, p *partialFile, offset int64, data []byte) {
	p.next = offset + int64(len(data))
	if p.next >= p.total {
		delete(r.partial, rel)
	}
}

func (r *Receiver) abandon(rel string, p *partialFile, err error) (Outcome, error) {
	r.drop(rel, p)
	r.logf("sync: refused %s: %v", rel, err)
	return Refused, err
}

func (r *Receiver) drop(rel string, p *partialFile) {
	r.forget(rel)
	if p.f != nil {
		name := p.f.Name()
		p.f.Close()
		os.Remove(name)
	}
	delete(r.partial, rel)
}

// Close drops every half-received file (a hangup or a dead guest mid-file),
// so no temp file stays in the worktree.
func (r *Receiver) Close() {
	for rel, p := range r.partial {
		r.drop(rel, p)
	}
}

func (r *Receiver) commitFile(rel string, p *partialFile) (out Outcome, err error) {
	tmp := p.f.Name()
	defer os.Remove(tmp)
	defer func() {
		if out == Written && err == nil {
			r.settle(rel)
		} else {
			r.forget(rel)
		}
	}()
	if err := p.f.Close(); err != nil {
		return Refused, err
	}
	same, err := r.unchangedOnHost(rel)
	if err != nil {
		return Refused, err
	}
	if !same {
		// New on both sides with identical content is not a conflict. Only a
		// regular file of the same size is compared, never through a link.
		if _, had := r.Record[rel]; !had {
			if fi, err := os.Lstat(r.host(rel)); err == nil && fi.Mode().IsRegular() && fi.Size() == p.total {
				a, aerr := hashNoFollow(tmp)
				b, berr := hashNoFollow(r.host(rel))
				if aerr == nil && berr == nil && a == b {
					r.note(Entry{Path: rel, Mode: uint32(fi.Mode().Perm()), Size: fi.Size(), SHA256: a, MtimeNs: fi.ModTime().UnixNano()})
					return Written, nil
				}
			}
		}
		return r.conflict(rel)
	}
	// Hashed before the chmod: the guest may make it unreadable (C-1).
	sum, err := hashNoFollow(tmp)
	if err != nil {
		return Refused, err
	}
	if err := os.Chmod(tmp, fs.FileMode(p.mode&0o777)); err != nil {
		return Refused, err
	}
	if err := os.Rename(tmp, r.host(rel)); err != nil {
		return Refused, err
	}
	// The baseline moves to what was written (live sync, stage 3), with the
	// file's exact mtime for unchangedOnHost.
	e := Entry{Path: rel, Mode: p.mode & 0o777, Size: p.total, SHA256: sum}
	if fi, err := os.Lstat(r.host(rel)); err == nil {
		e.MtimeNs = fi.ModTime().UnixNano()
	}
	r.note(e)
	return Written, nil
}

// Symlink applies a symlink whose target stays inside the worktree
// (symlinkTargetOK); any other target is refused.
func (r *Receiver) Symlink(rel, target string) (Outcome, error) {
	r.copyInDirs()
	if err := ValidatePath(r.Worktree, rel, r.Writable); err != nil {
		return r.refuse(rel, err)
	}
	if err := symlinkTargetOK(rel, target); err != nil {
		return r.refuse(rel, err)
	}
	if !r.charge(rel, entryCost+int64(len(rel)+len(target))) {
		r.forget(rel)
		return r.overLimit(rel)
	}
	settled := false
	defer func() {
		if !settled {
			r.forget(rel)
		}
	}()
	same, err := r.unchangedOnHost(rel)
	if err != nil {
		return Refused, err
	}
	if !same {
		if cur, err := os.Readlink(r.host(rel)); err == nil && cur == target {
			r.note(Entry{Path: rel, Link: target})
			r.settle(rel)
			settled = true
			return Written, nil
		}
		return r.conflict(rel)
	}
	dir := filepath.Dir(r.host(rel))
	if over, err := r.makeParents(rel); err != nil {
		return Refused, err
	} else if over {
		return r.overLimit(rel)
	}
	var tmp string
	for i := 0; ; i++ {
		var b [8]byte
		rand.Read(b[:])
		tmp = filepath.Join(dir, ".sandboxvm-link-"+hex.EncodeToString(b[:]))
		err := os.Symlink(target, tmp)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || i > 8 {
			return Refused, err
		}
	}
	if err := os.Rename(tmp, r.host(rel)); err != nil {
		os.Remove(tmp)
		return Refused, err
	}
	r.note(Entry{Path: rel, Link: target})
	r.settle(rel)
	settled = true
	return Written, nil
}

// Dir creates a directory the guest made, with its mode (owner rwx kept, so
// what the guest puts in it can still be written).
func (r *Receiver) Dir(rel string, mode uint32) (Outcome, error) {
	r.copyInDirs()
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
	if over, err := r.makeParents(rel); err != nil {
		return Refused, err
	} else if over {
		return r.overLimit(rel)
	}
	if !r.chargeFixed(entryCost + int64(len(rel))) {
		return r.overLimit(rel)
	}
	if err := os.Mkdir(r.host(rel), 0o755); err != nil {
		return Refused, err
	}
	r.made(rel)
	if err := os.Chmod(r.host(rel), fs.FileMode(mode&0o777|0o700)); err != nil {
		return Refused, err
	}
	return Written, nil
}

// Delete removes a recorded path the guest deleted, unless the host's copy
// changed since copy-in, then each parent directory that existed at copy-in
// and is now empty (so the guest can put a file where a directory was).
func (r *Receiver) Delete(rel string) (Outcome, error) {
	r.copyInDirs()
	if err := ValidatePath(r.Worktree, rel, r.Writable); err != nil {
		return r.refuse(rel, err)
	}
	fi, err := os.Lstat(r.host(rel))
	if errors.Is(err, fs.ErrNotExist) {
		r.unnote(rel)
		r.release(rel)
		delete(r.madeDirs, rel)
		return Written, nil
	}
	if err == nil && fi.IsDir() && r.madeDirs[rel] {
		// A directory this receiver made, gone in the guest (its contents
		// were deleted before it): removed when empty, so a file can take
		// its name (final review of stage 3, I-2).
		if err := os.Remove(r.host(rel)); err != nil {
			return r.conflict(rel)
		}
		delete(r.madeDirs, rel)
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
	if err := os.Remove(r.host(rel)); err != nil {
		return Refused, err
	}
	r.unnote(rel)
	r.release(rel)
	for d := path.Dir(rel); d != "." && r.recordDirs[d]; d = path.Dir(d) {
		if os.Remove(r.host(d)) != nil {
			break // not empty, or not a directory any more
		}
	}
	return Written, nil
}

// SaveRecord writes the moving record (what the host now holds of each path
// the guest synced) to path, atomically, so the reaper's rescue compares
// against it rather than against the copy-in (review of stage 3, I5).
func (r *Receiver) SaveRecord(path string) error {
	if !r.dirty {
		return nil // nothing moved since the last save (final review, M-a)
	}
	b, err := json.Marshal(r.Record)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	r.dirty = false
	return nil
}

// note and unnote move the record (and mark it for SaveRecord).
func (r *Receiver) note(e Entry) { r.Record[e.Path] = e; r.dirty = true }

func (r *Receiver) unnote(rel string) {
	if _, ok := r.Record[rel]; ok {
		delete(r.Record, rel)
		r.dirty = true
	}
}

func (r *Receiver) made(rel string) {
	if r.madeDirs == nil {
		r.madeDirs = map[string]bool{}
	}
	r.madeDirs[rel] = true
}

// makeParents creates rel's missing parent directories one by one, each
// counted against the limit for good and remembered as made, so a guest
// writing and deleting deep files cannot leave unbounded directories behind
// (final review of stage 3, C-2). over reports the limit reached.
func (r *Receiver) makeParents(rel string) (over bool, err error) {
	parts := strings.Split(rel, "/")
	for i := 1; i < len(parts); i++ {
		d := strings.Join(parts[:i], "/")
		fi, err := os.Lstat(r.host(d))
		if err == nil {
			if !fi.IsDir() {
				return false, fmt.Errorf("%s is not a directory", d)
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		if !r.chargeFixed(entryCost + int64(len(d))) {
			return true, nil
		}
		if err := os.Mkdir(r.host(d), 0o755); err != nil {
			return false, err
		}
		r.made(d)
	}
	return false, nil
}
