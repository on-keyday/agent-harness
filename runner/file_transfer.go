package runner

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// ErrPathInvalid is returned by ValidateRelPath when the input cannot be
// safely resolved inside the worktree root. Callers map this to
// FileTransferStatus_PathInvalid / ListFilesStatus_PathInvalid.
var ErrPathInvalid = errors.New("rel path invalid")

// ValidateRelPath resolves a worktree-relative POSIX path against worktreeRoot.
// Returns the joined absolute path on success.
//
// Rejected:
//   - absolute paths (must be relative to the worktree)
//   - paths containing a NUL byte
//   - paths that, after filepath.Clean, escape worktreeRoot via "..".
//
// An empty rel string resolves to worktreeRoot itself (used by ls of the
// root directory). Trailing slashes are normalized away.
func ValidateRelPath(worktreeRoot, rel string) (string, error) {
	if strings.ContainsRune(rel, 0) {
		return "", ErrPathInvalid
	}
	if rel == "" {
		return filepath.Clean(worktreeRoot), nil
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") { // on Windows /x is not IsAbs
		return "", ErrPathInvalid
	}
	cleaned := filepath.Clean(rel)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", ErrPathInvalid
	}
	full := filepath.Join(worktreeRoot, cleaned)
	rootClean := filepath.Clean(worktreeRoot)
	// Defense in depth: confirm the join did not escape the root.
	if full != rootClean && !strings.HasPrefix(full, rootClean+string(filepath.Separator)) {
		return "", ErrPathInvalid
	}
	return full, nil
}

// rejectIfSymlinkInPath returns ErrPathInvalid if any existing prefix of
// fullPath (after worktreeRoot) is a symlink. Non-existent leaf is fine
// (push creates new files); a symlinked intermediate dir is rejected.
//
// Lexical ValidateRelPath cannot see symlinks: they only manifest at
// traversal time. For file transfer this is an early refusal with a typed
// status, not the defense itself: the task's agent owns the tree and can swap
// a directory for a symlink after this check returns, so every operation
// after it goes through an os.Root on the worktree (openTransferRoot), which
// refuses any path leaving it. git_query's file read does the same
// (readWorktreeFile), and its --subrepo goes through enterSubrepo.
//
// os.Lstat (NOT os.Stat) is mandatory: Stat follows symlinks and would
// return the target's mode, defeating the check.
func rejectIfSymlinkInPath(worktreeRoot, fullPath string) error {
	rootClean := filepath.Clean(worktreeRoot)
	rel, err := filepath.Rel(rootClean, fullPath)
	if err != nil {
		return ErrPathInvalid
	}
	if rel == "." {
		return nil
	}
	// Walk component by component.
	cur := rootClean
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				// We've reached a component that doesn't exist yet (push of
				// a new file under a real directory). The remaining tail
				// cannot be a symlink because it doesn't exist. Done.
				return nil
			}
			return ErrPathInvalid
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return ErrPathInvalid
		}
	}
	return nil
}

// worktreeDirFor returns the on-disk worktree path for taskIDHex, mirroring
// the logic in handleOpenExec. Returns "" if the task is
// unknown to this session. The lock is released before returning so callers
// may safely perform I/O on the result.
func (s *Session) worktreeDirFor(taskIDHex string) string {
	s.mu.Lock()
	te, ok := s.reg.get(taskIDHex)
	s.mu.Unlock()
	if !ok || te == nil {
		return ""
	}
	if te.mode.noWorktree {
		return te.repoPath
	}
	return filepath.Join(te.repoPath, ".harness-worktrees", taskIDHex)
}

// writeAck encodes ack and writes it to the stream. FileTransferAck is a
// fixed-size payload (protocol.FileTransferAckSize bytes); the reader pulls
// exactly that many bytes off the stream and decodes — no in-band length
// prefix needed.
func writeAck(st trsf.BidirectionalStream, status protocol.FileTransferStatus, size uint64) error {
	// A whole-object transfer moved all of it, so actual and total are the same
	// number by construction. Only a ranged pull can separate them, and that is
	// the one caller of writeAckRange — keeping the invariant here means the
	// nine other ack sites cannot get it wrong.
	return writeAckRange(st, status, size, size)
}

