// Package datadir is how the server touches files under its data directory.
//
// A File is a name below one directory, and every operation on it goes through
// an os.Root opened on that directory: neither a ".." nor a symlink in the name
// can lead out of it. The directory's own path is resolved as the operating
// system does, so a data directory, or a store's directory in it, may itself be
// a symlink to another disk.
//
// Files are created readable by the server's OS user only. They hold prompts,
// terminal output and messages, not only the secrets among them.
package datadir

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const (
	filePerm = 0o600
	dirPerm  = 0o700
)

// Create makes dir, and its parents, usable as a data directory. One that
// exists loses what its group and others may do with it, unless it is a shared
// directory (sticky, as /tmp is) or belongs to another user: that is logged and
// not an error, since the server can still work in it.
func Create(dir string) error {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if runtime.GOOS == "windows" || fi.Mode()&open == 0 {
		return nil
	}
	if fi.Mode()&fs.ModeSticky != 0 {
		slog.Warn("data directory is shared with other users of this host", "dir", dir, "mode", fi.Mode())
		return nil
	}
	if err := os.Chmod(dir, private(fi.Mode())); err != nil {
		slog.Warn("data directory stays open to other users of this host", "dir", dir, "mode", fi.Mode(), "err", err)
	}
	return nil
}

// open is what a group and others may do.
const open fs.FileMode = 0o077

// private is m without open, its setgid and like bits kept.
func private(m fs.FileMode) fs.FileMode {
	return m & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky) &^ open
}

// Tighten makes the named files, and directories with all below them, private.
// Servers before this package created some with wider permissions; one opened
// for writing or rewritten is made private then, and this reaches the rest. An
// absent name is skipped, and so is a symlink. What could not be changed is in
// the error; everything else is done.
func Tighten(dir string, names ...string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	r, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer r.Close()
	var errs []error
	for _, name := range names {
		_ = fs.WalkDir(r.FS(), name, func(path string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				errs = append(errs, err)
				return nil
			}
			if !d.IsDir() && !d.Type().IsRegular() {
				return nil
			}
			fi, err := d.Info()
			if err == nil && fi.Mode()&open != 0 {
				err = r.Chmod(path, private(fi.Mode()))
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			return nil
		})
	}
	return errors.Join(errs...)
}

// File is a file or directory below a directory.
type File struct{ dir, name string }

// At is the file at path, confined to the directory path names.
func At(path string) File { return File{dir: filepath.Dir(path), name: filepath.Base(path)} }

// In is name, which may have several elements, confined to dir.
func In(dir string, name ...string) File { return File{dir: dir, name: filepath.Join(name...)} }

// String is the path, for a message or for a program that is handed it.
func (f File) String() string { return filepath.Join(f.dir, f.name) }

// Suffixed is the file whose name is f's followed by suffix.
func (f File) Suffixed(suffix string) File { return File{dir: f.dir, name: f.name + suffix} }

// Child is name below the directory f.
func (f File) Child(name string) File { return File{dir: f.dir, name: filepath.Join(f.name, name)} }

// root is opened for the length of one operation: a directory held open cannot
// be removed or renamed on Windows.
func (f File) root(do func(*os.Root) error) error {
	r, err := os.OpenRoot(f.dir)
	if err != nil {
		return err
	}
	defer r.Close()
	return do(r)
}

// Open opens f for reading.
func (f File) Open() (*os.File, error) { return f.OpenFile(os.O_RDONLY) }

// OpenFile opens f. One it creates is private; one that exists with wider
// permissions and is opened for writing is made private.
func (f File) OpenFile(flag int) (h *os.File, err error) {
	err = f.root(func(r *os.Root) error {
		if h, err = r.OpenFile(f.name, flag, filePerm); err != nil {
			return err
		}
		if flag&(os.O_WRONLY|os.O_RDWR) == 0 || runtime.GOOS == "windows" {
			return nil
		}
		if fi, err := h.Stat(); err == nil && fi.Mode()&open != 0 {
			_ = h.Chmod(private(fi.Mode())) // not ours to change: the write still counts
		}
		return nil
	})
	return h, err
}

// ReadFile is f's content.
func (f File) ReadFile() (b []byte, err error) {
	err = f.root(func(r *os.Root) error { b, err = r.ReadFile(f.name); return err })
	return b, err
}

