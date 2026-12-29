package cli

import "github.com/on-keyday/agent-harness/runner/protocol"

// SessionOpts is the one option bag for creating or resuming a session (the
// open-interactive path; it was also submit's until A3). It replaces the
// Submit/Interactive "…WithSelectorArgsAndCaps" ladders, whose 10-11 positional
// arguments — three of them adjacent strings (repo, resumeTaskID, agentProfile)
// and two adjacent bools — could be transposed with no compile error. Named
// fields make transposition impossible, and a new field is added here once
// instead of threaded through ~20 call sites (2026-07-16: agentProfile was added
// exactly that way, and it did not even earn a name in the method ladder).
//
// Zero value = a plain new task on any runner with the runner's default agent
// and NO capabilities. Every field is safe at zero: Selector's is
// RunnerSelectorKind_Any, and an authority part that is not named (GrantOpts) is
// the least one on a new task and the task's recorded one on a resume, so a
// caller that forgets a field fails CLOSED and never rewrites a resumed task.
type SessionOpts struct {
	Selector           protocol.RunnerSelector
	ExtraArgs          []string
	ResumeTaskID       string // hex; "" = new task
	ResumeConversation bool   // resume the agent's own conversation (--continue-equivalent)
	AgentProfile       string // "" = runner default; e.g. "codex"

	// GrantOpts is the authority written onto the task. On a resume a part is
	// re-granted when named and kept otherwise, so a caller resuming a task
	// names only what the user typed, never a session default.
	GrantOpts
	// RunOpts: Kind nil = interactive (a PTY); TaskKind_Stream spawns the
	// profile's stream adapter, whose frames carry neutral NDJSON;
	// TaskKind_Oneshot runs the profile's one-shot argv and needs a prompt
	// (A3, A-D29). An end condition needs a background run.
	//
	// The size is a detached session's only chance to get one: resizing is a
	// control frame on an attached stream, which needs exec_control, so a
	// session opened with -d by a spawner holding just `spawn` would stay 0x0
	// for its whole life. Measured 2026-08-18: codex's and agy's full-screen
	// TUIs paint nothing at that size. On an ATTACHED open it is not in the
	// request: the client sends it as the stream's first window-size frame,
	// when both halves are non-zero, and its own resize loop overwrites it with
	// the real terminal size moments later.
	RunOpts

	// ResumeExact, on a resume, takes every setting from the task's record:
	// the request must then carry no prompt, args, agent or authority, and
	// needs only the resume_exact capability.
	ResumeExact bool
	// Detached opens the session without attaching the caller: the server
	// creates no client stream, so the caller never holds the control seat
	// (which needs exec_control). The initial size then travels in the request,
	// because there is no stream to carry the window-size frame.
	Detached bool

	// Pillar A run mode (docs/superpowers/specs/2026-11-13-pillar-a-run-modes-design.md).
	// RunModeSet names the run mode (Background true = background, false =
	// foreground); unset, a resume keeps the task's own. A background run
	// requires a deadline. Prompt is the agent's first turn, in either mode,
	// carried on its own stream (at most protocol.PromptMax bytes).
	RunModeSet bool
	Background bool
	Prompt     string
}

// buildOpenInteractiveRequest constructs the wire OpenInteractiveRequest from
// SessionOpts, minus resumeTaskID (hex-parse error handled by the caller) and
// the X11 fields (set by the caller when x11 != nil). Shared by the native and
// wasm open-interactive paths so they cannot drift; also lets unit tests assert
// on the built request's fields (e.g. AgentProfile) without a live connection.
func buildOpenInteractiveRequest(repoPath string, opts SessionOpts) protocol.OpenInteractiveRequest {
	oi := protocol.OpenInteractiveRequest{}
	oi.SetRepoPath([]byte(repoPath))
	oi.Selector = opts.Selector
	oi.ExtraArgs = protocol.AgentArgsFromStrings(opts.ExtraArgs)
	oi.SetResumeConversation(opts.ResumeConversation)
	oi.SetAgentProfile([]byte(opts.AgentProfile))
	oi.SetResumeExact(opts.ResumeExact)
	oi.SetDetached(opts.Detached)
	oi.SetRunModeSet(opts.RunModeSet)
	oi.SetBackground(opts.Background)
	oi.Grant = opts.GrantOpts.block()
	run := opts.RunOpts
	if run.Kind == nil {
		kind := protocol.TaskKind_Interactive
		run.Kind = &kind
	}
	if !opts.Detached {
		run.SizeSet = false // the stream carries it (applyInitialWindowSize)
	}
	oi.Run = run.block()
	return oi
}
