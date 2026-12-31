//go:build !js

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"strings"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/agent"
	"github.com/on-keyday/agent-harness/cli/sshgw"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/iplink"
	"github.com/on-keyday/agent-harness/runner/agentskills"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// cliVerbs implements verb.CLIDispatch: one method per verb the declaration
// gives this surface.
//
// It replaces main()'s 29-case switch over the first word plus, inside eight
// of those cases, a hand-written walk over the second and third. That shape is
// why `harness-cli` could carry a verb the table did not know (three of them
// did) and why the table could carry one the CLI never reached: nothing
// compared the two lists, and the completeness TESTS that did compare them
// only saw what they were told to look at.
//
// Go has no exhaustive switch. A type that misses a method does not build,
// which is what turns coverage from a test into a build property.
//
// What stays per-surface is the BODIES (D3): these return an error, print to
// stdout, and reach cli.Client directly, none of which the TUI does.
type cliVerbs struct {
	ctx context.Context
	// out is where a body writes its result. The CLI sets it to os.Stdout;
	// the MCP consumer sets it to a buffer so one tool call's output is
	// captured without swapping the process-global stdout. A nil out means
	// os.Stdout, so a cliVerbs built without one (a test) behaves as the CLI
	// does.
	out io.Writer
	// in is where a body reads input from: os.Stdin on the command line. The
	// MCP consumer sets a reader that fails, because its stdin is the
	// JSON-RPC stream. A nil in means os.Stdin.
	in io.Reader
	// errOut is where a body writes what the command line shows on stderr --
	// summaries, warnings, a per-id failure. The MCP consumer captures it
	// into the tool result (spec D20); fd 2 there is only the client's log.
	// A nil errOut means os.Stderr.
	errOut io.Writer
	// cid resolves the server ConnectionID, dying on a bad one. A function
	// rather than a value because resolution reads flags, env and the
	// workspace file, and a verb that never dials (version, caps, skill,
	// workspace) must not pay for it or fail on it.
	cid func() objproto.ConnectionID
}

var _ verb.CLIDispatch[error] = cliVerbs{}

// stdout is the sink a body writes its result to. It falls back to os.Stdout
// so a cliVerbs built without an out (a test) behaves as the CLI does.
func (h cliVerbs) stdout() io.Writer {
	if h.out != nil {
		return h.out
	}
	return os.Stdout
}

// stdin is where a body reads input from, falling back to os.Stdin as stdout
// falls back to os.Stdout.
func (h cliVerbs) stdin() io.Reader {
	if h.in != nil {
		return h.in
	}
	return os.Stdin
}

// stderr is where a body writes what the command line shows on stderr,
// falling back to os.Stderr as stdout falls back to os.Stdout.
func (h cliVerbs) stderr() io.Writer {
	if h.errOut != nil {
		return h.errOut
	}
	return os.Stderr
}

// baseCtx is the context a body's calls derive from, falling back to
// context.Background() as stdout falls back to os.Stdout. Bodies use h.ctx
// itself; this is for the MCP server, which derives one context per call.
func (h cliVerbs) baseCtx() context.Context {
	if h.ctx != nil {
		return h.ctx
	}
	return context.Background()
}

// exitCodeError ends the command line with code, printing msg to stderr when
// it is not empty. It replaces os.Exit in a verb's body: one harness-cli
// process serves many MCP tool calls, and a body that exited would end them
// all. die() turns it back into the exit the command line always had.
type exitCodeError struct {
	code int
	msg  string
}

func (e exitCodeError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return fmt.Sprintf("exit status %d", e.code)
}

// dial opens the one connection a verb's body needs. Callers close it.
func (h cliVerbs) dial() (*cli.Client, error) {
	return cli.Dial(h.ctx, h.cid(), protocol.ClientSurface_Cli)
}

// withClient runs fn against a dialed client, closing it afterwards. Most
// bodies are exactly this, and the four that were written out by hand each
// spelled the deferred Close a little differently.
func (h cliVerbs) withClient(fn func(c *cli.Client) error) error {
	c, err := h.dial()
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(c)
}

// --- file ---------------------------------------------------------------

func (h cliVerbs) FilePush(a verb.FilePushAction) error {
	return h.withClient(func(c *cli.Client) error {
		route, err := verb.ParseDataPlaneRoute(a.Route)
		if err != nil {
			return err
		}
		opts := cli.FilePushOpts{Force: a.Force, MkdirParents: a.Parents, Route: route}
		if a.Recursive {
			return c.FilePushDir(h.ctx, a.TaskID, a.LocalSrc, a.RemoteDst, opts)
		}
		return c.FilePush(h.ctx, a.TaskID, a.LocalSrc, a.RemoteDst, opts)
	})
}

func (h cliVerbs) FilePull(a verb.FilePullAction) error {
	return h.withClient(func(c *cli.Client) error {
		route, err := verb.ParseDataPlaneRoute(a.Route)
		if err != nil {
			return err
		}
		if a.Recursive {
			// The --offset/--length combination is refused in Build, which
			// every surface goes through.
			return c.FilePullDir(h.ctx, a.TaskID, a.RemoteSrc, a.LocalDst, a.Force, route)
		}
		return c.FilePull(h.ctx, a.TaskID, a.RemoteSrc, a.LocalDst,
			cli.FileTransferRange{Offset: a.Offset, Length: a.Length}, a.Force, route)
	})
}

func (h cliVerbs) FileLs(a verb.FileLsAction) error {
	return h.withClient(func(c *cli.Client) error {
		route, err := verb.ParseDataPlaneRoute(a.Route)
		if err != nil {
			return err
		}
		return c.FileLs(h.ctx, a.TaskID, a.RelPath, route, h.stdout())
	})
}

func (h cliVerbs) FileMkdir(a verb.FileMkdirAction) error {
	return h.withClient(func(c *cli.Client) error {
		route, err := verb.ParseDataPlaneRoute(a.Route)
		if err != nil {
			return err
		}
		return c.FileMkdir(h.ctx, a.TaskID, a.RelPath, a.Parents, route)
	})
}

func (h cliVerbs) FileDelete(a verb.FileDeleteAction) error {
	return h.withClient(func(c *cli.Client) error {
		route, err := verb.ParseDataPlaneRoute(a.Route)
		if err != nil {
			return err
		}
		if a.Recursive {
			return c.FileDeleteDir(h.ctx, a.TaskID, a.RelPath, a.Force, route)
		}
		return c.FileDelete(h.ctx, a.TaskID, a.RelPath, route)
	})
}

func (h cliVerbs) FileEdit(a verb.FileEditAction) error {
	return h.withClient(func(c *cli.Client) error {
		route, err := verb.ParseDataPlaneRoute(a.Route)
		if err != nil {
			return err
		}
		return runFileEdit(h.ctx, c, a.TaskID, a.RelPath, route)
	})
}

func (h cliVerbs) FileNew(a verb.FileNewAction) error {
	return h.withClient(func(c *cli.Client) error {
		route, err := verb.ParseDataPlaneRoute(a.Route)
		if err != nil {
			return err
		}
		return runFileNew(h.ctx, c, a.TaskID, a.RelPath, route)
	})
}

// --- the top-level verbs ------------------------------------------------

// requireRepo refuses a spawn whose repo the ladder could not fill.
//
// It cannot be a declared rule: the ladder's env and workspace tiers are
// applied AFTER Validate runs, so a table-side "required" would refuse a line
// that HARNESS_REPO_PATH was about to answer. It cannot be per-verb either --
// it was, inside parseSpawn, and moving the three spawn verbs onto the
// generated parser dropped it, so a spawn with no repo dialed the server and
// sent an empty one instead of exiting 2 without connecting.
func requireRepo(name string, a verb.SpawnAction) error {
	if a.Repo != "" || a.ResumeTaskID != "" {
		return nil
	}
	return fmt.Errorf("%s: --repo or HARNESS_REPO_PATH required (must match a runner's RepoPath verbatim) — "+
		"except when --resume is set, which uses the existing task's repo", name)
}

