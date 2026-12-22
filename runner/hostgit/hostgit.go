// Package hostgit is the one place the harness starts git on the host.
//
// The runner runs git in directories a task's agent writes: the task's
// worktree, and any repository nested in it. git executes what a repository's
// config names (core.fsmonitor at every status, hooks, gpg.program,
// remote.<name>.uploadpack on a lazy fetch, ...), so a config file an agent
// can write is a command the HOST runs, outside whatever sandbox the agent is
// in, the next time anything here runs git: at a git query, and with nobody
// asking when the task ends (WorktreeManager.RemoveIfClean).
//
// Command puts overrides on git's command line, which outrank every config
// file, and sets the environment switches that have no config form. Worktree
// additionally names the git directory, the common directory and the work
// tree itself, so the `.git` file and the `commondir` file an agent could
// rewrite are never consulted for where the config is.
//
// What this does NOT stop, because no command-line key can switch it off:
//
//   - filter.<driver>.clean / .process, keyed by a name the repository
//     chooses. They run at a status or diff of a path whose attributes select
//     the driver.
//   - diff.external and diff.<driver>.textconv / .command in the child git
//     that `diff --submodule=diff` starts inside a submodule: that child does
//     not inherit --no-ext-diff / --no-textconv, and diff.external has no
//     value meaning "none".
//
// Both are reachable only through a config file the agent writes, which is
// the config of a repository NESTED in the worktree (queried with --subrepo,
// or entered by git itself when the nested repository is staged as a
// gitlink). The task's own worktree is not exposed while its config — the
// repository's common directory — is not agent-writable. Closing these needs
// git not to read the nested config at all, which is a different mechanism
// from this package's.
//
// Also not stopped: READING outside the worktree through a nested repository.
// Its core.worktree, a `.git` file naming another repository, or
// objects/info/alternates make a --subrepo query answer about host files and
// repositories the sandbox does not mount. Nothing is executed; the answer
// goes to whoever asked.
//
// hostgit_test.go fails when a call of exec.Command / hostcmd.Command in the
// runner, cli, cmd or server packages names "git" literally. A program name
// held in a variable is beyond it.
package hostgit

import (
	"context"
	"os"
	"os/exec"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// hookEvents is every event githooks(5) lists. git 2.54 and later also run
// hooks defined in config (hook.<name>.command), which core.hooksPath does not
// reach; hook.<event>.enabled=false is the per-event switch for both kinds.
// An older git ignores the keys.
var hookEvents = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch",
	"pre-commit", "pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-commit",
	"pre-rebase", "post-checkout", "post-merge", "pre-push",
	"pre-receive", "update", "proc-receive", "post-receive", "post-update",
	"reference-transaction", "push-to-checkout", "pre-auto-gc", "post-rewrite",
	"sendemail-validate", "fsmonitor-watchman",
	"p4-changelist", "p4-prepare-changelist", "p4-post-changelist", "p4-pre-submit",
	"post-index-change",
}

// overrides are the config keys forced on every run. Each is single-valued,
// so the command line's value is the one git uses whatever a config file says.
var overrides = []string{
	// Run at every index read (status, diff): the key the issue was filed on.
	"core.fsmonitor=false",
	// The hooks directory. /dev/null on every OS: git looks for
	// "/dev/null/<event>", which exists nowhere.
	"core.hooksPath=/dev/null",
	// Started for a commit that carries a signature, by log and show alike.
	"log.showSignature=false",
	// Only used when stdout is a terminal, which it never is here.
	"core.pager=cat",
	// Reached only through a transport, which the environment below closes;
	// kept so that closing does not rest on one switch.
	"core.sshCommand=false",
	"core.alternateRefsCommand=false",
	// diff.external is deliberately absent. It has no value that means
	// "none": with an empty one git tries to execute the empty string and the
	// diff dies ("cannot run : No such file or directory", measured on git
	// 2.47.3 and 2.56.1 — it broke `diff --submodule=diff`). The diff-producing
	// argv carries --no-ext-diff instead (gitArgv in runner/git_query.go).
}

// noTransport closes every way git reaches a remote. It is left off
// RootCommand: there the config is the operator's, and a partial clone needs
// its lazy fetch for `git worktree add` to check files out at all (measured:
// with these set it dies "could not fetch <sha> from promisor remote").
var noTransportArgs = []string{"protocol.allow=never", "protocol.ext.allow=never"}

var noTransportEnv = []string{
	// A partial clone fetches a missing object on demand, through
	// remote.<name>.uploadpack or an ext:: URL. Nothing here needs a fetch.
	"GIT_NO_LAZY_FETCH=1",
	// Set to a list that names no transport: every protocol is refused,
	// "overriding any existing configuration" (git(1)).
	"GIT_ALLOW_PROTOCOL=none",
}

// environment is set on every run.
var environment = []string{"GIT_TERMINAL_PROMPT=0"}

// globalArgs is what precedes the subcommand on every command line.
func globalArgs(transport bool) []string {
	args := []string{"--no-pager"}
	kvs := overrides
	if !transport {
		kvs = append(append([]string{}, overrides...), noTransportArgs...)
	}
	for _, kv := range kvs {
		args = append(args, "-c", kv)
	}
	for _, ev := range hookEvents {
		args = append(args, "-c", "hook."+ev+".enabled=false")
	}
	return args
}

// Command returns `git args...` to run in dir, with the overrides in place.
// git finds the repository from dir, so use it where dir is one the agent
// cannot redirect (the runner's root) or where there is nothing to pin to (a
// repository nested in the worktree, which is the agent's own throughout).
// For a task's worktree use Worktree.Command.
//
// The system and global config files are still read: they are the host's own,
// out of any agent's reach, and they hold what makes the answers right
// (core.autocrlf on Windows, core.excludesFile, safe.directory, an LFS filter).
func Command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := command(ctx, dir, false, args)
	cmd.Env = append(cmd.Env, noTransportEnv...)
	return cmd
}

// RootCommand is Command for the runner's root itself (the repository the
// operator named: `git worktree add`, prune, list, remove, rev-parse), with
// transports left as the repository configures them. Everything else is
// forced as in Command — the operator's own hooks included, so a post-checkout
// hook does not run when a task's worktree is made.
func RootCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return command(ctx, dir, true, args)
}

func command(ctx context.Context, dir string, transport bool, args []string) *exec.Cmd {
	cmd := hostcmd.CommandContext(ctx, "git", append(globalArgs(transport), args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), environment...)
	return cmd
}

// Worktree names the three directories of a linked worktree
// (`git worktree add`) from the repository's side, which the task's agent
// does not write in a sandbox: GitDir is <CommonDir>/worktrees/<name>.
type Worktree struct {
	Dir       string // the work tree
	GitDir    string
	CommonDir string
}

// Command is the package's Command run in the work tree with the git
// directory, the common directory and the work tree given to git explicitly.
// git then reads neither <Dir>/.git nor <GitDir>/commondir to find its config,
// and no core.worktree can move the work tree.
//
// git still takes REFS from the directory <GitDir>/commondir names (its files
// ref store does not consult GIT_COMMON_DIR; measured on git 2.56.1), so a
// rewritten commondir changes which commits the answer is about. That is the
// agent's own branch either way, and no config is read from there.
func (w Worktree) Command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := Command(ctx, w.Dir, args...)
	cmd.Env = append(cmd.Env,
		"GIT_DIR="+w.GitDir,
		"GIT_COMMON_DIR="+w.CommonDir,
		"GIT_WORK_TREE="+w.Dir,
	)
	return cmd
}
