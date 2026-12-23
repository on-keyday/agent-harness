package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The task's agent writes the worktree, and the runner runs git on the host in
// it: at every git query and, with nobody asking, when the task ends
// (RemoveIfClean). git runs the commands a repository's config names. Each test
// here plants one such config where the agent can write it, shows that a plain
// `git` run there does execute it (the control: a fixture that cannot fire
// proves nothing), and then requires the runner's own path to execute nothing
// while still answering.

// plantedCommand writes a script that leaves a marker when executed and
// returns its path with a function that reports, and clears, whether it ran.
//
// It leaves two: a file, and a signal to this process. The confinement of
// runner/hostgit refuses writes as well as programs, so a script that was
// wrongly let run could not leave the file, and by the file alone would pass
// for one that never ran.
func plantedCommand(t *testing.T) (script string, fired func() bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the planted command is a shell script")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script = filepath.Join(dir, "planted.sh")
	signalLine, signalled := plantedSignal(t)
	body := "#!/bin/sh\n" + signalLine + "\n: > '" + marker + "'\nexit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, func() bool {
		_, err := os.Stat(marker)
		_ = os.Remove(marker)
		sig := signalled()
		return err == nil || sig
	}
}

// plainGit runs git the way any unguarded caller would, and ignores its exit:
// the planted commands fail on purpose.
func plainGit(dir string, args ...string) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	_ = cmd.Run()
}

// newAgentRepo makes a repository at dir with one commit, as an agent would
// inside its worktree, then sets the given config key/value pairs in it.
func newAgentRepo(t *testing.T, dir string, config ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "f.txt")
	gitRun(t, dir, "commit", "-q", "-m", "agent commit")
	for i := 0; i+1 < len(config); i += 2 {
		gitRun(t, dir, "config", "--add", config[i], config[i+1])
	}
}

// staleStat makes git's next status rewrite the index, which is when the
// post-index-change hook runs: f.txt keeps its content and gets an mtime the
// index has not recorded, so the entry is refreshed and written back.
func staleStat(t *testing.T, repo string) { staleStatOf(t, filepath.Join(repo, "f.txt")) }

// staleStatOf gives file an mtime no index has recorded, so the next status
// has to read its content again — through its clean filter, if it has one.
func staleStatOf(t *testing.T, file string) {
	t.Helper()
	staleStatN++
	when := time.Now().Add(-time.Duration(staleStatN) * time.Hour)
	if err := os.Chtimes(file, when, when); err != nil {
		t.Fatal(err)
	}
}

var staleStatN int

func subrepoQuery(repo, sub string, kind protocol.GitQueryKind, rev string) *protocol.RunnerGitQueryRequest {
	req := &protocol.RunnerGitQueryRequest{Kind: kind}
	req.SetRepoPath([]byte(repo))
	req.SetSubrepo([]byte(sub))
	if rev != "" {
		req.SetBaseRev([]byte(rev))
	}
	return req
}

