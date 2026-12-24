package runner

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	agentexec "github.com/on-keyday/objtrsf/exec"
	"github.com/on-keyday/objtrsf/trsf"
)

// execRunDir returns the directory an exec runs in, and whether it is there.
//
// Two shapes, exactly as gitSourceFor resolves them. Normally it is the task's
// own worktree. Under NoWorktree the runner never made one and every task runs
// directly in the repo, so the repo IS the task's working directory — a runner
// configured that way used to refuse every exec, because this only knew the
// first shape.
//
// isWorktreeRoot rather than a bare Stat, for the reason git_query gives: an
// orphan directory left by a crashed cleanup still exists and holds no .git,
// and a command run inside it would act on something that is not the task's
// tree while reporting success.
//
// Existence is the WHOLE gate — not the task's status. A task that ended with
// uncommitted work KEEPS its worktree (RemoveIfClean declines to remove a dirty
// one) and running `git status` or `make test` in that tree is exactly what an
// operator wants then; one that ended clean had it removed and has nowhere to
// run. git_query's fallback for that case — run in the repo against the
// retained harness/<id> branch — is deliberately NOT copied: it is safe for a
// read-only git view and wrong for an arbitrary command, which would silently
// act on a different tree than the caller named.
func (s *Session) execRunDir(repoPath, taskIDHex string, noWorktree bool) (string, bool) {
	if noWorktree {
		st, err := os.Stat(repoPath)
		return repoPath, err == nil && st.IsDir()
	}
	wt := filepath.Join(repoPath, ".harness-worktrees", taskIDHex)
	return wt, isWorktreeRoot(wt)
}

// shellLineArgv wraps one command line for THIS host's shell.
//
// The choice is made here because this is the only party that knows. A caller
// handed an opaque command line — the ssh gateway, given one by `ssh host cmd`
// — cannot know whether the far side has `sh`, and hard-coding it worked on one
// Windows box only because Git for Windows had put sh on PATH.
//
// `cmd /c` on Windows follows what OpenSSH's own Windows server does with a
// remote command: the platform's default interpreter, not a POSIX one. A
// PowerShell variant is deliberately not offered yet — nothing has asked, and
// inventing a second spelling before someone needs it is how a knob nobody uses
// gets a bug nobody notices.
func shellLineArgv(argv []string, sshdParent bool) ([]string, error) {
	if len(argv) != 1 {
		// The wire says one element. More than one means the caller built an
		// argv AND asked for shell interpretation, which cannot both be meant.
		return nil, fmt.Errorf("shell_line needs exactly one argv element, got %d", len(argv))
	}
	if runtime.GOOS == "windows" {
		shell := "cmd"
		if sshdParent {
			// The SHELL is what gets renamed, not a wrapper around it. A
			// wrapper that then ran cmd would sit one step further up the
			// chain with cmd between it and the command, and the check this
			// serves compares the NAME of each ancestor in turn — it would
			// find cmd first and be no better off.
			p, serr := stageSSHDShim()
			if serr != nil {
				return nil, serr
			}
			shell = p
		}
		return []string{shell, "/c", argv[0]}, nil
	}
	if sshdParent {
		// Refused rather than ignored. The caller asked for a property the
		// command will not have, and running it anyway would report success
		// for something that did not happen.
		//
		// "not wired" rather than "is a Windows mechanism": nothing about
		// giving a process a chosen name is Windows-shaped. It is only asked
		// for on Windows because that is the only bootstrap that searches its
		// ancestry by name — the POSIX one passes its own pid instead.
		return nil, fmt.Errorf("sshd_parent is not wired on %s (only Windows runners stage the shim)", runtime.GOOS)
	}
	return []string{"sh", "-c", argv[0]}, nil
}

// execCancels holds the cancel func of every exec this runner is running, so a
// close_exec_run request can stop one. Keyed by the server-assigned exec id.
type execCancels struct {
	mu sync.Mutex
	m  map[uint64]context.CancelFunc
}

func (c *execCancels) put(id uint64, cancel context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[uint64]context.CancelFunc{}
	}
	c.m[id] = cancel
}

func (c *execCancels) take(id uint64) context.CancelFunc {
	c.mu.Lock()
	defer c.mu.Unlock()
	cancel := c.m[id]
	delete(c.m, id)
	return cancel
}

// execPtyRefusal reports why a request's terminal settings cannot be honoured,
// or "" when they can. Refused rather than adjusted: each case is a caller
// asking for something the child would not get.
func execPtyRefusal(req *protocol.RunnerExecRunRequest, term []byte) string {
	if req.Pty() && !req.StdinEnabled() {
		return "pty needs stdin_enabled: a terminal child's stdin is the terminal"
	}
	if len(term) > 0 && !req.Pty() {
		return "term is set without pty: TERM is applied only to a terminal"
	}
	if err := protocol.ValidateExecTerm(string(term)); err != nil {
		return err.Error()
	}
	return ""
}

