//go:build linux

// Package agentloop is harness-agent: an agent whose model loop runs on the
// runner's host while every command and file access runs in a sandbox
// container, through a tool server that is the same binary
// (docs/superpowers/specs/2026-12-24-host-side-agent-loop-design.md).
//
// Two halves that never share a process:
//
//   - Run (loop.go) is the host half: it speaks the neutral stream protocol to
//     the runner, HTTPS to the provider, and the protocol of this file to the
//     tool server. It never opens a path in the task's worktree.
//   - ServeTools (toolserver.go) is the container half. Nothing it says is
//     trusted: code the agent runs has its uid and can speak in its place.
package agentloop

import "encoding/json"

// The caps of design §6. A cap that cuts a result says so in the result.
const (
	// maxToolLine bounds one line of the tool protocol in either direction. It
	// holds an image of maxImageBytes in base64.
	maxToolLine = 8 << 20
	// maxResultText is the most text one tool result carries.
	maxResultText = 64 << 10
	// maxImageBytes is the most one image may weigh, before base64.
	maxImageBytes = 5 << 20

	defaultShellTimeoutSec = 120
	maxShellTimeoutSec     = 1800

	maxSkills          = 200
	maxSkillNameLen    = 100
	maxSkillDescLen    = 1200
	maxSkillsText      = 64 << 10   // the whole list, as the model gets it
	toolDescribe       = "describe" // the loop's own, never offered to the model
	toolShell          = "shell"
	toolRead           = "read"
	toolWrite          = "write"
	toolEdit           = "edit"
	truncatedNoteStart = "[... "
)

// toolRequest is one line from the loop to the tool server: a call, or with
// Cancel set, the end of the call with that id.
type toolRequest struct {
	ID     int64           `json:"id"`
	Tool   string          `json:"tool,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	Cancel bool            `json:"cancel,omitempty"`
}

// toolReply is one line back: exactly one per call.
type toolReply struct {
	ID        int64  `json:"id"`
	Content   string `json:"content"`
	IsError   bool   `json:"is_error,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	// Image is the file `read` was asked for when it is an image: its bytes, no
	// type. The loop decides what they are.
	Image []byte `json:"image,omitempty"`
}

// description is describe's content: what the container is like.
type description struct {
	Network    string  `json:"network"` // one of the net* values
	HarnessCLI bool    `json:"harness_cli"`
	Skills     []skill `json:"skills,omitempty"`
}

type skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// The network modes a tool server reports, from the marks the wrapper leaves in
// the container's environment (scripts/sandbox/agent-in-podman.sh).
const (
	netNone  = "none"
	netProxy = "proxy"
	netIP    = "ip"
	netOpen  = "open"
	// netHarness reaches the harness server and nothing else.
	netHarness = "harness-only"
)

type shellArgs struct {
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeout_sec"`
}

// timeout is the seconds the command may run, inside the bounds.
func (a shellArgs) timeout() int {
	switch {
	case a.TimeoutSec <= 0:
		return defaultShellTimeoutSec
	case a.TimeoutSec > maxShellTimeoutSec:
		return maxShellTimeoutSec
	}
	return a.TimeoutSec
}

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"` // first line, from 1
	Limit  int    `json:"limit"`  // lines; 0 = as many as fit
}

type writeArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type editArgs struct {
	Path       string `json:"path"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all"`
}