// A nested repository is wholly the agent's: its .git/config is a file the
// agent wrote. `git <query> --subrepo <it>` must not run what that file names.
func TestGitQueryInASubrepoRunsNothingItsConfigNames(t *testing.T) {
	const missing = "1111111111111111111111111111111111111111"

	cases := []struct {
		name   string
		config func(script, outer string) []string
		// prepare runs after the config is in place and before each of the
		// control and the query.
		prepare func(t *testing.T, sub string)
		control []string
		kind    protocol.GitQueryKind
		rev     string
		// sinceGit names the git release the mechanism arrived in. On an older
		// git the control cannot fire, and the case is skipped rather than
		// passed: nothing was shown.
		sinceGit string
		// wantOk is false where the query cannot succeed for a reason that is
		// not the planted command (a revision that does not exist).
		wantOk bool
	}{
		{
			name:    "core.fsmonitor",
			config:  func(script, _ string) []string { return []string{"core.fsmonitor", script} },
			control: []string{"status", "--porcelain"},
			kind:    protocol.GitQueryKind_Status,
			wantOk:  true,
		},
		{
			name: "a hook defined in config",
			config: func(script, _ string) []string {
				return []string{"hook.planted.command", script, "hook.planted.event", "post-index-change"}
			},
			prepare:  staleStat,
			control:  []string{"status", "--porcelain"},
			kind:     protocol.GitQueryKind_Status,
			wantOk:   true,
			sinceGit: "2.54",
		},
		{
			name: "a hook in the hooks directory core.hooksPath names",
			config: func(script, _ string) []string {
				hooks := filepath.Join(filepath.Dir(script), "hooks")
				_ = os.MkdirAll(hooks, 0o755)
				b, _ := os.ReadFile(script)
				_ = os.WriteFile(filepath.Join(hooks, "post-index-change"), b, 0o755)
				return []string{"core.hooksPath", hooks}
			},
			prepare: staleStat,
			control: []string{"status", "--porcelain"},
			kind:    protocol.GitQueryKind_Status,
			wantOk:  true,
		},
		{
			name: "gpg.program through log.showSignature",
			config: func(script, _ string) []string {
				return []string{"log.showSignature", "true", "gpg.program", script}
			},
			prepare: signedHead,
			control: []string{"log", "-1"},
			kind:    protocol.GitQueryKind_Log,
			wantOk:  true,
		},
		{
			name: "remote.<name>.uploadpack through a lazy fetch",
			config: func(script, outer string) []string {
				return []string{
					"extensions.partialClone", "origin",
					"remote.origin.url", outer,
					"remote.origin.promisor", "true",
					"remote.origin.uploadpack", script,
				}
			},
			control: []string{"show", missing},
			kind:    protocol.GitQueryKind_Show,
			rev:     missing,
			wantOk:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script, fired := plantedCommand(t)
			outer := newTestRepo(t)
			sub := filepath.Join(outer, "evil")
			newAgentRepo(t, sub, tc.config(script, outer)...)
			prepare := func() {
				if tc.prepare != nil {
					tc.prepare(t, sub)
				}
				fired() // whatever building the fixture ran is not the subject
			}

			prepare()
			plainGit(sub, tc.control...)
			if !fired() {
				if v := strings.TrimSpace(gitIn(t, outer, "--version")); tc.sinceGit != "" && gitOlderThan(v, tc.sinceGit) {
					t.Skipf("control did not fire: %s is older than %s, where the mechanism arrived", v, tc.sinceGit)
				}
				t.Fatalf("control: plain `git %s` did not run the planted command, so this fixture cannot show the runner refusing it",
					strings.Join(tc.control, " "))
			}

			prepare()
			s := &Session{AllowedRoots: []string{outer}, NoWorktree: true}
			res := s.buildGitResult(context.Background(), subrepoQuery(outer, "evil", tc.kind, tc.rev))
			if fired() {
				t.Fatalf("the query ran the command the nested repository's config names (status %v, stderr %q)", res.Status, res.Stderr)
			}
			if tc.wantOk && res.Status != protocol.GitRunStatus_Ok {
				t.Fatalf("the query no longer answers: status %v stderr %q", res.Status, res.Stderr)
			}
			if !tc.wantOk && res.Status == protocol.GitRunStatus_Ok {
				t.Fatalf("a revision that does not exist answered Ok")
			}
		})
	}
}

