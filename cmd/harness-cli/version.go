package main

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/on-keyday/agent-harness/buildinfo"
)

// `harness-cli version` reports which commit this binary — and therefore the
// agent skills compiled into it — was built from.
//
// The question it answers came from a sandboxed agent that could not tell how
// old its guidance was. harness-cli is bind-mounted into the sandbox container
// as a single file, so a running container keeps the binary that existed when
// it started and never sees a later `make build` (see
// scripts/sandbox/claude-in-podman.sh). The skills are embedded IN that binary,
// so a confined agent can be reading a skill several commits behind with
// nothing on its side to say so — the repo's HEAD is not visible from in there.
//
// The READER moved to package buildinfo when the server had to answer the same
// question through `whoami`. Two copies of "how do you read vcs.revision" is
// one too many, and the second would have been the stale one.

// writeVersion renders the stamp (the human line is buildinfo.Stamp.Line,
// shared with `agent-runner --version`).
func writeVersion(w io.Writer, asJSON bool) error {
	s := buildinfo.Read()
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(s)
	}
	_, err := fmt.Fprintln(w, s.Line("harness-cli"))
	return err
}