func (h cliVerbs) Ls(a verb.ListAction) error {
	finished := verb.FinishedDefault
	if a.Finished != nil {
		finished = *a.Finished
	}
	var o cli.TaskOrder
	if a.Order != "" {
		var err error
		if o, err = cli.ParseTaskOrder(a.Order); err != nil {
			return err
		}
	}
	return h.withClient(func(c *cli.Client) error {
		c.OnlyUser(a.User)
		switch {
		case a.Parents:
			return c.ListParents(h.ctx, h.stdout(), cli.ListParentsOpts{Tree: a.Tree, JSON: a.JSON, Order: o}, finished)
		case a.Order != "":
			return c.ListOrdered(h.ctx, h.stdout(), o, a.JSON, finished)
		case a.Tree:
			return c.ListTree(h.ctx, h.stdout(), finished)
		case a.JSON:
			return c.ListJSON(h.ctx, h.stdout(), finished)
		}
		return c.List(h.ctx, h.stdout(), finished)
	})
}

func (h cliVerbs) Conns(a verb.ConnsAction) error {
	if a.Trsf {
		// A different question about the same connections, so it shares the
		// verb rather than inventing one: --trsf asks what each connection's
		// transport is doing, where the bare form asks which exist.
		return h.withClient(func(c *cli.Client) error {
			peer, perr := cli.TrsfPeerFor(a.Runner, a.Client)
			if perr != nil {
				return perr
			}
			return runTrsf(h.ctx, c, peer, a.Watch, a.JSON, h.stdout())
		})
	}
	if a.Follow {
		var err error
		if a.JSON {
			err = cli.WatchConnsJSON(h.ctx, h.cid(), h.stdout())
		} else {
			err = cli.WatchConns(h.ctx, h.cid(), h.stdout())
		}
		if err != nil && err != context.Canceled {
			return err
		}
		return nil
	}
	conns, err := cli.ConnList(h.ctx, h.cid())
	if err != nil {
		return err
	}
	if a.JSON {
		for i := range conns {
			fmt.Fprintln(h.stdout(), cli.ConnInfoJSONLine(&conns[i]))
		}
		return nil
	}
	for _, line := range cli.ConnInfoLines(conns) {
		fmt.Fprintln(h.stdout(), line)
	}
	return nil
}

// Overview prints the one-screen summary (cli.BuildOverview), or its JSON.
func (h cliVerbs) Overview(a verb.OverviewAction) error {
	return h.withClient(func(c *cli.Client) error {
		now := time.Now()
		o, err := c.OverviewWith(h.ctx, now)
		if err != nil {
			return err
		}
		if a.JSON {
			return json.NewEncoder(h.stdout()).Encode(o)
		}
		cli.WriteOverview(h.stdout(), o, now)
		return nil
	})
}

// Topology prints the machines, their runners and tasks as a tree under the
// server (cli.BuildTopology), or its JSON.
func (h cliVerbs) Topology(a verb.TopologyAction) error {
	return h.withClient(func(c *cli.Client) error {
		top, err := c.TopologyWith(h.ctx)
		if err != nil {
			return err
		}
		if a.JSON {
			return json.NewEncoder(h.stdout()).Encode(top)
		}
		cli.WriteTopology(h.stdout(), top)
		return nil
	})
}

func (h cliVerbs) Cancel(a verb.CancelAction) error {
	return cli.Cancel(h.ctx, h.cid(), a.TaskID)
}

func (h cliVerbs) Notify(a verb.NotifyAction) error {
	return cli.Notify(h.ctx, h.cid(), a.Level, a.Title, a.Text, h.stderr())
}

func (h cliVerbs) Watch(a verb.CatalogAction) error {
	return cli.Watch(h.ctx, h.cid(), h.stdout())
}

func (h cliVerbs) NotifyWatch(a verb.CatalogAction) error {
	return cli.WatchNotificationsText(h.ctx, h.cid(), h.stdout())
}

func (h cliVerbs) Prune(a verb.PruneAction) error {
	return cli.Prune(h.ctx, h.cid(), a.Before, a.TaskIDs, h.stdout())
}

func (h cliVerbs) Restore(a verb.RestoreAction) error {
	// --list and the bare form are the same request: listing is what the verb
	// does when it is not given ids to act on.
	ids := a.TaskIDs
	if a.List {
		ids = nil
	}
	return cli.Restore(h.ctx, h.cid(), ids, h.stdout())
}

// --- the catalogs: no connection, so no cid() ---------------------------

func (h cliVerbs) Caps(a verb.CatalogAction) error {
	return cli.WriteCaps(h.stdout(), a.JSON)
}

func (h cliVerbs) Whoami(a verb.CatalogAction) error {
	c, err := cli.Dial(h.ctx, h.cid(), protocol.ClientSurface_Cli)
	if err != nil {
		return fmt.Errorf("dial server: %w", err)
	}
	defer c.Close()
	resp, err := cli.WhoAmIWith(h.ctx, c)
	if err != nil {
		return err
	}
	// The answer carries each grant condition's marker only; the bodies come
	// from the caller's own row (grant conditions C6). Without them the
	// markers print "(condition unknown)", and stderr says why.
	conds, cerr := cli.SelfGrantConditions(h.ctx, c, resp)
	if cerr != nil {
		fmt.Fprintf(h.stderr(), "whoami: %v\n", cerr)
	}
	return cli.WriteWhoAmIWith(h.stdout(), resp, conds, a.JSON)
}

func (h cliVerbs) Version(a verb.CatalogAction) error {
	return writeVersion(h.stdout(), a.JSON)
}

// SkillLs answers `skill ls`, the positional spelling of --list.
func (h cliVerbs) SkillLs(a verb.CatalogAction) error {
	a.List = true
	return h.Skill(a)
}

func (h cliVerbs) Skill(a verb.CatalogAction) error {
	if a.List {
		names, err := agentskills.List()
		if err != nil {
			return fmt.Errorf("skill list: %w", err)
		}
		for _, n := range names {
			fmt.Fprintln(h.stdout(), n)
			if d, derr := agentskills.Description(n); derr == nil && d != "" {
				fmt.Fprintf(h.stdout(), "    %s\n", d)
			}
		}
		return nil
	}
	// Not an Exclusive rule: a Rule naming a positional counts it as given when
	// ANY positional is, so `skill <name> --files` would be refused too.
	if a.File != "" && (a.Files || a.Extract != "") {
		return fmt.Errorf("skill: name a file, or use --files / --extract, not both")
	}
	name := a.Name
	if name == "" {
		name = "harness-cli"
	}
	switch {
	case a.Files:
		files, err := agentskills.Files(name)
		if err != nil {
			return skillErr(name, err)
		}
		for _, f := range files {
			fmt.Fprintln(h.stdout(), f)
		}
		return nil
	case a.Extract != "":
		written, err := agentskills.Extract(name, a.Extract, a.Force)
		for _, w := range written {
			fmt.Fprintln(h.stdout(), w)
		}
		if err != nil {
			return skillErr(name, err)
		}
		return nil
	case a.File != "":
		b, err := agentskills.File(name, a.File)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				if files, ferr := agentskills.Files(name); ferr == nil {
					return fmt.Errorf("skill %s: no file %q (files: %s)", name, a.File, strings.Join(files, ", "))
				}
			}
			return skillErr(name, err)
		}
		h.stdout().Write(b)
		return nil
	}
	md, err := agentskills.Skill(name)
	if err != nil {
		avail, lerr := agentskills.List()
		if lerr == nil {
			return fmt.Errorf("skill %q: %w (available: %s)", name, err, strings.Join(avail, ", "))
		}
		return fmt.Errorf("skill %q: %w", name, err)
	}
	h.stdout().Write(md)
	return nil
}

// skillErr names the available skills when the name is unknown, the way the
// bare `skill <name>` form does.
func skillErr(name string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		if avail, lerr := agentskills.List(); lerr == nil {
			return fmt.Errorf("skill %q: %w (available: %s)", name, err, strings.Join(avail, ", "))
		}
	}
	return fmt.Errorf("skill %q: %w", name, err)
}

// --- git ----------------------------------------------------------------
//
// One dial and one renderer for all six, which is what runGit's tail was.
// The task id is not in the action: `git log <task-id>` puts it in the MIDDLE
// of the path, so main peels it off and writes it in before dispatching.

func (h cliVerbs) gitQuery(a verb.GitAction, q func(*cli.Client, cli.GitQuery) (*cli.GitResult, error)) error {
	return h.withClient(func(c *cli.Client) error {
		res, err := q(c, cli.GitQuery{
			BaseRev: a.BaseRev, TargetRev: a.TargetRev, Path: a.Path, Subrepo: a.Subrepo,
			MaxCommits: a.Max, MaxBytes: a.MaxBytes, SubmoduleDiff: a.Submodule,
		})
		if err != nil {
			return err
		}
		if err := res.Err(); err != nil {
			return err
		}
		renderGitResult(h.stdout(), res, isTTY(h.stdout()))
		if res.Note != "" {
			fmt.Fprintln(h.stderr(), "note: "+res.Note)
		}
		return nil
	})
}

