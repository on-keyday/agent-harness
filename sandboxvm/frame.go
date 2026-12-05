package sandboxvm

import (
	"fmt"
	"io"

	"github.com/on-keyday/agent-harness/sandboxvm/wire"
)

// FrameType names one vsock frame; the values are wire.FrameType's
// (sandboxvm/wire/frame.bgn).
type FrameType = wire.FrameType

const (
	FrameManifest    = wire.FrameType_Manifest
	FrameStdin       = wire.FrameType_Stdin
	FrameStdout      = wire.FrameType_Stdout
	FrameStderr      = wire.FrameType_Stderr
	FrameWinsize     = wire.FrameType_Winsize
	FrameStdinEOF    = wire.FrameType_StdinEof
	FrameHangup      = wire.FrameType_Hangup
	FrameSyncFile    = wire.FrameType_SyncFile
	FrameSyncSymlink = wire.FrameType_SyncSymlink
	FrameSyncDir     = wire.FrameType_SyncDir
	FrameSyncDelete  = wire.FrameType_SyncDelete
	FrameSyncDone    = wire.FrameType_SyncDone
	FrameExit        = wire.FrameType_Exit
	FrameLog         = wire.FrameType_Log
	FrameRecord      = wire.FrameType_Record
	FrameRecordDone  = wire.FrameType_RecordDone
	FrameSyncRound   = wire.FrameType_SyncRound
)

// MaxFramePayload bounds one frame's payload, both ways; a file larger than
// this travels as several SyncFile chunks.
const MaxFramePayload = 1 << 20

// WriteFrame writes one frame. Callers sharing a writer serialize their calls.
func WriteFrame(w io.Writer, t FrameType, payload []byte) error {
	if len(payload) > MaxFramePayload {
		return fmt.Errorf("frame %v: payload %d bytes is over %d", t, len(payload), MaxFramePayload)
	}
	h := wire.FrameHeader{Type: t, Length: uint32(len(payload))}
	b, err := h.EncodeCopy(make([]byte, 0, 5+len(payload)))
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, payload...))
	return err
}

// ReadFrame reads one frame. The header is checked (a known type, a length
// within MaxFramePayload) before the payload is read: the peer may be the
// guest, which is not trusted.
func ReadFrame(r io.Reader) (FrameType, []byte, error) {
	var h wire.FrameHeader
	if err := h.Read(r); err != nil {
		return 0, nil, err
	}
	if !wire.IsFrameTypeDefined(h.Type) {
		return 0, nil, fmt.Errorf("unknown frame type %d", h.Type)
	}
	if h.Length > MaxFramePayload {
		return 0, nil, fmt.Errorf("frame %v: length %d is over %d", h.Type, h.Length, MaxFramePayload)
	}
	p := make([]byte, h.Length)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	return h.Type, p, nil
}

// SyncFile is one chunk of a regular file the guest changed.
type SyncFile struct {
	Path          string
	Mode          uint32
	Offset, Total uint64
	Data          []byte
}

func (s SyncFile) Encode() ([]byte, error) {
	w := wire.SyncFile{Mode: s.Mode, Offset: s.Offset, Total: s.Total}
	if !w.SetPath([]byte(s.Path)) || !w.SetData(s.Data) {
		return nil, fmt.Errorf("sync file %q: path or chunk too long", s.Path)
	}
	return w.EncodeCopy(nil)
}

func (s *SyncFile) Decode(b []byte) error {
	var w wire.SyncFile
	if err := w.DecodeExact(b); err != nil {
		return err
	}
	*s = SyncFile{Path: string(w.Path), Mode: w.Mode, Offset: w.Offset, Total: w.Total, Data: w.Data}
	return nil
}

// SyncSymlink is a symlink the guest made or changed.
type SyncSymlink struct{ Path, Target string }

func (s SyncSymlink) Encode() ([]byte, error) {
	var w wire.SyncSymlink
	if !w.SetPath([]byte(s.Path)) || !w.SetTarget([]byte(s.Target)) {
		return nil, fmt.Errorf("sync symlink %q: too long", s.Path)
	}
	return w.EncodeCopy(nil)
}

func (s *SyncSymlink) Decode(b []byte) error {
	var w wire.SyncSymlink
	if err := w.DecodeExact(b); err != nil {
		return err
	}
	*s = SyncSymlink{Path: string(w.Path), Target: string(w.Target)}
	return nil
}

// SyncDir is a directory the guest made.
type SyncDir struct {
	Path string
	Mode uint32
}

func (s SyncDir) Encode() ([]byte, error) {
	w := wire.SyncDir{Mode: s.Mode}
	if !w.SetPath([]byte(s.Path)) {
		return nil, fmt.Errorf("sync dir %q: too long", s.Path)
	}
	return w.EncodeCopy(nil)
}

func (s *SyncDir) Decode(b []byte) error {
	var w wire.SyncDir
	if err := w.DecodeExact(b); err != nil {
		return err
	}
	*s = SyncDir{Path: string(w.Path), Mode: w.Mode}
	return nil
}

// SyncDelete is a recorded path the guest deleted.
type SyncDelete struct{ Path string }

func (s SyncDelete) Encode() ([]byte, error) {
	var w wire.SyncDelete
	if !w.SetPath([]byte(s.Path)) {
		return nil, fmt.Errorf("sync delete %q: too long", s.Path)
	}
	return w.EncodeCopy(nil)
}

func (s *SyncDelete) Decode(b []byte) error {
	var w wire.SyncDelete
	if err := w.DecodeExact(b); err != nil {
		return err
	}
	s.Path = string(w.Path)
	return nil
}

// Winsize is the terminal size, rows first.
type Winsize struct{ Rows, Cols uint16 }

func (s Winsize) Encode() ([]byte, error) {
	w := wire.Winsize{Rows: s.Rows, Cols: s.Cols}
	return w.EncodeCopy(nil)
}

func (s *Winsize) Decode(b []byte) error {
	var w wire.Winsize
	if err := w.DecodeExact(b); err != nil {
		return err
	}
	*s = Winsize{Rows: w.Rows, Cols: w.Cols}
	return nil
}

// Exit is the agent's exit code.
type Exit struct{ Code int32 }

func (s Exit) Encode() ([]byte, error) {
	w := wire.Exit{Code: s.Code}
	return w.EncodeCopy(nil)
}

func (s *Exit) Decode(b []byte) error {
	var w wire.Exit
	if err := w.DecodeExact(b); err != nil {
		return err
	}
	s.Code = w.Code
	return nil
}