func writeAckRange(st trsf.BidirectionalStream, status protocol.FileTransferStatus, actual, total uint64) error {
	ack := protocol.FileTransferAck{Status: status, ActualSize: actual, TotalSize: total}
	body, err := ack.Append(nil)
	if err != nil {
		return err
	}
	if _, err := st.Write(body); err != nil {
		return err
	}
	return nil
}

const (
	// recvEOFDrainBudget caps how much of an unfinished upload the drain below
	// will read before giving up. Past this, the client really did leave bytes
	// behind and a cancel is the honest answer.
	recvEOFDrainBudget = 64 << 10
	// recvEOFDrainTimeout bounds the wait on a client that never half-closes.
	//
	// Short on purpose: no direction served here has to wait a round trip for
	// the EOF. Every client half-closes before the runner writes its first
	// byte, so by the time a handler returns the EOF is already queued and the
	// drain returns at once; push and dir_push read the body to EOF themselves
	// and never reach the drain at all. So this bounds a client that is not
	// going to half-close, and nothing else -- a long wait would only delay
	// giving up on it.
	recvEOFDrainTimeout = 250 * time.Millisecond
)

// drainRecvEOF consumes the rest of the client's half of the stream, so that
// closing it does not tell the peer this transfer was abandoned.
//
// trsf emits a cancel only for a receive half closed while it has not reported
// EOF -- `if cancelStream != nil && !cancelStream.EOF()` in trsf/conn.go -- and
// a recvStream reports EOF only once a READ has consumed through the EOF chunk.
// Every direction served here except push and dir_push writes without ever
// reading, so the client's opening half-close sits unread and CloseBoth cancels
// a stream that in fact ran to completion. The peer has finished and reaped it
// by then, so it logs "received cancel for unknown stream" at ERROR: in the
// server's log on the splice path, and in the operator's terminal on the data
// plane, where the client is the runner's direct peer.
//
// Bounded twice, because a cancel is the CORRECT signal when the client really
// did stop early -- a push whose copy failed has the rest of a file still
// coming, and draining that would mean reading bytes nobody wants.
func drainRecvEOF(ctx context.Context, st trsf.BidirectionalStream) {
	if st.EOF() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, recvEOFDrainTimeout)
	defer cancel()
	for left := recvEOFDrainBudget; left > 0; {
		data, eof, err := st.ReadDirectContext(ctx, uint64(left))
		if err != nil || eof {
			return
		}
		left -= len(data)
	}
}

// closeServedStream is the end of every served file-transfer stream: consume
// the client's EOF, then close. Split out so the two dispatchers cannot drift.
func closeServedStream(ctx context.Context, st trsf.BidirectionalStream) {
	drainRecvEOF(ctx, st)
	_ = st.CloseBoth()
}

// handleOpenFileTransfer is the runner-side dispatcher for push/pull. It
// owns the stream after this call: it writes the FileTransferAck and
// closes the stream regardless of outcome.
func (s *Session) handleOpenFileTransfer(ctx context.Context, req *protocol.RunnerOpenFileTransferRequest) {
	if s.dataRoutes().RefuseSplice {
		s.logger().Warn("file_transfer: refused, file_and_forward_routes=no-splice", "task_id", hex.EncodeToString(req.TaskId.Id[:]))
		if stream := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId)); stream != nil {
			_ = writeAck(stream, protocol.FileTransferStatus_RouteRefused, 0)
			closeServedStream(ctx, stream)
		}
		return
	}
	s.handleOpenFileTransferOn(ctx, s.Streams, req)
}