func (h cliVerbs) GitLog(a verb.GitAction) error {
	return h.gitQuery(a, func(c *cli.Client, q cli.GitQuery) (*cli.GitResult, error) {
		return c.GitLog(h.ctx, a.TaskID, q)
	})
}

func (h cliVerbs) GitDiff(a verb.GitAction) error {
	return h.gitQuery(a, func(c *cli.Client, q cli.GitQuery) (*cli.GitResult, error) {
		if a.Staged {
			q.Target = protocol.GitDiffTarget_Index
		} else if a.TargetRev != "" {
			q.Target = protocol.GitDiffTarget_Rev
		}
		return c.GitDiff(h.ctx, a.TaskID, q)
	})
}

func (h cliVerbs) GitShow(a verb.GitAction) error {
	return h.gitQuery(a, func(c *cli.Client, q cli.GitQuery) (*cli.GitResult, error) {
		return c.GitShow(h.ctx, a.TaskID, q)
	})
}

func (h cliVerbs) GitStatus(a verb.GitAction) error {
	return h.gitQuery(a, func(c *cli.Client, q cli.GitQuery) (*cli.GitResult, error) {
		return c.GitStatus(h.ctx, a.TaskID, q)
	})
}

func (h cliVerbs) GitSubrepos(a verb.GitAction) error {
	return h.gitQuery(a, func(c *cli.Client, q cli.GitQuery) (*cli.GitResult, error) {
		return c.GitSubrepos(h.ctx, a.TaskID, q)
	})
}

func (h cliVerbs) GitFile(a verb.GitAction) error {
	return h.gitQuery(a, func(c *cli.Client, q cli.GitQuery) (*cli.GitResult, error) {
		if a.Staged {
			q.Target = protocol.GitDiffTarget_Index
		} else if a.TargetRev != "" {
			// `git file --rev X` reads the copy AT X, so the revision is the
			// query's base and the target names which side to read.
			q.Target = protocol.GitDiffTarget_Rev
			q.BaseRev = a.TargetRev
			q.TargetRev = ""
		}
		return c.GitFile(h.ctx, a.TaskID, q)
	})
}

// --- exec ---------------------------------------------------------------

func (h cliVerbs) Exec(a verb.ExecRunAction) error { return runExecAction(h.ctx, h.cid(), a) }

func (h cliVerbs) ExecLs(a verb.ExecRunAction) error {
	execs, err := cli.ExecRunList(h.ctx, h.cid(), a.TaskFilter)
	if err != nil {
		return err
	}
	if a.JSON {
		for i := range execs {
			fmt.Fprintln(h.stdout(), cli.ExecRunInfoJSONLine(&execs[i]))
		}
		return nil
	}
	for _, line := range cli.ExecRunInfoLines(execs) {
		fmt.Fprintln(h.stdout(), line)
	}
	return nil
}

func (h cliVerbs) ExecKill(a verb.ExecRunAction) error {
	if len(a.ExecIDs) == 0 {
		return fmt.Errorf("usage: harness-cli exec kill <exec-id> [<exec-id> ...]")
	}
	// Every id, even after one fails. Returning on the first error made
	// `exec kill 1 2 3` with a stale first id stop before touching 2 and 3 --
	// while the TUI, whose comment says "as on the CLI", killed them. One
	// declared verb, two meanings, decided by which id went away first.
	var failed error
	for _, id := range a.ExecIDs {
		if err := cli.ExecRunKill(h.ctx, h.cid(), id); err != nil {
			fmt.Fprintf(h.stderr(), "exec kill %d: %v\n", id, err)
			failed = err
			continue
		}
		fmt.Fprintf(h.stdout(), "killed exec %d\n", id)
	}
	return failed
}

func (h cliVerbs) ExecTap(a verb.ExecTapAction) error {
	filter, ferr := cli.ParseExecTapFilter(a.Chan)
	if ferr != nil {
		return ferr
	}
	tctx, cancel := interruptContext("exec tap", h.ctx)
	defer cancel()
	return cli.RunExecTapDial(tctx, h.cid(), a.ExecID, cli.ExecTapOpts{
		Filter: filter, MaxRecordBytes: a.MaxRecordBytes, Mode: cli.TapModeByName(a.Mode),
	}, h.stdout())
}

// --- forward ------------------------------------------------------------

func (h cliVerbs) ForwardLs(a verb.ForwardLsAction) error {
	forwards, err := cli.PortForwardList(h.ctx, h.cid(), cli.ForwardListQuery{
		Task: a.TaskFilter, AskEndpoints: a.Drops,
	})
	if err != nil {
		return err
	}
	if a.JSON {
		for i := range forwards {
			fmt.Fprintln(h.stdout(), cli.PortForwardInfoJSONLine(&forwards[i]))
		}
		return nil
	}
	for _, line := range cli.PortForwardInfoLines(forwards) {
		fmt.Fprintln(h.stdout(), line)
	}
	return nil
}

func (h cliVerbs) ForwardKill(a verb.ForwardKillAction) error {
	// Every id, even after one fails -- see ExecKill.
	var failed error
	for _, id := range a.ForwardIDs {
		if err := cli.KillPortForward(h.ctx, h.cid(), id); err != nil {
			fmt.Fprintf(h.stderr(), "forward kill %d: %v\n", id, err)
			failed = err
			continue
		}
		fmt.Fprintf(h.stdout(), "killed forward %d\n", id)
	}
	return failed
}

func (h cliVerbs) ForwardTap(a verb.ForwardTapAction) error {
	filter, ferr := cli.ParseTapFilter(a.Dir)
	if ferr != nil {
		return ferr
	}
	tctx, cancel := interruptContext("forward tap", h.ctx)
	defer cancel()
	return cli.RunForwardTapDial(tctx, h.cid(), a.ForwardID, cli.ForwardTapOpts{
		Filter: filter, MaxRecordBytes: a.MaxRecordBytes, Mode: cli.TapModeByName(a.Mode),
	}, h.stdout())
}

// --- server / board / agent --------------------------------------------

