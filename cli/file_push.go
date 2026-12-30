package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// FilePushOpts controls push behavior. Force overwrites an existing
// destination. MkdirParents creates missing parent directories of the
// destination on the runner (mkdir -p semantics) before writing.
type FilePushOpts struct {
	Force        bool
	MkdirParents bool
	// DataPlane asks the server to splice this transfer instead of routing
	// it end to end. Off by default: the end-to-end route is not opt-in, since
	// it changes which socket the bytes cross and nothing an operator sees.
	// This is the other half -- it is the only file-transfer path, so one
	// invocation must be able to get push, pull and ls back with no restart
	// and no rebuild, and the two routes must be comparable on one file.
	Route protocol.DataPlaneRoute
}

// FilePush copies localPath into the worktree of taskIDHex at remoteRel.
// Returns an error if the runner rejects (already_exists, path_invalid)
// or the local file cannot be read.
func (c *Client) FilePush(ctx context.Context, taskIDHex, localPath, remoteRel string, opts FilePushOpts) error {
	// Checked before open and before any stream exists: opening a local FIFO
	// blocks until a writer appears, and a directory opens fine but fails the
	// first read only after the runner has created (or, with --force,
	// truncated) the destination. Stat follows a symlink, so a link to a
	// regular file still pushes that file's contents.
	if err := checkPushableLocal(localPath); err != nil {
		return err
	}
	src, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("file push: open local: %w", err)
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return fmt.Errorf("file push: stat local: %w", err)
	}
	return c.filePushFromReader(ctx, taskIDHex, src, uint64(st.Size()), remoteRel, opts, nil)
}

// checkPushableLocal refuses a local source that a single-file push cannot
// stream: a directory (that is push --recursive) or anything that is not a
// regular file.
func checkPushableLocal(localPath string) error {
	st, err := os.Stat(localPath)
	if err != nil {
		return fmt.Errorf("file push: stat local: %w", err)
	}
	switch {
	case st.IsDir():
		return fmt.Errorf("file push: %s is a directory (use -r/--recursive)", localPath)
	case !st.Mode().IsRegular():
		return fmt.Errorf("file push: %s is not a regular file (%s)", localPath, st.Mode().Type())
	}
	return nil
}

// FilePushBytes is the bytes-in variant of FilePush. Used by the WebUI
// wasm bridge to push file contents that the browser obtained via the
// FileReader / File.arrayBuffer() APIs — there is no local fs path on
// that side, so the runner-facing protocol is driven directly from a
// byte slice.
func (c *Client) FilePushBytes(ctx context.Context, taskIDHex string, data []byte, remoteRel string, opts FilePushOpts, onProgress ProgressFunc) error {
	return c.filePushFromReader(ctx, taskIDHex, bytes.NewReader(data), uint64(len(data)), remoteRel, opts, onProgress)
}

// filePushFromReader is the shared protocol path: open the push stream,
// copy size bytes from src into it, EOF, and wait for the ack. Both the
// file-backed FilePush and the bytes-backed FilePushBytes go through
// here so the wire side has one well-tested code path.
func (c *Client) filePushFromReader(ctx context.Context, taskIDHex string, src io.Reader, size uint64, remoteRel string, opts FilePushOpts, onProgress ProgressFunc) error {
	stream, err := c.OpenFileTransfer(ctx, taskIDHex, protocol.FileTransferDirection_Push, remoteRel, size, FileTransferRange{}, opts.Force, opts.MkdirParents, opts.Route)
	if err != nil {
		return err
	}
	defer stream.CloseBoth()
	if _, err := copyWithProgress(stream, src, size, onProgress); err != nil {
		return fmt.Errorf("file push: stream write: %w", err)
	}
	if err := stream.AppendData(true); err != nil {
		return fmt.Errorf("file push: stream EOF: %w", err)
	}
	ack, err := ReadFileTransferAck(stream)
	if err != nil {
		return fmt.Errorf("file push: read ack: %w", err)
	}
	return ackError("push", ack)
}