// handleOpenFileTransferOn is handleOpenFileTransfer against a named stream
// lookup. The server-routed path passes s.Streams (the server connection); a
// data-plane connection passes its own transport, because the stream carrying
// the bytes lives on THAT connection and not on the one the request arrived
// over. Same split as the cli helpers' X / XWith pair.
func (s *Session) handleOpenFileTransferOn(ctx context.Context, lookup peer.BidirectionalStreamLookup, req *protocol.RunnerOpenFileTransferRequest) {
	log := s.logger()
	stream := peer.WaitForBidirectionalStream(ctx, lookup, trsf.StreamID(req.StreamId))
	if stream == nil {
		log.Error("file_transfer: stream not visible", "stream_id", req.StreamId)
		return
	}
	defer closeServedStream(ctx, stream)

	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	worktreeDir := s.worktreeDirFor(taskIDHex)
	if worktreeDir == "" {
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		return
	}

	// Empty rel_path is rejected for push/pull (see spec); ValidateRelPath
	// alone allows it because list_files needs ls-of-root to mean "".
	if len(req.RelPath) == 0 {
		_ = writeAck(stream, protocol.FileTransferStatus_PathInvalid, 0)
		return
	}

	full, err := ValidateRelPath(worktreeDir, string(req.RelPath))
	if err != nil {
		_ = writeAck(stream, protocol.FileTransferStatus_PathInvalid, 0)
		return
	}
	// ValidateRelPath resolves "." (and "./", "a/..") to the worktree root,
	// which pull, dir_pull and mkdir may name. A direction that removes or
	// replaces its leaf may not: a delete or a forced replace of the root
	// removes the task's whole tree, and for a --no-worktree task the root is
	// the repository itself, .git included.
	if full == filepath.Clean(worktreeDir) && removesLeaf(req.Direction) {
		_ = writeAck(stream, protocol.FileTransferStatus_PathInvalid, 0)
		return
	}
	// Defense against symlink traversal: ValidateRelPath is lexical only.
	// A worktree containing a symlink (e.g. `evil → /etc`) would otherwise
	// let `pull evil/passwd` exfiltrate /etc/passwd or `push evil/foo`
	// write outside the worktree.
	if err := rejectIfSymlinkInPath(worktreeDir, full); err != nil {
		_ = writeAck(stream, protocol.FileTransferStatus_PathInvalid, 0)
		return
	}
	if s.testHookAfterPathCheck != nil {
		s.testHookAfterPathCheck()
	}
	root, rel, err := openTransferRoot(worktreeDir, full)
	if err != nil {
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		return
	}
	defer root.Close()

	// A range on a direction that has no range is refused, not ignored: ignoring
	// it would hand a caller who asked for a slice the whole object, and for
	// delete it would carry out a destructive operation the caller did not
	// describe. Loud refusal beats a silent wrong answer.
	if (req.Offset != 0 || req.Length != 0) && req.Direction != protocol.FileTransferDirection_Pull {
		_ = writeAck(stream, protocol.FileTransferStatus_RangeInvalid, 0)
		return
	}

	switch req.Direction {
	case protocol.FileTransferDirection_Pull:
		s.runPull(stream, root, rel, req.Offset, req.Length)
	case protocol.FileTransferDirection_Push:
		s.runPush(stream, root, rel, req.Force(), req.MkdirParents())
	case protocol.FileTransferDirection_Delete:
		s.runDelete(stream, root, rel)
	case protocol.FileTransferDirection_DirPush:
		s.runDirPush(stream, root, rel, req.Force(), req.MkdirParents())
	case protocol.FileTransferDirection_DirPull:
		s.runDirPull(stream, root, rel)
	case protocol.FileTransferDirection_DirDelete:
		s.runDirDelete(stream, root, rel, req.Force())
	case protocol.FileTransferDirection_Mkdir:
		s.runMkdir(stream, root, rel, req.MkdirParents())
	default:
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
	}
}

// openTransferRoot opens worktreeDir as an os.Root and returns full (as
// ValidateRelPath resolved it) relative to it: "." for the root itself. Every
// filesystem operation of a transfer goes through that root by that name, so
// a directory on the path that the task's agent swaps for a symlink after
// rejectIfSymlinkInPath ran cannot take it out of the worktree: os.Root
// follows a symlink only while it stays inside the root, and refuses an
// absolute one. Same guard as openRegular in runner/transcript.
func openTransferRoot(worktreeDir, full string) (*os.Root, string, error) {
	rel, err := filepath.Rel(filepath.Clean(worktreeDir), full)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(worktreeDir)
	if err != nil {
		return nil, "", err
	}
	return root, rel, nil
}

// removesLeaf reports whether direction d deletes or overwrites the object at
// its rel_path, and so must never be pointed at the worktree root.
func removesLeaf(d protocol.FileTransferDirection) bool {
	switch d {
	case protocol.FileTransferDirection_Push,
		protocol.FileTransferDirection_Delete,
		protocol.FileTransferDirection_DirPush,
		protocol.FileTransferDirection_DirDelete:
		return true
	}
	return false
}

