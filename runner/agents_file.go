package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// maxAgentNameBytes bounds the names of an agents file together, one length
// byte each included, so that a RunnerAgents always fits one datagram
// (agents-reload spec A14).
const maxAgentNameBytes = 512

// agentsFileJSON is an agents file (agents-reload spec §5.1). generated is the
// launcher's record of how it made the file (scripts/agents_file.py), which
// the runner does not read.
type agentsFileJSON struct {
	Generated map[string]json.RawMessage `json:"generated"`
	Agents    []agentProfileJSON         `json:"agents"`
}

// ParseAgentsFile reads an agents file: every profile the runner offers, the
// default first. It is the one reader of the format, at startup and on a
// reread, all or nothing. Unknown keys are refused, unlike --agent-profiles':
// an `isolated` misspelt and ignored would put a sandboxed agent's exec on the
// host. Bins are left as written (ProfileSet.ResolveBinPaths).
func ParseAgentsFile(data []byte) (ProfileSet, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f agentsFileJSON
	if err := dec.Decode(&f); err != nil {
		return ProfileSet{}, fmt.Errorf("agents file: %w (want {\"agents\": [{\"bin\": ...}, ...]})", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ProfileSet{}, errors.New("agents file: more than one JSON value")
	}
	if len(f.Agents) == 0 {
		return ProfileSet{}, errors.New("agents file: \"agents\" must list at least one agent")
	}
	all := make([]AgentProfile, 0, len(f.Agents))
	names := 0
	for i, e := range f.Agents {
		p, err := e.profile()
		if err != nil {
			return ProfileSet{}, fmt.Errorf("agents file: agent %d (%s): %w", i, e.Name, err)
		}
		if p.Bin == "" {
			return ProfileSet{}, fmt.Errorf("agents file: agent %d (%s) has no \"bin\"", i, e.Name)
		}
		if p.Name == "" {
			if i > 0 {
				return ProfileSet{}, fmt.Errorf("agents file: agent %d has no \"name\" (only the first, the default, may leave it out)", i)
			}
			p.Name = DefaultProfileName(p.Bin)
		}
		// The resume template's default is claude's: beside a template of
		// another agent it would start the wrong thing (mainConfig.validate
		// asks the same of the flags).
		if len(p.OneshotArgv) > 0 && len(p.ResumeOneshotArgv) == 0 {
			return ProfileSet{}, fmt.Errorf("agents file: agent %q has \"oneshotArgv\" and no \"resumeOneshotArgv\"", p.Name)
		}
		if len(p.InteractiveArgv) > 0 && len(p.ResumeInteractiveArgv) == 0 {
			return ProfileSet{}, fmt.Errorf("agents file: agent %q has \"interactiveArgv\" and no \"resumeInteractiveArgv\"", p.Name)
		}
		if len(p.Name) > 255 {
			return ProfileSet{}, fmt.Errorf("agents file: agent %d's name is %d bytes, at most 255", i, len(p.Name))
		}
		names += 1 + len(p.Name)
		all = append(all, p)
	}
	if names > maxAgentNameBytes {
		return ProfileSet{}, fmt.Errorf("agents file: the agents' names take %d bytes together, at most %d", names, maxAgentNameBytes)
	}
	ps, err := NewProfileSet(all[0], all[1:])
	if err != nil {
		return ProfileSet{}, fmt.Errorf("agents file: %w", err)
	}
	return ps, nil
}

// DefaultProfileName is what the default profile is called when nothing names
// it: its bin's basename, minus any Windows executable extension so that
// C:/.../claude.exe and claude advertise one name across a mixed-OS fleet.
func DefaultProfileName(bin string) string {
	return protocol.NormalizeAgentProfileName(filepath.Base(bin))
}