// Stat describes f.
func (f File) Stat() (fi fs.FileInfo, err error) {
	err = f.root(func(r *os.Root) error { fi, err = r.Stat(f.name); return err })
	return fi, err
}

// Truncate cuts f to size. It opens f itself: on Windows a handle opened for
// appending cannot truncate.
func (f File) Truncate(size int64) error {
	h, err := f.OpenFile(os.O_WRONLY)
	if err != nil {
		return err
	}
	return errors.Join(h.Truncate(size), h.Close())
}

// MendJSONLines makes f, a log of one JSON value per line, end in a complete
// line, so that what is appended next is a line of its own. A last line without
// its newline is what a crash or a failed write leaves: one that is a whole
// value gets its newline, since a reader may have counted it already, and any
// other is cut off. cut is how many bytes that removed. Nothing may be writing
// to f meanwhile.
//
// It opens f for writing only when there is something to mend: a file that may
// only be appended to refuses that.
func (f File) MendJSONLines() (cut int64, err error) {
	h, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer h.Close()
	fi, err := h.Stat()
	if err != nil {
		return 0, err
	}
	size := fi.Size()
	start, err := lastLineStart(h, size)
	if err != nil || start == size {
		return 0, err
	}
	last := make([]byte, size-start)
	if _, err := h.ReadAt(last, start); err != nil {
		return 0, err
	}
	if json.Valid(last) {
		w, err := f.OpenFile(os.O_WRONLY | os.O_APPEND)
		if err != nil {
			return 0, err
		}
		_, err = w.Write([]byte{'\n'})
		return 0, errors.Join(err, w.Close())
	}
	if err := f.Truncate(start); err != nil {
		return 0, err
	}
	return size - start, nil
}

// lastLineStart is the offset after the last newline in the first size bytes of
// r, 0 when there is none.
func lastLineStart(r io.ReaderAt, size int64) (int64, error) {
	buf := make([]byte, 64<<10)
	for end := size; end > 0; {
		start := max(end-int64(len(buf)), 0)
		b := buf[:end-start]
		if _, err := r.ReadAt(b, start); err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return 0, nil
}

// Remove removes the file or empty directory f.
func (f File) Remove() error {
	return f.root(func(r *os.Root) error { return r.Remove(f.name) })
}

// RemoveAll removes f and everything below it.
func (f File) RemoveAll() error {
	return f.root(func(r *os.Root) error { return r.RemoveAll(f.name) })
}

// MkdirAll makes the directory f with its parents below f's directory.
func (f File) MkdirAll() error {
	return f.root(func(r *os.Root) error { return r.MkdirAll(f.name, dirPerm) })
}

// ReadDir lists the directory f, sorted by name.
func (f File) ReadDir() (es []fs.DirEntry, err error) {
	err = f.root(func(r *os.Root) error {
		h, err := r.Open(f.name)
		if err != nil {
			return err
		}
		defer h.Close()
		es, err = h.ReadDir(-1)
		slices.SortFunc(es, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		return err
	})
	return es, err
}

// Write replaces f with data, as Rewrite does.
func (f File) Write(data []byte) error {
	return f.Rewrite(func(w io.Writer) error { _, err := w.Write(data); return err })
}

// Rewrite replaces f with what write produces, streamed through a temporary
// file that is synced before it takes f's name: a crash or a failure leaves the
// old file or the new one, never a mix.
func (f File) Rewrite(write func(io.Writer) error) error {
	return f.root(func(r *os.Root) error {
		tmp := f.name + ".tmp"
		h, err := r.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, filePerm)
		if err != nil {
			return err
		}
		bw := bufio.NewWriter(h)
		err = write(bw)
		if err == nil {
			err = bw.Flush()
		}
		if err == nil && runtime.GOOS != "windows" {
			err = h.Chmod(filePerm) // a leftover .tmp keeps the mode it had
		}
		if err == nil {
			err = h.Sync()
		}
		if cerr := h.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = r.Rename(tmp, f.name)
		}
		if err != nil {
			_ = r.Remove(tmp)
			return err
		}
		if runtime.GOOS == "windows" {
			return nil // a directory cannot be opened for Sync there
		}
		d, err := r.Open(filepath.Dir(f.name))
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Sync()
	})
}