// FilePushDir packs localDir into a tar stream and pushes it to the runner,
// which extracts it under worktreeRel using staging-dir + atomic rename.
// Refuses to overwrite an existing remote dest unless opts.Force is set.
func (c *Client) FilePushDir(ctx context.Context, taskIDHex, localDir, remoteRel string, opts FilePushOpts) error {
	info, err := os.Stat(localDir)
	if err != nil {
		return fmt.Errorf("file push --recursive: stat local: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("file push --recursive: %s is not a directory", localDir)
	}
	stream, err := c.OpenFileTransfer(ctx, taskIDHex, protocol.FileTransferDirection_DirPush, remoteRel, 0, FileTransferRange{}, opts.Force, opts.MkdirParents, opts.Route)
	if err != nil {
		return err
	}
	defer stream.CloseBoth()

	tw := tar.NewWriter(stream)
	walkErr := filepath.WalkDir(localDir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if path == localDir {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		if info.Mode()&os.ModeType != 0 && !info.IsDir() {
			return nil
		}
		hdr, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			return herr
		}
		rel, rerr := filepath.Rel(localDir, path)
		if rerr != nil {
			return rerr
		}
		hdr.Name = filepath.ToSlash(rel)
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
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		_ = f.Close()
		return err
	})
	if walkErr != nil {
		return fmt.Errorf("file push --recursive: walk %s: %w", localDir, walkErr)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("file push --recursive: tar close: %w", err)
	}
	if err := stream.AppendData(true); err != nil {
		return fmt.Errorf("file push --recursive: stream EOF: %w", err)
	}

	ack, err := ReadFileTransferAck(stream)
	if err != nil {
		return fmt.Errorf("file push --recursive: read ack: %w", err)
	}
	return ackError("push --recursive", ack)
}

// FileAckError wraps a runner-returned FileTransferAck error so callers
// (e.g., the TUI picker, the WebUI bridge) can branch on the specific
// failure mode — most importantly to ask the user before retrying with
// --force in the AlreadyExists case. The plain Error() string is still
// human-readable for direct display.
type FileAckError struct {
	Op     string
	Status protocol.FileTransferStatus
	Msg    string
}

func (e *FileAckError) Error() string { return e.Msg }

// IsAlreadyExists reports whether err originated as a
// FileTransferStatus_AlreadyExists from the runner. Used by interactive
// callers that want to prompt before retrying with force=true.
func IsAlreadyExists(err error) bool {
	var fe *FileAckError
	return errors.As(err, &fe) && fe.Status == protocol.FileTransferStatus_AlreadyExists
}

// IsNotFound reports whether err originated as a
// FileTransferStatus_NotFound ack from the runner — for push ops this
// means the destination's parent directory is missing. Used by
// interactive callers (WebUI) to offer a create-parents retry.
func IsNotFound(err error) bool {
	var fe *FileAckError
	return errors.As(err, &fe) && fe.Status == protocol.FileTransferStatus_NotFound
}

func ackError(op string, ack *protocol.FileTransferAck) error {
	if ack.Status == protocol.FileTransferStatus_Ok {
		return nil
	}
	var msg string
	switch ack.Status {
	case protocol.FileTransferStatus_PathInvalid:
		msg = fmt.Sprintf("file %s: path invalid (empty, escapes the worktree, or names the worktree root)", op)
	case protocol.FileTransferStatus_NotFound:
		switch op {
		case "push", "push --recursive":
			msg = fmt.Sprintf("file %s: destination parent directory does not exist (use -p/--parents or file mkdir)", op)
		case "mkdir":
			msg = "file mkdir: parent directory does not exist (use -p/--parents)"
		default:
			msg = fmt.Sprintf("file %s: not found", op)
		}
	case protocol.FileTransferStatus_AlreadyExists:
		if op == "mkdir" {
			msg = "file mkdir: directory already exists"
		} else {
			msg = fmt.Sprintf("file %s: destination already exists (use --force to overwrite)", op)
		}
	case protocol.FileTransferStatus_IoError:
		msg = fmt.Sprintf("file %s: runner I/O error", op)
	case protocol.FileTransferStatus_RangeInvalid:
		msg = fmt.Sprintf("file %s: a byte range is only supported for a single-file pull", op)
	case protocol.FileTransferStatus_Canceled:
		msg = fmt.Sprintf("file %s: canceled", op)
	case protocol.FileTransferStatus_IsDirectory:
		switch op {
		case "pull":
			msg = "file pull: is a directory (use -r/--recursive)"
		case "push":
			msg = "file push: destination is a directory"
		default:
			msg = fmt.Sprintf("file %s: is a directory", op)
		}
	case protocol.FileTransferStatus_UnsupportedFileType:
		msg = fmt.Sprintf("file %s: not a regular file (FIFO, socket or device)", op)
	case protocol.FileTransferStatus_NotADirectory:
		if op == "mkdir" {
			msg = "file mkdir: exists and is not a directory"
		} else {
			msg = fmt.Sprintf("file %s: not a directory", op)
		}
	case protocol.FileTransferStatus_NotEmpty:
		msg = fmt.Sprintf("file %s: directory not empty (use --force to remove recursively)", op)
	case protocol.FileTransferStatus_RouteRefused:
		msg = fmt.Sprintf("file %s: the runner's file_and_forward_routes setting refuses a transfer the server can read; use --route forwarded or --route direct", op)
	default:
		msg = fmt.Sprintf("file %s: unknown status %d", op, ack.Status)
	}
	return &FileAckError{Op: op, Status: ack.Status, Msg: msg}
}
