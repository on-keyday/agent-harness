package hostgit

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The overrides only work from in front of the subcommand: after it, `-c` is
// the subcommand's own flag or an error.
func TestCommandPutsEveryOverrideBeforeTheSubcommand(t *testing.T) {
	cmd := Command(context.Background(), t.TempDir(), "status", "--porcelain")
	args := cmd.Args[1:]
	sub := slices.Index(args, "status")
	if sub < 0 || !slices.Equal(args[sub:], []string{"status", "--porcelain"}) {
		t.Fatalf("the caller's argv is not the tail: %q", args)
	}
	front := args[:sub]
	has := func(kv string) bool {
		for i := 0; i+1 < len(front); i++ {
			if front[i] == "-c" && front[i+1] == kv {
				return true
			}
		}
		return false
	}
	for _, kv := range append(append([]string{}, overrides...), noTransportArgs...) {
		if !has(kv) {
			t.Errorf("override %q is not on the command line", kv)
		}
	}
	for _, ev := range []string{"post-index-change", "post-checkout", "reference-transaction"} {
		if !has("hook." + ev + ".enabled=false") {
			t.Errorf("hooks for %s are not switched off", ev)
		}
	}
	for _, e := range append(append([]string{}, environment...), noTransportEnv...) {
		if !slices.Contains(cmd.Env, e) {
			t.Errorf("environment lacks %q", e)
		}
	}
}

// The host's own config must keep applying: dropping it would change what
// status reports (core.excludesFile, core.autocrlf) for no gain, since no
// agent writes it.
func TestCommandKeepsTheHostsOwnConfig(t *testing.T) {
	cmd := Command(context.Background(), t.TempDir(), "status")
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "GIT_CONFIG_") {
			if !slices.Contains(os.Environ(), e) {
				t.Errorf("Command sets %q", e)
			}
		}
	}
}

func TestWorktreeCommandNamesAllThreeDirectories(t *testing.T) {
	w := Worktree{Dir: "/r/.harness-worktrees/t", GitDir: "/r/.git/worktrees/t", CommonDir: "/r/.git"}
	cmd := w.Command(context.Background(), "status")
	if cmd.Dir != w.Dir {
		t.Errorf("Dir = %q", cmd.Dir)
	}
	for _, want := range []string{"GIT_DIR=" + w.GitDir, "GIT_COMMON_DIR=" + w.CommonDir, "GIT_WORK_TREE=" + w.Dir} {
		// Last wins in a process environment, so it must not be shadowed by
		// an inherited value that comes later.
		last := ""
		for _, e := range cmd.Env {
			if strings.HasPrefix(e, want[:strings.Index(want, "=")+1]) {
				last = e
			}
		}
		if last != want {
			t.Errorf("environment has %q, want %q", last, want)
		}
	}
}

// gitSpawn matches any call that starts a program named git: os/exec or
// hostcmd, with or without a context argument.
var gitSpawn = regexp.MustCompile(`\b(exec|hostcmd)\.Command(Context)?\(([^",]*,)?\s*"git"`)

// Every git the harness starts on a host goes through this package. A call
// site that does not is one whose git runs whatever the repository names, and
// it looks no different from the others in review.
func TestNoGitIsStartedOutsideThisPackage(t *testing.T) {
	for _, pkg := range []string{"../../runner", "../../cli", "../../cmd", "../../server"} {
		err := filepath.Walk(pkg, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			if filepath.Base(filepath.Dir(path)) == "hostgit" {
				return nil
			}
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil
			}
			for i, line := range strings.Split(string(b), "\n") {
				if gitSpawn.MatchString(line) {
					t.Errorf("%s:%d starts git directly: %s\n  use hostgit.Command or hostgit.Worktree.Command",
						path, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", pkg, err)
		}
	}
}

// The guard above must be able to fail.
func TestGitSpawnPatternMatchesTheFormsItIsFor(t *testing.T) {
	for _, line := range []string{
		`cmd := hostcmd.Command("git", "status")`,
		`cmd := hostcmd.CommandContext(ctx, "git", argv...)`,
		`out, err := exec.Command("git", "-C", root).Output()`,
		`exec.CommandContext(ctx, "git")`,
		`exec.CommandContext(context.Background(), "git", "status")`,
	} {
		if !gitSpawn.MatchString(line) {
			t.Errorf("not matched: %s", line)
		}
	}
	if gitSpawn.MatchString(`cmd := hostgit.Command(ctx, repo, "status")`) {
		t.Error("the sanctioned form is matched")
	}
}

// The root's own git keeps its transports: a partial clone fetches what
// `git worktree add` checks out.
func TestRootCommandLeavesTransportsAlone(t *testing.T) {
	cmd := RootCommand(context.Background(), t.TempDir(), "worktree", "list")
	for _, a := range cmd.Args {
		if strings.HasPrefix(a, "protocol.") {
			t.Errorf("RootCommand passes %q", a)
		}
	}
	for _, e := range noTransportEnv {
		if slices.Contains(cmd.Env, e) && !slices.Contains(os.Environ(), e) {
			t.Errorf("RootCommand sets %q", e)
		}
	}
	if !slices.Contains(cmd.Args, "core.fsmonitor=false") || !slices.Contains(cmd.Args, "core.hooksPath=/dev/null") {
		t.Errorf("RootCommand lost the overrides: %q", cmd.Args)
	}
}