// signedHead gives repo a HEAD commit that carries a signature header, which
// is what makes log.showSignature start gpg.program.
func signedHead(t *testing.T, repo string) {
	t.Helper()
	tree := strings.TrimSpace(gitIn(t, repo, "write-tree"))
	raw := "tree " + tree + "\n" +
		"author t <t@t> 1 +0000\n" +
		"committer t <t@t> 1 +0000\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n \n abc\n -----END PGP SIGNATURE-----\n" +
		"\nsigned\n"
	obj := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(obj, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	sha := strings.TrimSpace(gitIn(t, repo, "hash-object", "-t", "commit", "-w", obj))
	gitIn(t, repo, "update-ref", "HEAD", sha)
}

// newTaskWorktree makes a repository and one task's worktree in it, the way
// the runner does at open.
func newTaskWorktree(t *testing.T, seed byte) (repo, wt, idHex string) {
	t.Helper()
	repo = newTestRepo(t)
	_, idHex = newTaskID(seed)
	wt, err := (&WorktreeManager{Repo: repo}).Create(idHex)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return repo, wt, idHex
}

// A nested repository the agent has staged is a gitlink in the task's index,
// and git then runs a second git INSIDE it to see whether it is dirty. That
// child reads the nested config. No --subrepo is involved: the outer status is
// enough, including the one RemoveIfClean runs by itself when the task ends.
func TestStatusOfAWorktreeHoldingAStagedNestedRepoRunsNothing(t *testing.T) {
	script, fired := plantedCommand(t)
	repo, wt, idHex := newTaskWorktree(t, 0x40)
	newAgentRepo(t, filepath.Join(wt, "evil"), "core.fsmonitor", script)
	gitRun(t, wt, "add", "evil")
	fired()

	plainGit(wt, "status", "--porcelain")
	if !fired() {
		t.Fatal("control: plain `git status` in the worktree did not run the nested repository's fsmonitor")
	}

	s := &Session{AllowedRoots: []string{repo}}
	res := statusOf(s, repo, idHex)
	if fired() {
		t.Fatalf("the status query ran the nested repository's fsmonitor (status %v)", res.Status)
	}
	if res.Status != protocol.GitRunStatus_Ok {
		t.Fatalf("status query: %v stderr %q", res.Status, res.Stderr)
	}
	if !statusHasPath(res, "evil") {
		t.Fatalf("the staged nested repository is missing from the status: %+v", res.StatusBody().Entries)
	}

	r := s.getWorktreeManager(repo).RemoveIfClean(idHex, nil)
	if fired() {
		t.Fatal("RemoveIfClean ran the nested repository's fsmonitor")
	}
	if r.Removed {
		t.Fatal("RemoveIfClean removed a worktree that holds staged work")
	}
}

func statusHasPath(res protocol.GitQueryResult, path string) bool {
	for _, e := range res.StatusBody().Entries {
		if strings.TrimSuffix(string(e.Path), "/") == path {
			return true
		}
	}
	return false
}

// tamperedGitDir makes, at dir, the git directory of a repository that tracks
// a.txt and whose config runs script as a.txt's clean filter.
//
// A filter driver rather than core.fsmonitor on purpose: no command-line
// override can switch a driver off (its key holds a name the repository
// chooses), so these tests pass only if git never reads this config at all.
// They are about WHERE git looks for its config, and must not be satisfiable
// by the overrides alone.
func tamperedGitDir(t *testing.T, dir, script string) {
	t.Helper()
	src := t.TempDir()
	gitRun(t, src, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, src, "add", "a.txt")
	gitRun(t, src, "commit", "-q", "-m", "tampered")
	gitRun(t, src, "config", "filter.planted.clean", script)
	if err := os.MkdirAll(filepath.Join(src, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".git", "info", "attributes"), []byte("* filter=planted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(src, ".git"), dir); err != nil {
		t.Fatal(err)
	}
}

// The worktree's `.git` is a FILE inside the worktree that says where the git
// directory is. An agent that rewrites it points every later git run there at
// a git directory of its own, config included.
func TestATamperedWorktreeGitFileIsNotFollowed(t *testing.T) {
	script, fired := plantedCommand(t)
	repo, wt, idHex := newTaskWorktree(t, 0x50)
	tamperedGitDir(t, filepath.Join(wt, "evilgit"), script)
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ./evilgit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(wt, "a.txt")

	staleStatOf(t, a)
	fired()
	plainGit(wt, "status", "--porcelain")
	if !fired() {
		t.Fatal("control: plain `git status` did not follow the rewritten .git file")
	}

	staleStatOf(t, a)
	s := &Session{AllowedRoots: []string{repo}}
	res := statusOf(s, repo, idHex)
	if fired() {
		t.Fatalf("the status query followed the rewritten .git file (status %v)", res.Status)
	}
	if res.Status != protocol.GitRunStatus_Ok {
		t.Fatalf("status query: %v stderr %q", res.Status, res.Stderr)
	}
	// The answer is the real worktree's: what the agent added shows as untracked.
	found := false
	for _, e := range res.StatusBody().Entries {
		if strings.HasPrefix(string(e.Path), "evilgit/") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the status is not the task's own worktree's: %+v", res.StatusBody().Entries)
	}

	staleStatOf(t, a)
	r := s.getWorktreeManager(repo).RemoveIfClean(idHex, nil)
	if fired() {
		t.Fatal("RemoveIfClean followed the rewritten .git file")
	}
	if r.Removed {
		t.Fatal("RemoveIfClean removed a worktree holding untracked files")
	}
	if len(r.DirtyPaths) == 0 {
		t.Fatalf("RemoveIfClean did not see the worktree's own state: %+v", r)
	}
}

// The task's git directory (<repo>/.git/worktrees/<id>) holds a `commondir`
// file naming the repository it belongs to, and with it the config git reads.
// The podman sandbox mounts that file read-only; where it is writable, a
// rewritten one must not move the config.
func TestATamperedCommondirDoesNotMoveTheConfig(t *testing.T) {
	script, fired := plantedCommand(t)
	repo, wt, idHex := newTaskWorktree(t, 0x60)
	evil := filepath.Join(wt, "evilcommon")
	tamperedGitDir(t, evil, script)
	commondir := filepath.Join(repo, ".git", "worktrees", idHex, "commondir")
	if _, err := os.Stat(commondir); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if err := os.WriteFile(commondir, []byte(evil+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(wt, "a.txt")

	staleStatOf(t, a)
	fired()
	plainGit(wt, "status", "--porcelain")
	if !fired() {
		t.Fatal("control: plain `git status` did not read the config the rewritten commondir names")
	}

	staleStatOf(t, a)
	s := &Session{AllowedRoots: []string{repo}}
	res := statusOf(s, repo, idHex)
	if fired() {
		t.Fatalf("the status query read the config the rewritten commondir names (status %v)", res.Status)
	}
	if res.Status != protocol.GitRunStatus_Ok {
		t.Fatalf("status query: %v stderr %q", res.Status, res.Stderr)
	}
	staleStatOf(t, a)
	r := s.getWorktreeManager(repo).RemoveIfClean(idHex, nil)
	if fired() {
		t.Fatal("RemoveIfClean read the config the rewritten commondir names")
	}
	if r.Removed {
		t.Fatal("RemoveIfClean removed a worktree whose git directory was tampered with")
	}
}

// The other half of the two tests above: untampered, the same calls still do
// their work through the pinned git directory.
func TestAnUntamperedWorktreeStillAnswersAndIsRemoved(t *testing.T) {
	repo, wt, idHex := newTaskWorktree(t, 0x70)
	if err := os.WriteFile(filepath.Join(wt, "a.txt"), []byte("one\nedited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Session{AllowedRoots: []string{repo}}
	res := statusOf(s, repo, idHex)
	if res.Status != protocol.GitRunStatus_Ok || !statusHasPath(res, "a.txt") {
		t.Fatalf("status = %v entries %+v stderr %q", res.Status, res.StatusBody().Entries, res.Stderr)
	}
	wm := s.getWorktreeManager(repo)
	if r := wm.RemoveIfClean(idHex, nil); r.Removed || len(r.DirtyPaths) != 1 {
		t.Fatalf("dirty worktree: %+v", r)
	}
	gitRun(t, wt, "checkout", "-q", "--", "a.txt")
	if r := wm.RemoveIfClean(idHex, nil); !r.Removed {
		t.Fatalf("clean worktree was not removed: %+v", r)
	}
}

// gitOlderThan reports whether `git --version` output names a release before
// want ("2.54"). Unparseable output is not older: the case then fails loudly.
func gitOlderThan(version, want string) bool {
	var maj, min, wmaj, wmin int
	if _, err := fmt.Sscanf(version, "git version %d.%d", &maj, &min); err != nil {
		return false
	}
	if _, err := fmt.Sscanf(want, "%d.%d", &wmaj, &wmin); err != nil {
		return false
	}
	return maj < wmaj || (maj == wmaj && min < wmin)
}