// runDirDelete removes the directory at rel. force=false uses Remove
// (succeeds only when the directory is empty — ENOTEMPTY is mapped to
// FileTransferStatus_NotEmpty). force=true uses RemoveAll (recursive,
// includes non-empty trees and regular-file children; a symlink inside the
// tree is removed as an entry, never followed). Regular files at the leaf
// are rejected with NotADirectory; use `delete` for those.
func (s *Session) runDirDelete(stream trsf.BidirectionalStream, root *os.Root, rel string, force bool) {
	fi, err := root.Lstat(rel)
	if err != nil {
		switch {
		case os.IsNotExist(err):
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		default:
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	if !fi.IsDir() {
		_ = writeAck(stream, protocol.FileTransferStatus_NotADirectory, 0)
		return
	}
	if force {
		if err := root.RemoveAll(rel); err != nil {
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
			return
		}
	} else {
		if err := root.Remove(rel); err != nil {
			switch {
			case os.IsNotExist(err):
				_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
			case isDirNotEmpty(err):
				_ = writeAck(stream, protocol.FileTransferStatus_NotEmpty, 0)
			default:
				_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
			}
			return
		}
	}
	_ = writeAck(stream, protocol.FileTransferStatus_Ok, 0)
}

// runDelete unlinks the file at rel and acks the result. Directories are
// rejected (use `dir_delete` for those — files-only is intentional here
// to keep the delete semantics narrow).
func (s *Session) runDelete(stream trsf.BidirectionalStream, root *os.Root, rel string) {
	fi, err := root.Lstat(rel)
	if err != nil {
		switch {
		case os.IsNotExist(err):
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		default:
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	if fi.IsDir() {
		_ = writeAck(stream, protocol.FileTransferStatus_IsDirectory, 0)
		return
	}
	if err := root.Remove(rel); err != nil {
		switch {
		case os.IsNotExist(err):
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		default:
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	_ = writeAck(stream, protocol.FileTransferStatus_Ok, 0)
}

// runMkdir creates the directory at rel. parents=false is strict
// Mkdir: a missing parent acks not_found, an existing directory acks
// already_exists. parents=true is MkdirAll: parents are created and
// an existing directory is ok (idempotent). A regular file at the leaf
// acks not_a_directory in both modes. Mirrors Unix mkdir / mkdir -p.
func (s *Session) runMkdir(stream trsf.BidirectionalStream, root *os.Root, rel string, parents bool) {
	if fi, err := root.Lstat(rel); err == nil {
		if !fi.IsDir() {
			_ = writeAck(stream, protocol.FileTransferStatus_NotADirectory, 0)
			return
		}
		if parents {
			_ = writeAck(stream, protocol.FileTransferStatus_Ok, 0)
		} else {
			_ = writeAck(stream, protocol.FileTransferStatus_AlreadyExists, 0)
		}
		return
	} else if !os.IsNotExist(err) {
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		return
	}
	var err error
	if parents {
		err = root.MkdirAll(rel, 0o755)
	} else {
		err = root.Mkdir(rel, 0o755)
	}
	if err != nil {
		if os.IsNotExist(err) {
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		} else {
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	_ = writeAck(stream, protocol.FileTransferStatus_Ok, 0)
}

// regularFileStatus classifies an existing leaf for the single-file pull and
// push, which can only stream a regular file. It is the status to refuse with,
// or Ok for a regular file.
//
// It must run BEFORE open(2): opening a FIFO blocks until the other end opens,
// which on a pull or a push nobody ever does, so the handler goroutine would
// outlive the client that asked. A directory opens fine but streams nothing:
// pull would ack the inode's size and then send 0 bytes (EISDIR from read).
func regularFileStatus(fi os.FileInfo) protocol.FileTransferStatus {
	switch {
	case fi.IsDir():
		return protocol.FileTransferStatus_IsDirectory
	case !fi.Mode().IsRegular():
		return protocol.FileTransferStatus_UnsupportedFileType
	}
	return protocol.FileTransferStatus_Ok
}

// runPull sends [offset, offset+length) of the file, where length 0 means "to
// EOF" — so offset 0 / length 0 is the whole file and every pre-range caller
// keeps its behaviour. The ack separates what this body carries (actual) from
// how big the file is (total); only this path can tell them apart.
func (s *Session) runPull(stream trsf.BidirectionalStream, root *os.Root, rel string, offset, length uint64) {
	fi, err := root.Lstat(rel)
	if err != nil {
		switch {
		case os.IsNotExist(err):
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		default:
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	if status := regularFileStatus(fi); status != protocol.FileTransferStatus_Ok {
		_ = writeAck(stream, status, 0)
		return
	}
	f, err := root.Open(rel)
	if err != nil {
		switch {
		case os.IsNotExist(err):
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		default:
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		return
	}
	total := uint64(st.Size())
	// Past the end is an empty ok rather than an error: a caller paging through
	// a file that shrank must be able to tell "there is nothing there" from
	// "the read failed", and a status collapses the two.
	if offset >= total {
		_ = writeAckRange(stream, protocol.FileTransferStatus_Ok, 0, total)
		_ = stream.AppendData(true)
		return
	}
	n := total - offset
	if length > 0 && length < n {
		n = length
	}
	if offset > 0 {
		if _, err := f.Seek(int64(offset), io.SeekStart); err != nil {
			_ = writeAckRange(stream, protocol.FileTransferStatus_IoError, 0, total)
			return
		}
	}
	if err := writeAckRange(stream, protocol.FileTransferStatus_Ok, n, total); err != nil {
		return
	}
	// Stream the slice to the client. Errors are silent; the client sees a
	// short read against the size it was just acked.
	_, _ = io.CopyN(stream, f, int64(n))
	_ = stream.AppendData(true)
}

func (s *Session) runPush(stream trsf.BidirectionalStream, root *os.Root, rel string, force, mkdirParents bool) {
	// An existing leaf that is not a regular file is refused whether or not
	// force is set: --force could not make the push succeed, so already_exists
	// would point the caller at the wrong fix. A missing leaf is the ordinary
	// case (O_CREATE makes it); any other Lstat error is left to OpenFile.
	if fi, err := root.Lstat(rel); err == nil {
		if status := regularFileStatus(fi); status != protocol.FileTransferStatus_Ok {
			_ = writeAck(stream, status, 0)
			return
		}
	}
	if mkdirParents {
		if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
			return
		}
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := root.OpenFile(rel, flags, 0o644)
	if err != nil {
		switch {
		case os.IsExist(err):
			_ = writeAck(stream, protocol.FileTransferStatus_AlreadyExists, 0)
		case os.IsNotExist(err):
			// The leaf is created by O_CREATE, so ENOENT can only mean
			// a missing parent directory — diagnosable, unlike io_error.
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		default:
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	written, copyErr := io.Copy(f, stream)
	if copyErr != nil {
		_ = f.Close()
		_ = root.Remove(rel)
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		return
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		return
	}
	if err := f.Close(); err != nil {
		_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		return
	}
	_ = writeAck(stream, protocol.FileTransferStatus_Ok, uint64(written))
}

// handleListFiles is the runner-side dispatcher for ls. It writes a single
// FileListing payload and closes the stream.
func (s *Session) handleListFiles(ctx context.Context, req *protocol.RunnerListFilesRequest) {
	if s.dataRoutes().RefuseSplice {
		// Cut, not an empty listing, which would read as an empty directory:
		// a FileListing has no status to refuse with.
		s.logger().Warn("list_files: refused, file_and_forward_routes=no-splice", "task_id", hex.EncodeToString(req.TaskId.Id[:]))
		if stream := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId)); stream != nil {
			_ = stream.CloseBoth()
		}
		return
	}
	s.handleListFilesOn(ctx, s.Streams, req)
}

// handleListFilesOn is handleListFiles against a named stream lookup; see
// handleOpenFileTransferOn for why the data-plane path needs its own.
func (s *Session) handleListFilesOn(ctx context.Context, lookup peer.BidirectionalStreamLookup, req *protocol.RunnerListFilesRequest) {
	log := s.logger()
	stream := peer.WaitForBidirectionalStream(ctx, lookup, trsf.StreamID(req.StreamId))
	if stream == nil {
		log.Error("list_files: stream not visible", "stream_id", req.StreamId)
		return
	}
	defer closeServedStream(ctx, stream)

	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])
	worktreeDir := s.worktreeDirFor(taskIDHex)
	if worktreeDir == "" {
		_ = writeListing(stream, nil)
		return
	}
	full, err := ValidateRelPath(worktreeDir, string(req.RelPath))
	if err != nil {
		_ = writeListing(stream, nil)
		return
	}
	// Same symlink-traversal defense as handleOpenFileTransfer; matches the
	// existing failure-degradation pattern (empty FileListing on any path
	// validation failure rather than a typed error code).
	if err := rejectIfSymlinkInPath(worktreeDir, full); err != nil {
		_ = writeListing(stream, nil)
		return
	}
	if s.testHookAfterPathCheck != nil {
		s.testHookAfterPathCheck()
	}
	root, rel, err := openTransferRoot(worktreeDir, full)
	if err != nil {
		_ = writeListing(stream, nil)
		return
	}
	defer root.Close()
	// A directory opened in a Root reads its entries' FileInfo with lstatat
	// on that directory, not by path name, so e.Info below stays inside too.
	dir, err := root.Open(rel)
	if err != nil {
		_ = writeListing(stream, nil)
		return
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		_ = writeListing(stream, nil)
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	out := make([]protocol.FileEntry, 0, len(entries))
	for _, e := range entries {
		fe := protocol.FileEntry{}
		fe.SetName([]byte(e.Name()))
		info, statErr := e.Info()
		if statErr == nil {
			fe.Size = uint64(info.Size())
			fe.Mode = uint32(info.Mode().Perm())
		}
		if e.IsDir() {
			fe.SetIsDir(true)
		}
		out = append(out, fe)
	}
	_ = writeListing(stream, out)
}

func writeListing(st trsf.BidirectionalStream, entries []protocol.FileEntry) error {
	listing := protocol.FileListing{Count: uint32(len(entries)), Entries: entries}
	body, err := listing.Append(nil)
	if err != nil {
		return err
	}
	if _, err := st.Write(body); err != nil {
		return err
	}
	return st.Close()
}

// stagingRoot is the directory, directly under the worktree root, in which
// dir_push stages incoming trees. Inside the worktree so rename(2) into the
// final dest stays on the same filesystem. dirPushInto removes it again once
// no dir_push is staging in it, so it does not sit in the agent's tree (or,
// for a --no-worktree task, in the repository) between transfers.
const stagingRoot = ".harness-staging"

// runDirPush extracts a tar stream into <worktree>/<rel_path>, staging via
// a sibling directory and renaming atomically on success. Refuses to clobber
// an existing dest unless force is set. dest is relative to root.
func (s *Session) runDirPush(stream trsf.BidirectionalStream, root *os.Root, dest string, force, mkdirParents bool) {
	status, bytesIn := s.dirPushInto(stream, root, dest, force, mkdirParents)
	_ = writeAck(stream, status, bytesIn)
}

// dirPushInto does runDirPush's work and returns the ack to send. Split out so
// that the staging cleanup in its defer has run before the client is acked: a
// client that lists the worktree on the ack must not find .harness-staging/.
func (s *Session) dirPushInto(stream trsf.BidirectionalStream, root *os.Root, dest string, force, mkdirParents bool) (protocol.FileTransferStatus, uint64) {
	// The staging root is the staging dir's parent. Under force it would be
	// RemoveAll'd with the incoming tree inside it; without force the rename
	// would move a directory into itself.
	if dest == stagingRoot {
		return protocol.FileTransferStatus_PathInvalid, 0
	}
	// Reject existing dest when !force; reject when dest is a regular file
	// (we won't replace a file with a directory regardless of force).
	if fi, err := root.Lstat(dest); err == nil {
		if !fi.IsDir() {
			return protocol.FileTransferStatus_NotADirectory, 0
		}
		if !force {
			return protocol.FileTransferStatus_AlreadyExists, 0
		}
	} else if !os.IsNotExist(err) {
		return protocol.FileTransferStatus_IoError, 0
	}

	staging, err := mkStagingDir(root)
	if err != nil {
		return protocol.FileTransferStatus_IoError, 0
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = root.RemoveAll(staging)
		}
		// Fails with ENOTEMPTY while another dir_push is still staging; the
		// last one out removes it.
		_ = root.Remove(stagingRoot)
	}()

	tr := tar.NewReader(stream)
	bytesIn := uint64(0)
	for {
		hdr, terr := tr.Next()
		if terr == io.EOF {
			break
		}
		if terr != nil {
			return protocol.FileTransferStatus_IoError, 0
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir {
			return protocol.FileTransferStatus_PathInvalid, 0
		}
		entryFull, perr := ValidateRelPath(staging, hdr.Name)
		if perr != nil {
			return protocol.FileTransferStatus_PathInvalid, 0
		}
		if hdr.Typeflag == tar.TypeDir {
			if err := root.MkdirAll(entryFull, 0o755); err != nil {
				return protocol.FileTransferStatus_IoError, 0
			}
			continue
		}
		if err := root.MkdirAll(filepath.Dir(entryFull), 0o755); err != nil {
			return protocol.FileTransferStatus_IoError, 0
		}
		mode := os.FileMode(hdr.Mode & 0o777)
		if mode == 0 {
			mode = 0o644
		}
		f, oerr := root.OpenFile(entryFull, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if oerr != nil {
			return protocol.FileTransferStatus_IoError, 0
		}
		n, cerr := io.Copy(f, tr)
		if cerr != nil {
			_ = f.Close()
			return protocol.FileTransferStatus_IoError, 0
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return protocol.FileTransferStatus_IoError, 0
		}
		if err := f.Close(); err != nil {
			return protocol.FileTransferStatus_IoError, 0
		}
		bytesIn += uint64(n)
	}

	if force {
		if err := root.RemoveAll(dest); err != nil {
			return protocol.FileTransferStatus_IoError, 0
		}
	}
	if mkdirParents {
		if err := root.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return protocol.FileTransferStatus_IoError, 0
		}
	}
	if err := root.Rename(staging, dest); err != nil {
		if os.IsNotExist(err) {
			return protocol.FileTransferStatus_NotFound, 0
		}
		return protocol.FileTransferStatus_IoError, 0
	}
	renamed = true
	return protocol.FileTransferStatus_Ok, bytesIn
}

// runDirPull walks the directory at rel and writes a tar stream of its
// contents to the client. Symlinks, hard links, and special files are
// silently skipped (only regular files and directories are emitted). The walk
// and every open go through root.FS(), so a directory swapped for a symlink
// mid-walk does not lead out of the worktree either.
func (s *Session) runDirPull(stream trsf.BidirectionalStream, root *os.Root, rel string) {
	fi, err := root.Stat(rel)
	if err != nil {
		switch {
		case os.IsNotExist(err):
			_ = writeAck(stream, protocol.FileTransferStatus_NotFound, 0)
		default:
			_ = writeAck(stream, protocol.FileTransferStatus_IoError, 0)
		}
		return
	}
	if !fi.IsDir() {
		_ = writeAck(stream, protocol.FileTransferStatus_NotADirectory, 0)
		return
	}
	if err := writeAck(stream, protocol.FileTransferStatus_Ok, 0); err != nil {
		return
	}

	fsys := root.FS()
	top := filepath.ToSlash(rel)
	tw := tar.NewWriter(stream)
	walkErr := fs.WalkDir(fsys, top, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if p == top {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		// Skip symlinks, hard links, devices, FIFOs.
		if info.Mode()&os.ModeType != 0 && !info.IsDir() {
			return nil
		}
		hdr, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			return herr
		}
		name := p
		if top != "." {
			name = strings.TrimPrefix(p, top+"/")
		}
		hdr.Name = name
		if d.IsDir() {
			hdr.Name += "/"
			hdr.Typeflag = tar.TypeDir
			hdr.Size = 0
			return tw.WriteHeader(hdr)
		}
		hdr.Typeflag = tar.TypeReg
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := fsys.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		_ = f.Close()
		return err
	})
	if walkErr != nil {
		// Mid-stream error after ack: best we can do is close prematurely.
		// Client surfaces this as io.ErrUnexpectedEOF on tar.Reader.Next.
		return
	}
	_ = tw.Close()
	_ = stream.AppendData(true)
}

// mkStagingDir creates .harness-staging/<random>/ under root and returns its
// path relative to root. The parent is created as needed; dirPushInto removes
// it again once it is empty.
func mkStagingDir(root *os.Root) (string, error) {
	parent := stagingRoot
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	dir := filepath.Join(parent, hex.EncodeToString(id[:]))
	// A concurrent dir_push that finishes between the MkdirAll and the Mkdir
	// removes the then-empty parent under us; recreate it and try again.
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = root.MkdirAll(parent, 0o755); err != nil {
			return "", err
		}
		if err = root.Mkdir(dir, 0o755); !os.IsNotExist(err) {
			break
		}
	}
	if err != nil {
		return "", err
	}
	return dir, nil
}