// execPtyEnv applies the request's TERM under a PTY. Appended last so it wins
// over the inherited one (the last duplicate is what the child sees).
func execPtyEnv(env []string, req *protocol.RunnerExecRunRequest, term []byte) []string {
	if req.Pty() && len(term) > 0 {
		env = append(env, "TERM="+string(term))
	}
	return env
}

// handleExecRun runs one argv in a task's worktree and reports the outcome.
//
// Where it runs (exec-place spec P3): host=1 was admitted through exec_host
// and runs on this host. host=0 was admitted through exec_run and runs where
// the task's agent runs, which this runner's own profiles decide
// (ProfileSet.ExecPlace) — through the profile's exec entry when it is
// isolated, on this host when it is not, and not at all when it is isolated
// with no entry.
//
// The data plane is the call the event-stream task kind already makes
// (runner/streamtask.go): ptyEnabled=false unless the request sets pty, so
// stdout and stderr arrive as separate frame types instead of interleaved on
// one PTY. That separation is the reason this verb exists rather than reusing
// `session exec`; a pty exec is the caller choosing a terminal over it.
func (s *Session) handleExecRun(ctx context.Context, req *protocol.RunnerExecRunRequest) {
	log := s.logger()
	taskIDHex := hex.EncodeToString(req.TaskId.Id[:])

	finish := func(kind protocol.ExecEventKind, code int32, detail string) {
		m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_ExecRunFinished}
		body := protocol.ExecRunFinished{ExecId: req.ExecId, ExitCode: code, Kind: kind}
		body.Detail = []byte(detail)
		m.SetExecRunFinished(body)
		data := m.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})
		_ = s.Sender.Send(data)
	}

	// The command arrives on its own stream (RunnerExecRunRequest.body_stream_id)
	// so it never has to fit one UDP datagram. A body that cannot be had is
	// still REPORTED: the exec id is in the envelope, and returning silently
	// would leave the client waiting on the outcome forever.
	raw, berr := waitForStreamBody(ctx, s.Streams, trsf.StreamID(req.BodyStreamId), "exec body")
	var body protocol.RunnerExecRunBody
	if berr == nil {
		berr = body.DecodeExactCopy(raw)
	}
	if berr != nil {
		log.Error("exec_run: body", "exec_id", req.ExecId, "err", berr)
		if s.Streams != nil {
			if st := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId)); st != nil {
				_ = st.CloseBoth()
			}
		}
		finish(protocol.ExecEventKind_Failed, -1, "exec body: "+berr.Error())
		return
	}
	repoPath := string(body.RepoPath)

	stream := peer.WaitForBidirectionalStream(ctx, s.Streams, trsf.StreamID(req.StreamId))
	if stream == nil {
		log.Error("exec_run: stream not visible", "stream_id", req.StreamId)
		finish(protocol.ExecEventKind_Failed, -1, "exec stream not visible")
		return
	}

	// The repo path came from the SERVER's task record, so re-validate it here
	// the way buildGitResult does: the runner decides what it will run in.
	// AllowedRoots empty means an unconfigured Session (tests).
	if s.rootsConfigured() && !s.heldOrRoot(repoPath, taskIDHex) {
		_ = stream.CloseBoth()
		finish(protocol.ExecEventKind_Failed, -1, "repo is not one of this runner's --roots: "+repoPath)
		return
	}
	dir, ok := s.execRunDir(repoPath, taskIDHex, s.modeFor(repoPath, req.ModePresent(), req.NoWorktree(), false).noWorktree)
	if !ok {
		_ = stream.CloseBoth()
		finish(protocol.ExecEventKind_Failed, -1, "no worktree for task "+taskIDHex)
		return
	}
	if body.Argv.ArgvLen == 0 || len(body.Argv.Argv) == 0 {
		_ = stream.CloseBoth()
		finish(protocol.ExecEventKind_Failed, -1, "empty argv")
		return
	}
	if why := execPtyRefusal(req, body.Term); why != "" {
		_ = stream.CloseBoth()
		finish(protocol.ExecEventKind_Failed, -1, why)
		return
	}

	argv, why := execPlaceArgv(s.profilesFor(taskIDHex, string(body.AgentProfile)), req, &body)
	if why != "" {
		_ = stream.CloseBoth()
		finish(protocol.ExecEventKind_Failed, -1, why)
		return
	}
	// The child sees what a task in this tree sees. Needing something else is
	// what `env VAR=x <cmd>` in the argv is for.
	env := BuildAgentEnv(AgentEnvSpec{
		ServerCID:    s.ServerCID,
		RunnerID:     s.runnerCanonicalRunnerID(),
		TaskID:       req.TaskId,
		RepoPath:     repoPath,
		Hostname:     s.Hostname,
		WSPath:       s.WSPath,
		AuthTicket:   body.AuthTicket,
		BinDir:       s.BinDir,
		ServerPubKey: s.ServerPubKey,
		ProxyVia:     s.ProxyVia,
	})
	env = append(env, AgentCwdEnv(dir)...)
	env = execPtyEnv(env, req, body.Term)

	// A cancellable context so close_exec_run can stop the child. Closing the
	// stream would not: the frame pump reads EOF and ends its input goroutine
	// while the process runs on.
	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.execCancels.put(req.ExecId, cancel)
	defer s.execCancels.take(req.ExecId)

	var exitCode int32 = -1
	kind := protocol.ExecEventKind_Failed
	var detail string
	runErr := agentexec.ExecuteCommandWithOption(execCtx, stream, log,
		argv[0], argv[1:], dir,
		// No PTY unless asked: separate stdout and stderr is the point of this
		// verb. A PTY is for a caller that wants a terminal — `ssh -t` through
		// the gateway, `exec -t` — and gives that separation up.
		//
		// Known limit: objtrsf's PTY branch does not apply KillProcessTree. A
		// kill ends the shell; the kernel hangs up its foreground job, and a
		// background job that ignores SIGHUP can outlive the exec.
		req.Pty(),
		env,
		agentexec.ExecuteOption{
			// The caller told us whether it will send stdin. When it will not
			// — the TUI, the WebUI, a CLI invocation with a terminal attached —
			// the child gets /dev/null rather than a pipe: EOF from the first
			// read, with no window in which its stdin is open and empty.
			//
			// This flag reached the runner and was IGNORED until now, which is
			// what made `exec <task> -- bash` from the TUI hang forever with
			// the shell waiting on an EOF nobody was going to send.
			StdinDevNull: !req.StdinEnabled(),
			// An exec that is stopped must stop everything it started. Without
			// this, `sh -c 'make test'` leaves make's children running when the
			// operator kills it — and worse, they inherit the child's stdout, so
			// this call never returns and the runner leaks a goroutine parked on
			// a stream the server has already forgotten.
			KillProcessTree: true,
			OnProcessExit: func(st *os.ProcessState, werr error) {
				// The CHILD's own code, read from ProcessState rather than
				// inferred from an error: the errgroup inside agentexec
				// surfaces whichever goroutine failed first, and a teardown
				// error routinely beats the exit status to it.
				if st != nil {
					exitCode = int32(st.ExitCode())
					kind = protocol.ExecEventKind_Exited
					return
				}
				if werr != nil {
					detail = werr.Error()
				}
			},
		})
	if kind != protocol.ExecEventKind_Exited {
		// The child never ran. Report WHY rather than inventing an exit code:
		// 127 is a shell's convention and there is no shell in this path.
		if detail == "" && runErr != nil {
			detail = runErr.Error()
		}
		if detail == "" {
			detail = fmt.Sprintf("exec %q did not start", argv[0])
		}
		if execCtx.Err() != nil {
			kind = protocol.ExecEventKind_Killed
			detail = "cancelled"
		}
	}
	finish(kind, exitCode, detail)
}