func (h cliVerbs) ServerDialRunner(a verb.ServerDialRunnerAction) error {
	targetCID, err := objproto.ParseConnectionID(a.RunnerCID,
		objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
	if err != nil {
		return fmt.Errorf("parse runner-cid: %w", err)
	}
	via, err := cli.ParseDialVia(a.Via)
	if err != nil {
		return err
	}
	resp, err := cli.ServerDialRunner(h.ctx, h.cid(), targetCID, via)
	if err != nil {
		return err
	}
	line, _ := cli.FormatServerDialRunner(a.RunnerCID, a.Via, resp.Status)
	fmt.Fprintln(h.stdout(), line)
	if resp.Status != protocol.DialRunnerStatus_Ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) ServerLog(a verb.ServerLogAction) error {
	snap, err := cli.HostLogServer(h.ctx, h.cid(), cli.HostLogOpts{
		HasOffset: a.HasOffset, Offset: a.Offset, MaxBytes: a.MaxBytes,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(h.stderr(), "# %s\n", cli.FormatHostLogHeader("server", snap))
	if len(snap.Data) > 0 {
		_, err = h.stdout().Write(snap.Data)
		return err
	}
	return nil
}

// --- runner keys ---------------------------------------------------------

func (h cliVerbs) RunnerEnroll(a verb.RunnerEnrollAction) error {
	key, err := hex.DecodeString(a.PubKey)
	if err != nil {
		return fmt.Errorf("runner enroll: %w", err)
	}
	st, err := cli.RunnerEnroll(h.ctx, h.cid(), key, a.Label, a.Bind, a.Serves)
	if err != nil {
		return err
	}
	fmt.Fprintln(h.stdout(), cli.FormatRunnerEnroll(st, key, a.Label, a.Bind, a.Serves))
	if st != protocol.RunnerKeyStatus_Ok && st != protocol.RunnerKeyStatus_AlreadyEnrolled {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerKeys(a verb.RunnerKeysAction) error {
	rows, err := cli.RunnerKeys(h.ctx, h.cid())
	if err != nil {
		return err
	}
	if a.JSON {
		fmt.Fprint(h.stdout(), cli.FormatRunnerKeysJSON(rows))
		return nil
	}
	fmt.Fprint(h.stdout(), cli.FormatRunnerKeys(rows))
	return nil
}

func (h cliVerbs) RunnerServes(a verb.RunnerServesAction) error {
	serves, err := verb.ParseServes(a.Serves)
	if err != nil {
		return fmt.Errorf("runner serves: %w", err)
	}
	st, key, err := cli.RunnerServes(h.ctx, h.cid(), a.Prefix, serves)
	if err != nil {
		return err
	}
	out, ok := cli.FormatRunnerServes(st, key, serves)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerUnenroll(a verb.RunnerUnenrollAction) error {
	st, res, err := cli.RunnerUnenroll(h.ctx, h.cid(), a.Prefix, a.Force)
	if err != nil {
		return err
	}
	out, ok := cli.FormatRunnerUnenroll(st, res)
	fmt.Fprint(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

// --- dial records and kick ------------------------------------------------

func (h cliVerbs) RunnerDialAdd(a verb.RunnerDialAddAction) error {
	cands, err := connauth.SplitCandidates(a.Candidates)
	if err != nil {
		return fmt.Errorf("runner dial add: %w", err)
	}
	st, id, err := cli.RunnerDialAdd(h.ctx, h.cid(), cands, a.Key, a.Label, a.ViaRecord)
	if err != nil {
		return err
	}
	out, ok := cli.FormatRunnerDialAdd(st, id, cands)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerDialLs(a verb.RunnerDialListAction) error {
	rows, err := cli.RunnerDialList(h.ctx, h.cid())
	if err != nil {
		return err
	}
	if a.JSON {
		fmt.Fprint(h.stdout(), cli.FormatRunnerDialListJSON(rows))
		return nil
	}
	fmt.Fprint(h.stdout(), cli.FormatRunnerDialList(rows))
	return nil
}

func (h cliVerbs) RunnerDialRm(a verb.RunnerDialRemoveAction) error {
	id, err := cli.ParseDialID(a.ID)
	if err != nil {
		return fmt.Errorf("runner dial rm: %w", err)
	}
	st, err := cli.RunnerDialRemove(h.ctx, h.cid(), id)
	if err != nil {
		return err
	}
	out, ok := cli.FormatRunnerDialRemove(st, id)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerKick(a verb.RunnerKickAction) error {
	st, res, err := cli.RunnerKick(h.ctx, h.cid(), a.RunnerID, a.Force)
	if err != nil {
		return err
	}
	out, ok := cli.FormatRunnerKick(st, res)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerDrain(a verb.RunnerDrainAction) error {
	r, err := cli.RunnerDrain(h.ctx, h.cid(), a.RunnerID, a.Off)
	if err != nil {
		return err
	}
	out, ok := cli.FormatRunnerDrain(a.Off, r)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerReach(a verb.RunnerReachAction) error {
	return h.withClient(func(c *cli.Client) error {
		rows, err := c.ReachRunnersWith(h.ctx, a.Runners)
		if err != nil {
			return err
		}
		if a.JSON {
			return cli.WriteRunnerReachJSON(h.stdout(), rows)
		}
		cli.WriteRunnerReach(h.stdout(), rows)
		return nil
	})
}

func (h cliVerbs) RunnerMaint(a verb.RunnerMaintAction) error {
	st, res, err := cli.RunnerMaint(h.ctx, h.cid(), a.RunnerID, a.Name, a.Force)
	if err != nil {
		return err
	}
	out, ok := cli.FormatMaint(false, a.Name, st, res)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerRootsAdd(a verb.RunnerRootsAddAction) error {
	e, err := cli.RootsAdd(a.Path, a.Worktree, a.Inject)
	return h.editRoots(a.Runner, e, err)
}

func (h cliVerbs) RunnerRootsSet(a verb.RunnerRootsSetAction) error {
	e, err := cli.RootsSet(a.Path, a.Worktree, a.Inject)
	return h.editRoots(a.Runner, e, err)
}

func (h cliVerbs) RunnerRootsRm(a verb.RunnerRootsRemoveAction) error {
	e, err := cli.RootsRemove(a.Path)
	return h.editRoots(a.Runner, e, err)
}

func (h cliVerbs) RunnerMaxTasks(a verb.RunnerMaxTasksAction) error {
	e, err := cli.MaxTasksEdit(a.N)
	return h.editRoots(a.Runner, e, err)
}

func (h cliVerbs) RunnerFileAndForwardRoutes(a verb.RunnerDataRoutesAction) error {
	e, err := cli.DataRoutesEdit(a.Routes)
	return h.editRoots(a.Runner, e, err)
}

// editRoots sends one change of a runner's roots file; err is what building e
// refused.
func (h cliVerbs) editRoots(target string, e protocol.RootsEdit, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", cli.RootsEditVerb(e.Op), err)
	}
	st, res, err := cli.EditRunnerRoots(h.ctx, h.cid(), target, e)
	if err != nil {
		return fmt.Errorf("%s: %w", cli.RootsEditVerb(e.Op), err)
	}
	out, ok := cli.FormatRootsEdit(target, e, st, res)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) ServerMaint(a verb.ServerMaintAction) error {
	st, res, err := cli.ServerMaint(h.ctx, h.cid(), a.Name, a.Force)
	if err != nil {
		return err
	}
	out, ok := cli.FormatMaint(true, a.Name, st, res)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerUpdate(a verb.RunnerUpdateAction) error {
	st, res, err := cli.RunnerUpdate(h.ctx, h.cid(), a.RunnerID, a.Force)
	if err != nil {
		return err
	}
	out, ok := cli.FormatRunnerUpdate(st, res)
	fmt.Fprintln(h.stdout(), out)
	if !ok {
		return exitCodeError{code: 1}
	}
	return nil
}

func (h cliVerbs) RunnerLog(a verb.RunnerLogAction) error {
	snap, err := cli.HostLogRunner(h.ctx, h.cid(), a.RunnerID, cli.HostLogOpts{
		HasOffset: a.HasOffset, Offset: a.Offset, MaxBytes: a.MaxBytes,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(h.stderr(), "# %s\n", cli.FormatHostLogHeader("runner "+a.RunnerID, snap))
	if len(snap.Data) > 0 {
		_, err = h.stdout().Write(snap.Data)
		return err
	}
	return nil
}

// The six board verbs share one body: cli.RunBoardAction switches on the Sub
// the declaration fixed. Six methods rather than one because the interface is
// per-VERB -- that is what makes a new board verb a build error here.
func (h cliVerbs) BoardTopics(a verb.BoardAction) error        { return h.board(a) }
func (h cliVerbs) BoardRead(a verb.BoardAction) error          { return h.board(a) }
func (h cliVerbs) BoardThread(a verb.BoardAction) error        { return h.board(a) }
func (h cliVerbs) BoardSubscribers(a verb.BoardAction) error   { return h.board(a) }
func (h cliVerbs) BoardRetract(a verb.BoardAction) error       { return h.board(a) }
func (h cliVerbs) BoardPurge(a verb.BoardAction) error         { return h.board(a) }
func (h cliVerbs) BoardRetain(a verb.BoardAction) error        { return h.board(a) }
func (h cliVerbs) BoardFlush(a verb.BoardAction) error         { return h.board(a) }
func (h cliVerbs) BoardArchive(a verb.BoardAction) error       { return h.board(a) }
func (h cliVerbs) BoardArchives(a verb.BoardAction) error      { return h.board(a) }
func (h cliVerbs) BoardClearContacts(a verb.BoardAction) error { return h.board(a) }
func (h cliVerbs) BoardSubscribe(a verb.BoardAction) error     { return h.board(a) }
func (h cliVerbs) BoardUnsubscribe(a verb.BoardAction) error   { return h.board(a) }
func (h cliVerbs) BoardJoin(a verb.BoardAction) error          { return h.board(a) }
func (h cliVerbs) BoardLeave(a verb.BoardAction) error         { return h.board(a) }
func (h cliVerbs) BoardRetractThread(a verb.BoardAction) error { return h.board(a) }
func (h cliVerbs) BoardPurgeThread(a verb.BoardAction) error   { return h.board(a) }
func (h cliVerbs) BoardWake(a verb.BoardAction) error          { return h.board(a) }

// BoardSend reads its body from stdin when asked to, which RunBoardAction's
// signature has no room for -- the same reason AgentSend is not h.board.
func (h cliVerbs) BoardSend(a verb.BoardSendAction) error {
	return cli.RunBoardSend(h.ctx, h.cid(), a, h.stdin(), h.stdout())
}

func (h cliVerbs) board(a verb.BoardAction) error {
	return cli.RunBoardAction(h.ctx, h.cid(), a, h.stdout(), h.stderr())
}

// The agent verbs run inside a task's Bash tool and read HARNESS_* env, so
// they resolve their own server CID and never call h.cid().
func (h cliVerbs) AgentSend(a verb.AgentSendAction) error {
	return agent.SendWith(h.ctx, a, h.stdin(), h.stdout())
}
func (h cliVerbs) AgentDispatch(a verb.AgentSendAction) error {
	return agent.DispatchWith(h.ctx, a, h.stdin(), h.stdout(), h.stderr())
}
func (h cliVerbs) AgentThread(a verb.AgentAction) error {
	return agent.ThreadWith(h.ctx, a, h.stdout(), h.stderr())
}
func (h cliVerbs) AgentInbox(a verb.AgentAction) error {
	return agent.InboxWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentWait(a verb.AgentAction) error {
	return agent.WaitWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentSubscribe(a verb.AgentAction) error {
	return agent.SubscribeWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentUnsubscribe(a verb.AgentAction) error {
	return agent.UnsubscribeWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentTopics(a verb.AgentAction) error {
	return agent.TopicsWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentSubscriptions(a verb.AgentAction) error {
	return agent.SubscriptionsWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentContacts(a verb.AgentAction) error {
	return agent.ContactsWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentRetained(a verb.AgentAction) error {
	return agent.RetainedWith(h.ctx, a, h.stdout(), h.stderr())
}
func (h cliVerbs) AgentPurge(a verb.AgentAction) error {
	return agent.PurgeWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentArchives(a verb.AgentAction) error {
	return agent.ArchivesWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentRead(a verb.AgentAction) error {
	return agent.ReadWith(h.ctx, a, h.stdout())
}
func (h cliVerbs) AgentRetract(a verb.AgentAction) error {
	return agent.RetractWith(h.ctx, a, h.stdout())
}

// --- caps set / set-parent ---------------------------------------------

func (h cliVerbs) CapsSet(a verb.SetCapsAction) error {
	opts := cli.SetCapsOpts{TaskID: a.TaskID, Cascade: a.Cascade, KeepConns: a.KeepConns,
		ScheduleWrite: cli.ScheduleWriteOf(a.AlsoSchedule, a.TaskOnly)}
	if a.Caps != nil {
		opts.Caps = cli.CapsPtr(*a.Caps)
	}
	if a.Scope != nil {
		opts.Scope = a.Scope
		opts.Overrides = a.Overrides
	}
	// Passed whatever --scope says: SetCapsWith refuses a condition with no
	// scope to attach to rather than dropping it.
	opts.GrantConditions = a.GrantConditions
	opts.DelegateCaps, opts.DelegateScope = a.DelegateCaps, a.DelegateScope
	opts.SpawnDepth, opts.MaxDescendants = a.SpawnDepth, a.MaxDescendants
	return h.withClient(func(c *cli.Client) error {
		res, err := cli.SetCapsWith(h.ctx, c, opts)
		if err != nil {
			return err
		}
		for _, id := range res.Affected {
			fmt.Fprintln(h.stdout(), id)
		}
		fmt.Fprintf(h.stderr(), "changed %d task(s); closed %d connection(s)\n",
			len(res.Affected), res.ConnsClosed)
		if w := cli.SetCapsWarning(h.ctx, c, opts, res); w != "" {
			fmt.Fprintln(h.stderr(), w)
		}
		return nil
	})
}

func (h cliVerbs) CapsAudit(a verb.CapsAuditAction) error {
	var focus protocol.Capability
	if a.Cap != "" {
		c, err := cli.ParseCaps(a.Cap)
		if err != nil {
			return err
		}
		focus = c
	}
	return h.withClient(func(c *cli.Client) error {
		body, err := c.SnapshotFinished(h.ctx, verb.FinishedAll)
		if err != nil {
			return err
		}
		scheds, err := c.AuditSchedules(h.ctx)
		if err != nil {
			return fmt.Errorf("caps audit: %w", err)
		}
		return cli.WriteCapsAuditReport(h.stdout(), body.Tasks, scheds, a.All, a.Empty, focus, a.JSON)
	})
}

func (h cliVerbs) CapsReach(a verb.CapsReachAction) error {
	var focus protocol.Capability
	if a.Cap != "" {
		c, err := cli.ParseCaps(a.Cap)
		if err != nil {
			return err
		}
		focus = c
	}
	return h.withClient(func(c *cli.Client) error {
		body, err := c.SnapshotFinished(h.ctx, verb.FinishedAll)
		if err != nil {
			return err
		}
		// An agent's (or a credential's) listing is partial; the parent
		// comparison is only made over an operator's (BuildReachReport).
		kind, _ := connauth.EffectiveCaller()
		r, err := cli.BuildReachReport(body.Tasks, a.TaskID, focus, !kind.ActsAsTask())
		if err != nil {
			return err
		}
		return cli.WriteReachReport(h.stdout(), r, cli.ReachFormatOf(a.JSON, a.Tree, a.Around))
	})
}

func (h cliVerbs) CapsWhatIf(a verb.CapsWhatIfAction) error {
	return h.withClient(func(c *cli.Client) error {
		body, err := c.SnapshotFinished(h.ctx, verb.FinishedAll)
		if err != nil {
			return err
		}
		change, err := cli.WhatIfChangeAs(a, cli.WhatIfActor())
		if err != nil {
			return err
		}
		r, err := cli.BuildWhatIf(body.Tasks, change)
		if err != nil {
			return err
		}
		kind, _ := connauth.EffectiveCaller()
		r.Partial = kind.ActsAsTask()
		return cli.WriteWhatIf(h.stdout(), r, a.JSON)
	})
}

func (h cliVerbs) CapsSetParent(a verb.SetParentAction) error {
	// An empty ParentID IS the detach request on the wire, which is why
	// `--parent ""` had to be refused at the flag rather than sorted out here:
	// the presence rule has already decided which of the three was picked, so
	// no condition on None or Swap can tell them apart.
	opts := cli.SetParentOpts{TaskID: a.TaskID, Swap: a.Swap, ParentID: a.ParentID}
	_ = a.None
	res, err := cli.SetParent(h.ctx, h.cid(), opts)
	if err != nil {
		return err
	}
	fmt.Fprintln(h.stdout(), cli.SetParentMessage(opts, res))
	return nil
}

// --- session ------------------------------------------------------------

func (h cliVerbs) SessionNew(a verb.SpawnAction) error {
	if err := requireRepo("session new", a); err != nil {
		return err
	}
	return runSessionNewWith(h.ctx, h.cid(), a, h.stdout(), h.stderr())
}
func (h cliVerbs) SessionAttach(a verb.SessionAction) error {
	return runSessionAttachWith(h.ctx, h.cid(), a)
}
func (h cliVerbs) SessionSnapshot(a verb.SessionAction) error {
	return runSessionSnapshotWith(h.ctx, h.cid(), a, h.stdout(), h.stderr())
}
func (h cliVerbs) SessionSend(a verb.SendAction) error {
	return runSessionSendWith(h.ctx, h.cid(), a, h.stdout(), h.stderr())
}
func (h cliVerbs) SessionExec(a verb.SessionExecAction) error {
	return runSessionExecWith(h.ctx, h.cid(), a, h.stdout())
}
func (h cliVerbs) SessionLs(a verb.SessionAction) error {
	return cli.SessionListJSON(h.ctx, h.cid(), h.stdout())
}
func (h cliVerbs) SessionKill(a verb.SessionAction) error {
	return h.withClient(func(c *cli.Client) error { return c.Cancel(h.ctx, a.TaskID) })
}
func (h cliVerbs) SessionRename(a verb.SessionRenameAction) error {
	return cli.TaskRenameOut(h.ctx, h.cid(), a.TaskID, a.Name, h.stdout())
}
func (h cliVerbs) SessionAwaitIdle(a verb.SessionAction) error {
	return runSessionAwaitIdleWith(h.ctx, h.cid(), a, h.stdout())
}
func (h cliVerbs) SessionAwaitIdleLs(a verb.SessionAction) error {
	return printWatchers(h, a.TaskFilter, a.JSON, protocol.AwaitCondition_Idle)
}

// printWatchers is one verb's view of the shared watcher registry: await-idle
// ls and await-progress ls each show their own condition.
func printWatchers(h cliVerbs, taskFilter string, asJSON bool, cond protocol.AwaitCondition) error {
	ws, err := cli.AwaitIdleList(h.ctx, h.cid(), taskFilter)
	if err != nil {
		return err
	}
	ws = cli.FilterWatchers(ws, cond)
	if asJSON {
		for i := range ws {
			fmt.Fprintln(h.stdout(), cli.AwaitIdleWatcherJSONLine(&ws[i]))
		}
		return nil
	}
	for _, line := range cli.AwaitIdleWatcherLines(ws) {
		fmt.Fprintln(h.stdout(), line)
	}
	return nil
}

// SessionAwaitIdleKill tries every id even after one fails — the shape
// ExecKill records the reason for.
func (h cliVerbs) SessionAwaitIdleKill(a verb.SessionAction) error {
	var failed error
	for _, id := range a.WatcherIDs {
		if err := cli.AwaitIdleKill(h.ctx, h.cid(), id); err != nil {
			fmt.Fprintf(h.stderr(), "await-idle kill %d: %v\n", id, err)
			failed = err
			continue
		}
		fmt.Fprintf(h.stdout(), "killed await-idle watcher %d\n", id)
	}
	return failed
}

// Progress writes this task's own progress line. The server resolves the
// task from the connection, so an operator shell gets no_principal.
func (h cliVerbs) Progress(a verb.ProgressAction) error {
	if a.Clear == (a.Text != "") {
		return fmt.Errorf("progress: give a line, or --clear (not both, not neither)")
	}
	if a.Task != "" {
		if !a.Clear {
			return fmt.Errorf("progress: --task only clears another task's line; a task writes only its own")
		}
		var resp *protocol.ProgressSetResponse
		if err := h.withClient(func(c *cli.Client) error {
			var err error
			resp, err = c.ProgressClear(h.ctx, a.Task)
			return err
		}); err != nil {
			return err
		}
		if resp.Status != protocol.ProgressSetStatus_Ok {
			return fmt.Errorf("progress --clear --task %s: %s", a.Task, cli.ProgressSetStatusString(resp.Status))
		}
		return nil
	}
	resp, err := cli.ProgressSet(h.ctx, h.cid(), a.Text, a.Clear)
	if err != nil {
		return err
	}
	switch resp.Status {
	case protocol.ProgressSetStatus_Ok:
		return nil
	case protocol.ProgressSetStatus_NoPrincipal:
		return fmt.Errorf("progress: only a task can set its own progress (this connection has no task identity)")
	case protocol.ProgressSetStatus_BadText:
		return fmt.Errorf("progress: refused — one line, at most 256 bytes, no control characters")
	}
	return fmt.Errorf("progress: %s", cli.ProgressSetStatusString(resp.Status))
}

// Lifecycle is what the injected hooks run. It always returns nil: a hook
// failure must never surface inside the agent, so errors go to stderr only.
func (h cliVerbs) Lifecycle(a verb.LifecycleAction) error {
	// A hook pipes its event JSON on stdin; a hand-run command at a terminal
	// must not block reading one.
	var stdin io.Reader
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		stdin = os.Stdin
	}
	cli.ReportLifecycle(h.ctx, h.cid, a.State, a.Hook, stdin, h.stdout(), os.Stderr)
	return nil
}

// AwaitProgress prints one JSON object, as `session await-idle` does, and
// exits non-zero on everything but fired/armed so scripts can branch.
func (h cliVerbs) AwaitProgress(a verb.AwaitProgressAction) error {
	sink := protocol.AwaitSink_Reply
	switch {
	case a.Notify:
		sink = protocol.AwaitSink_Notify
	case a.Topic != "":
		sink = protocol.AwaitSink_Board
	}
	var resp *protocol.AwaitProgressResponse
	if err := h.withClient(func(c *cli.Client) error {
		var err error
		resp, err = c.AwaitProgress(h.ctx, a.TaskID, uint64(a.Since), sink, a.Topic)
		return err
	}); err != nil {
		return cli.AwaitConnectionLost(err, sink, "harness-cli await-progress ls")
	}
	_ = json.NewEncoder(h.stdout()).Encode(map[string]any{
		"status":      cli.AwaitProgressStatusString(resp.Status),
		"progress":    string(resp.Progress),
		"progress_at": resp.ProgressAt,
		"watcher_id":  resp.WatcherId,
	})
	switch resp.Status {
	case protocol.AwaitProgressStatus_Fired, protocol.AwaitProgressStatus_Armed:
		return nil
	case protocol.AwaitProgressStatus_TaskEnded:
		return exitCodeError{code: 3}
	case protocol.AwaitProgressStatus_Cancelled:
		return exitCodeError{code: 4}
	}
	return exitCodeError{code: 1}
}

func (h cliVerbs) AwaitProgressLs(a verb.AwaitProgressAction) error {
	return printWatchers(h, a.TaskFilter, a.JSON, protocol.AwaitCondition_Progress)
}

// AwaitProgressKill is SessionAwaitIdleKill: the registry is shared, so it
// takes any watcher id.
func (h cliVerbs) AwaitProgressKill(a verb.AwaitProgressAction) error {
	return h.SessionAwaitIdleKill(verb.SessionAction{WatcherIDs: a.WatcherIDs})
}

func (h cliVerbs) SessionResize(a verb.SessionAction) error {
	return runSessionResizeWith(h.ctx, h.cid(), a, h.stderr())
}
func (h cliVerbs) SessionMode(a verb.SessionAction) error {
	return runSessionModeWith(h.ctx, h.cid(), a, h.stderr())
}
func (h cliVerbs) SessionStreamAttach(a verb.SessionAction) error {
	return runSessionStreamAttachWith(h.ctx, h.cid(), a)
}
func (h cliVerbs) SessionStreamTurn(a verb.SessionAction) error {
	return runSessionStreamTurnWith(h.ctx, h.cid(), a)
}
func (h cliVerbs) SessionStreamApprove(a verb.SessionAction) error {
	return runSessionStreamApproveWith(h.ctx, h.cid(), a)
}

func (h cliVerbs) SessionStreamAnswer(a verb.SessionAction) error {
	answers, err := cli.ParseAnswers(a.Answers)
	if err != nil {
		return err
	}
	ctx := h.ctx
	c, err := cli.Dial(ctx, h.cid(), protocol.ClientSurface_Cli)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.StreamAnswer(ctx, a.TaskID, a.RequestID, answers, a.Reply, time.Duration(a.FlushMs)*time.Millisecond)
}
func (h cliVerbs) SessionStreamInterrupt(a verb.SessionAction) error {
	return runSessionStreamSimpleWith(h.ctx, h.cid(), a)
}
func (h cliVerbs) SessionStreamFinish(a verb.SessionAction) error {
	return runSessionStreamSimpleWith(h.ctx, h.cid(), a)
}

// Forward is the OPEN form -- `forward <task-id> -L ... -R ... -W ...`. It
// runs until the forwards it started have all stopped, which is why it does
// not use withClient: the close has to happen after that wait, not on the way
// out of a closure.
func (h cliVerbs) Forward(a verb.ForwardOpenAction) error {
	if a.IP != "" {
		return h.forwardIPLink(a)
	}
	route, err := verb.ParseDataPlaneRoute(a.Route)
	if err != nil {
		return err
	}
	var wHost string
	var wPort int
	if a.W != "" {
		hst, prt, werr := cli.ParseStdioForwardSpec(a.W)
		if werr != nil {
			return werr
		}
		wHost, wPort = hst, prt
	}
	parsed := make([]cli.ForwardSpec, 0, len(a.L))
	for _, spec := range a.L {
		p, err := cli.ParseForwardSpec(spec)
		if err != nil {
			return err
		}
		p.Host, p.Route = a.Host, route
		parsed = append(parsed, p)
	}
	parsedR := make([]cli.RemoteForwardSpec, 0, len(a.R))
	for _, spec := range a.R {
		p, err := cli.ParseRemoteForwardSpec(spec)
		if err != nil {
			return err
		}
		p.Host, p.Route = a.Host, route
		parsedR = append(parsedR, p)
	}
	c, err := h.dial()
	if err != nil {
		return err
	}
	defer c.Close()
	fctx, cancel := interruptContext("forward", h.ctx)
	defer cancel()
	logf := func(s string) { fmt.Fprintln(os.Stderr, s) }
	if a.W != "" {
		// stdout is the forward's payload channel, so status lines must go to
		// stderr (logf already does) and nothing may print to stdout.
		if a.HTTPPath != "" {
			body, berr := readFlagBody(a.HTTPBody)
			if berr != nil {
				return berr
			}
			return cli.RunHTTPRequestForward(fctx, c, a.TaskID, wHost, wPort, a.Host, route, cli.HTTPRequestSpec{
				Method: a.HTTPMethod, Path: a.HTTPPath, Headers: a.HTTPHeaders, Body: body,
			}, h.stdout(), logf)
		}
		return cli.RunStdioForward(fctx, c, a.TaskID, wHost, wPort, a.Host, route, logf)
	}
	// Both RunForward and RunRemoteForward return as soon as every forward
	// they started has stopped -- killed remotely, not just on Ctrl-C -- so
	// this must wait on that completion signal, not fctx.Done() alone: a -R
	// forward that outlives the -L side (or is the only side) must still let
	// the terminal return to its prompt once IT is killed, without requiring
	// Ctrl-C. rDone is closed once the -R goroutine (if any) has returned.
	var rDone chan struct{}
	var remoteErr error
	if len(parsedR) > 0 {
		rDone = make(chan struct{})
		go func() {
			defer close(rDone)
			if err := cli.RunRemoteForward(fctx, c, a.TaskID, parsedR, logf); err != nil {
				remoteErr = err
				logf("remote-forward: " + err.Error())
				cancel()
			}
		}()
	}
	var forwardErr error
	if len(parsed) > 0 {
		if err := cli.RunForward(fctx, c, a.TaskID, parsed, logf, nil); err != nil {
			// Not returned here: an early return would skip waiting for a live
			// -R forward below, tearing it down mid-flight with no graceful
			// signal. Same shape as the -R error path above -- log, cancel,
			// and let the wait for rDone run its course.
			logf(err.Error())
			cancel()
			forwardErr = err
		}
	}
	if rDone != nil {
		<-rDone
	}
	if forwardErr != nil || remoteErr != nil {
		return exitCodeError{code: 1}
	}
	return nil
}

// forwardIPLink is `forward --ip`: a tun device at each end, alone in its
// invocation (the declaration refuses -L / -R / -W beside it). Everything that
// can be refused without the server is refused before dialling: the OS, then
// the addresses.
//
// A link the server ended (killed, its task or runner gone, the runner's end
// failed) comes back as an error and exits non-zero; Ctrl-C returns nil.
func (h cliVerbs) forwardIPLink(a verb.ForwardOpenAction) error {
	if !iplink.Supported() {
		return iplink.ErrNotLinux
	}
	cfg, err := cli.ParseIPLink(a.IP, a.IPPeer)
	if err != nil {
		return err
	}
	c, err := h.dial()
	if err != nil {
		return err
	}
	defer c.Close()
	fctx, cancel := interruptContext("forward", h.ctx)
	defer cancel()
	logf := func(s string) { fmt.Fprintln(os.Stderr, s) }
	route, _ := verb.ParseDataPlaneRoute(a.Route) // validated at bind
	return cli.RunIPLink(fctx, c, a.TaskID, cfg, logf, cli.IPLinkOptions{Route: route})
}

// --- ssh-gateway --------------------------------------------------------

func (h cliVerbs) SshGateway(a verb.SSHGatewayAction) error {
	keyPath := a.HostKeyPath
	if keyPath == "" {
		keyPath = sshgw.DefaultHostKeyPath(workspaceCfgPath)
	}
	return h.withClient(func(c *cli.Client) error {
		// Listen before the banner: every refusal (keys, a non-loopback bind
		// without them, a busy port) happens there, and a banner printed first
		// announced a gateway that the next line contradicted.
		gctx, cancel := interruptContext("ssh-gateway", h.ctx)
		defer cancel()
		g, err := sshgw.Listen(c, sshgw.Options{
			Listen:             a.Listen,
			HostKeyPath:        keyPath,
			AuthorizedKeysPath: a.AuthorizedKeys,
			LowBandwidth:       func() bool { return a.LowBandwidth },
		})
		if err != nil {
			return err
		}
		defer g.Close()
		fmt.Fprintf(os.Stderr, "harness-cli: ssh gateway on %s — `ssh -p %s <32-hex-task-id>[.control|.view|.sshd-parent|.forward-host]@%s` attaches; Ctrl-C stops it and every session it serves, and so does the server connection dropping\n",
			a.Listen, sshgw.PortOf(a.Listen), sshgw.HostOf(a.Listen))
		fmt.Fprintln(os.Stderr, "harness-cli: bare user name = cowrite (evicts nobody), .control takes the seat, .view watches; Ctrl+] detaches")
		return g.Serve(gctx)
	})
}

// --- workspace ----------------------------------------------------------

func (h cliVerbs) WorkspaceLs(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspaceRm(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspaceShow(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspaceSave(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspaceForwardAdd(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspaceForwardRm(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspacePush(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspacePull(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}
func (h cliVerbs) WorkspaceRename(a verb.WorkspaceAction) error {
	return runWorkspaceAction(h.ctx, a, h.cid, h.stdout())
}

// PruneLocal removes worktrees on THIS machine. The repo comes off the action
// with its ladder already applied (env, then workspace config), which is a
// change: the ladder used to be re-implemented here keyed on the VALUE
// (`if repo == "."`), so an operator who typed `--repo .` got
// HARNESS_REPO_PATH instead -- silently, on the verb that removes worktrees.
func (h cliVerbs) PruneLocal(a verb.PruneLocalAction) error {
	abs, err := filepath.Abs(a.Repo)
	if err != nil {
		return err
	}
	if len(a.TaskIDs) == 0 {
		return cli.PruneLocal(h.ctx, abs, a.Before, nil, h.stdout())
	}
	safe, err := classifyForLocalPrune(h.ctx, h.cid(), a.TaskIDs, a.Force, h.stdout())
	if err != nil {
		return err
	}
	if len(safe) == 0 {
		fmt.Fprintln(h.stdout(), "prune-local: no removable task ids (use --force to override server-active state)")
		return nil
	}
	return cli.PruneLocal(h.ctx, abs, 0, safe, h.stdout())
}

// unimplemented reports a verb the declaration gives this surface and this
// file has not carried over yet. It exists so the conversion can land family
// by family while the interface assertion still holds -- and it says which
// verb, rather than the surface silently answering nothing.
func (h cliVerbs) unimplemented(name string) error {
	return fmt.Errorf("%s: declared for the CLI and not wired here yet", name)
}

// --- PTY records (pillar A spec, A1) -----------------------------------------

func (h cliVerbs) RecordLs(a verb.RecordLsAction) error {
	return cli.RecordLs(h.ctx, h.cid(), a.TaskID, h.stdout())
}

func (h cliVerbs) RecordGet(a verb.RecordGetAction) error {
	out := io.Writer(h.stdout())
	if a.Output != "" {
		f, err := os.Create(a.Output)
		if err != nil {
			return err
		}
		defer f.Close()
		out = f
	}
	return cli.RecordGetOut(h.ctx, h.cid(), a.Ref, a.Format, !a.WithoutSynth, int(a.Tail), out)
}

func (h cliVerbs) RecordRm(a verb.RecordRmAction) error {
	if err := cli.CheckRecordRm(a.Ref, a.AllRuns); err != nil {
		return err
	}
	return cli.RecordRm(h.ctx, h.cid(), a.Ref, a.AllRuns, h.stdout())
}

func (h cliVerbs) RecordKeep(a verb.RecordKeepAction) error {
	return cli.RecordKeepOut(h.ctx, h.cid(), a.Ref, a.Forever, a.For, h.stdout())
}

func (h cliVerbs) RecordOn(a verb.RecordSwitchAction) error {
	return cli.RecordSwitchOut(h.ctx, h.cid(), a.TaskID, true, h.stdout())
}

func (h cliVerbs) RecordOff(a verb.RecordSwitchAction) error {
	return cli.RecordSwitchOut(h.ctx, h.cid(), a.TaskID, false, h.stdout())
}

// --- Agent transcripts (pillar B) ---------------------------------------------

func (h cliVerbs) TranscriptLs(a verb.TranscriptLsAction) error {
	return cli.TranscriptLs(h.ctx, h.cid(), a.TaskID, a.Session, h.stdout())
}

// TranscriptTime prints where a session's time went (issue 8e590833).
func (h cliVerbs) TranscriptTime(a verb.TranscriptTimeAction) error {
	return cli.TranscriptTime(h.ctx, h.cid(), a.TaskID, a.Session, a.Top, a.JSON, h.stdout())
}

// TranscriptUsage prints the tokens a task used (issue 4da8d0ab).
func (h cliVerbs) TranscriptUsage(a verb.TranscriptUsageAction) error {
	return cli.TranscriptUsage(h.ctx, h.cid(), a.TaskID, a.Session, a.JSON, h.stdout())
}

// TranscriptGet writes to stdout, or to -o through cli.TranscriptToFile. With
// --last, or no session, it prints the conversation's last entries instead.
func (h cliVerbs) TranscriptGet(a verb.TranscriptGetAction) error {
	if last, ok, err := cli.TranscriptLastMode(a.Last, a.Session, a.File, a.Roles); ok || err != nil {
		if err != nil {
			return err
		}
		if a.Output == "" {
			return cli.TranscriptLast(h.ctx, h.cid(), a.TaskID, a.Session, last, a.Roles, h.stdout())
		}
		return cli.TranscriptToFile(a.Output, func(w io.Writer) error {
			return cli.TranscriptLast(h.ctx, h.cid(), a.TaskID, a.Session, last, a.Roles, w)
		})
	}
	if a.Output == "" {
		return cli.TranscriptGetOut(h.ctx, h.cid(), a.TaskID, a.Session, a.File, h.stdout(), h.stderr())
	}
	return cli.TranscriptToFile(a.Output, func(w io.Writer) error {
		return cli.TranscriptGetOut(h.ctx, h.cid(), a.TaskID, a.Session, a.File, w, h.stderr())
	})
}

// --- Credentials (docs/superpowers/specs/2026-11-21-credential-tasks-design.md) ---

func (h cliVerbs) CredentialKeygen(a verb.CredentialKeygenAction) error {
	return cli.CredentialKeygenOut(a, h.stdout())
}

func (h cliVerbs) CredentialBind(a verb.CredentialBindAction) error {
	return cli.CredentialBindWith(a, h.stdout())
}

func (h cliVerbs) CredentialNew(a verb.CredentialIssueAction) error {
	return cli.CredentialIssueOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) CredentialRekey(a verb.CredentialIssueAction) error {
	return cli.CredentialIssueOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) CredentialLs(a verb.CredentialLsAction) error {
	return cli.CredentialLsOut(h.ctx, h.cid(), a.JSON, h.stdout())
}

func (h cliVerbs) CredentialRevoke(a verb.CredentialRevokeAction) error {
	return cli.CredentialRevokeOut(h.ctx, h.cid(), a.ID, h.stdout())
}

// --- Users (docs/superpowers/specs/2026-12-29-users-design.md) ---

func (h cliVerbs) UserAdd(a verb.CredentialIssueAction) error {
	return cli.CredentialIssueOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) UserRekey(a verb.CredentialIssueAction) error {
	return cli.CredentialIssueOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) UserLs(a verb.UserLsAction) error {
	return cli.UserLsOut(h.ctx, h.cid(), a.JSON, h.stdout())
}

func (h cliVerbs) UserDisable(a verb.UserDisableAction) error {
	return cli.UserDisableOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) UserRm(a verb.UserRmAction) error {
	return cli.UserRmOut(h.ctx, h.cid(), a.User, h.stdout())
}

func (h cliVerbs) UserEnable(a verb.UserEnableAction) error {
	return cli.UserEnableOut(h.ctx, h.cid(), a.User, h.stdout())
}

func (h cliVerbs) UserExpiry(a verb.UserExpiryAction) error {
	return cli.UserExpiryOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) UserInvite(a verb.UserInviteAction) error {
	return cli.UserInviteOut(h.ctx, h.cid(), a.User, h.stdout())
}

func (h cliVerbs) UserUnlink(a verb.UserUnlinkAction) error {
	return cli.UserUnlinkOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) UserLogins(a verb.UserLoginsAction) error {
	return cli.UserLoginsOut(h.ctx, h.cid(), a, h.stdout())
}

// --- Login through an identity provider (2026-12-29-oidc-login-design.md) ---

// Login talks https to the address given, not to --server-cid.
func (h cliVerbs) Login(a verb.LoginAction) error {
	return cli.LoginWith(h.ctx, a.URL, a.Out, h.stdin(), h.stdout())
}

func (h cliVerbs) Logout(verb.LogoutAction) error {
	return cli.LogoutOut(h.ctx, h.cid(), h.stdout())
}

func (h cliVerbs) OidcLs(a verb.OIDCLsAction) error {
	return cli.OIDCLsOut(h.ctx, h.cid(), a.JSON, h.stdout())
}

func (h cliVerbs) OidcSet(a verb.OIDCSetAction) error {
	return cli.OIDCSetOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) OidcProviderSet(a verb.OIDCProviderSetAction) error {
	return cli.OIDCProviderSetOut(h.ctx, h.cid(), a, h.stdin(), h.stdout())
}

func (h cliVerbs) OidcProviderRm(a verb.OIDCProviderRmAction) error {
	return cli.OIDCProviderRmOut(h.ctx, h.cid(), a, h.stdout())
}

// --- Schedules (pillar S) ------------------------------------------------------

func (h cliVerbs) ScheduleNew(a verb.ScheduleSpecAction) error {
	return cli.ScheduleSpecOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) ScheduleEdit(a verb.ScheduleSpecAction) error {
	return cli.ScheduleSpecOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) ScheduleRun(a verb.ScheduleIDAction) error {
	return cli.ScheduleIDOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) ScheduleRm(a verb.ScheduleIDAction) error {
	return cli.ScheduleIDOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) ScheduleLs(a verb.ScheduleLsAction) error {
	return cli.ScheduleLsOut(h.ctx, h.cid(), a.JSON, h.stdout())
}

// --- Caps requests (docs/superpowers/specs/2026-12-10-caps-request-design.md) ---

func (h cliVerbs) CapsRequest(a verb.CapsRequestAction) error {
	return cli.CapsRequestOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) CapsRequests(a verb.CapsRequestsAction) error {
	return cli.CapsRequestsOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) CapsApprove(a verb.CapsDecideAction) error {
	return cli.CapsDecideOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) CapsReject(a verb.CapsDecideAction) error {
	return cli.CapsDecideOut(h.ctx, h.cid(), a, h.stdout())
}

// --- Issues (docs/superpowers/specs/2026-12-09-issue-tracker-design.md) ---

func (h cliVerbs) IssueNew(a verb.IssueNewAction) error {
	return cli.IssueNewOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueEdit(a verb.IssueEditAction) error {
	return cli.IssueEditOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssuePropose(a verb.IssueProposeAction) error {
	return cli.IssueProposeOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueDecide(a verb.IssueDecideAction) error {
	return cli.IssueDecideOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueClose(a verb.IssueIDAction) error {
	return cli.IssueIDOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueReopen(a verb.IssueIDAction) error {
	return cli.IssueIDOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueRm(a verb.IssueIDAction) error {
	return cli.IssueIDOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueArchive(a verb.IssueIDAction) error {
	return cli.IssueIDOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueUnarchive(a verb.IssueIDAction) error {
	return cli.IssueIDOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueLs(a verb.IssueLsAction) error {
	return cli.IssueLsOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueShow(a verb.IssueShowAction) error {
	return cli.IssueShowOut(h.ctx, h.cid(), a.ID, a.JSON, h.stdout())
}

func (h cliVerbs) IssueLanded(a verb.IssueLandedAction) error {
	return cli.IssueLandedOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) IssueStats(a verb.IssueStatsAction) error {
	return cli.IssueStatsOut(h.ctx, h.cid(), a, h.stdout())
}

func (h cliVerbs) ScheduleShow(a verb.ScheduleShowAction) error {
	return cli.ScheduleShowOut(h.ctx, h.cid(), a.ID, a.JSON, h.stdout())
}

// --- MCP ---------------------------------------------------------------

// MCP serves the declared tools on stdio. It blocks in the foreground, the
// same shape as ssh-gateway: the verb IS the server while it runs.
func (h cliVerbs) Mcp(a verb.MCPAction) error {
	return serveMCP(h, a.ReadOnly, a.Caps)
}
