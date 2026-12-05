package sandboxvm

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Mount is one disk the guest mounts: Device as the guest names it
// (/dev/vdb), at Path, the same path as on the host.
type Mount struct {
	Device   string `json:"device"`
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only"`
}

// Bind is a program of the program disk (Src, under its mount) bound onto
// the path the agent expects it at (Dst), as podman's single-file mount.
type Bind struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
}

// Manifest is everything the guest needs to start the agent, sent as JSON in
// the first frame (it stands in for the spec's config disk, plan ruling R1).
// The copy-in record follows it in Record frames (EncodeRecordChunks): an
// ordinary worktree's record is larger than one frame.
type Manifest struct {
	UID    int      `json:"uid"`
	GID    int      `json:"gid"`
	Home   string   `json:"home"`
	Cwd    string   `json:"cwd"`
	Env    []string `json:"env"`
	Argv   []string `json:"argv"`
	TTY    bool     `json:"tty"`
	Rows   uint16   `json:"rows"`
	Cols   uint16   `json:"cols"`
	Mounts []Mount  `json:"mounts"`
	// Binds are made after Mounts.
	Binds    []Bind   `json:"binds,omitempty"`
	Addr     string   `json:"addr"`
	Gateway  string   `json:"gateway"`
	Worktree string   `json:"worktree"`
	Writable []string `json:"writable,omitempty"`
	// SyncLimit is the run's sync byte limit (the host enforces it too); the
	// guest skips a file over what is left, so it never streams one the host
	// would discard.
	SyncLimit int64 `json:"sync_limit,omitempty"`
	// SyncInterval is the live sync's period in seconds (stage 3); 0 syncs
	// at the end only.
	SyncInterval int `json:"sync_interval,omitempty"`
}

// EncodeRecordChunks is the record as the guest gets it, without hashes (the
// guest compares by size, mode, link and mtime), split into Record frame
// payloads; RecordDone follows them.
func EncodeRecordChunks(rec Record) ([][]byte, error) {
	lite := make(Record, len(rec))
	for p, e := range rec {
		e.SHA256 = ""
		lite[p] = e
	}
	b, err := json.Marshal(lite)
	if err != nil {
		return nil, err
	}
	var chunks [][]byte
	for len(b) > MaxFramePayload {
		chunks = append(chunks, b[:MaxFramePayload])
		b = b[MaxFramePayload:]
	}
	return append(chunks, b), nil
}

// RecordAssembler joins Record frame payloads (from the host, trusted).
type RecordAssembler struct{ buf bytes.Buffer }

func (a *RecordAssembler) Add(chunk []byte) { a.buf.Write(chunk) }

func (a *RecordAssembler) Record() (Record, error) {
	rec := Record{}
	if err := json.Unmarshal(a.buf.Bytes(), &rec); err != nil {
		return nil, fmt.Errorf("record: %w", err)
	}
	return rec, nil
}