// handleCloseExecRun cancels a running exec. Unknown ids are ignored: the exec
// may have finished between the operator's kill and this arriving.
func (s *Session) handleCloseExecRun(req *protocol.CloseExecRunRequest) {
	if cancel := s.execCancels.take(req.ExecId); cancel != nil {
		cancel()
	}
}

// execPlaceArgv is the argv this host runs for an exec, or why it must not
// run (exec-place spec P3). A host exec (req.Host, admitted through
// exec_host) is the request's argv as it is. Any other runs where the task's
// agent runs, which the runner reads from its own profile of the task's
// recorded name (ProfileSet.ExecPlace): through that profile's entry, on the
// host when the profile is not isolated, and not at all when the profile is
// isolated with no entry or is not this runner's. profiles is the task's own
// (Session.profilesFor).
func execPlaceArgv(profiles ProfileSet, req *protocol.RunnerExecRunRequest, body *protocol.RunnerExecRunBody) (argv []string, refusal string) {
	var entry []string
	if !req.Host() {
		entry, refusal = profiles.ExecPlace(string(body.AgentProfile))
		if refusal != "" {
			return nil, refusal
		}
	}
	argv = make([]string, 0, len(entry)+len(body.Argv.Argv))
	for i := range body.Argv.Argv {
		argv = append(argv, string(body.Argv.Argv[i].Arg))
	}
	if req.ShellLine() {
		if len(entry) > 0 && req.SshdParent() {
			// The shim is a copy of THIS host's shell; behind an exec entry
			// the command's parent is a process of another place.
			return nil, "sshd_parent is not available through an exec entry"
		}
		var err error
		if argv, err = shellLineArgv(argv, req.SshdParent()); err != nil {
			return nil, err.Error()
		}
	}
	// The entry is this host's program; what it runs, where the task's agent
	// runs, is the argv after it — a shell line's `sh -c` included.
	return append(append([]string(nil), entry...), argv...), ""
}
