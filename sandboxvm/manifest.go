package sandboxvm

// Mount is one disk the guest mounts: Device as the guest names it
// (/dev/vdb), at Path, the same path as on the host.
type Mount struct {
	Device   string `json:"device"`
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only"`
}

// Manifest is everything the guest needs to start the agent, sent as JSON in
// the first frame (it stands in for the spec's config disk, plan ruling R1).
type Manifest struct {
	UID      int      `json:"uid"`
	GID      int      `json:"gid"`
	Home     string   `json:"home"`
	Cwd      string   `json:"cwd"`
	Env      []string `json:"env"`
	Argv     []string `json:"argv"`
	TTY      bool     `json:"tty"`
	Rows     uint16   `json:"rows"`
	Cols     uint16   `json:"cols"`
	Mounts   []Mount  `json:"mounts"`
	Addr     string   `json:"addr"`
	Gateway  string   `json:"gateway"`
	Worktree string   `json:"worktree"`
	Record   Record   `json:"record"`
	Writable []string `json:"writable,omitempty"`
}
