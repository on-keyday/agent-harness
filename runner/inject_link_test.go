package runner

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/on-keyday/agent-harness/internal/testsh"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// The runner writes its settings, hooks, skills and pointer files with the
// host's rights into a tree a task's agent or a repository's author controls.
// These tests plant links there and look at what is OUTSIDE the tree.

// linkSkills is a small skill source, so that the tests below can go through
// every injected file.
var linkSkills = fstest.MapFS{
	"demo/SKILL.md":        {Data: []byte("---\nname: demo\n---\nbody\n")},
	"demo/references/r.md": {Data: []byte("reference\n")},
	"other/SKILL.md":       {Data: []byte("---\nname: other\n---\nbody\n")},
}

// inject runs both writers as handleOpenExec does and returns their errors.
func inject(dir string) (settings, skills error) {
	return WriteAgentSettings(dir), WriteAgentSkills(dir, linkSkills)
}

// injectedFiles lists what the writers create in an empty tree, so a file the
// runner starts injecting later is covered without editing this test.
func injectedFiles(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	if a, b := inject(dir); a != nil || b != nil {
		t.Fatalf("injection into an empty tree: %v / %v", a, b)
	}
	files := filesUnder(t, dir)
	if len(files) < 14 {
		t.Fatalf("injected %d files, want at least 5 settings + 3 pointers + 2x3 skill files: %v", len(files), files)
	}
	for _, f := range files {
		if !protocol.PathInList(f, protocol.HarnessInjectedPaths) {
			t.Errorf("%s is injected but not in HarnessInjectedPaths", f)
		}
	}
	return files
}

func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink create failed: %v", err)
		}
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// target is how the link names outside: absolute, or "../.." from the link.
// os.Root resolves the two by different branches.
func linkTarget(t *testing.T, relative bool, link, outside string) string {
	t.Helper()
	if !relative {
		return outside
	}
	rel, err := filepath.Rel(filepath.Dir(link), outside)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

// Every injected file, planted as a link to a file outside the tree: the
// outside file keeps its bytes, a missing one is not created, and every other
// file is still injected.
func TestInjectionDoesNotFollowAFileLinkOut(t *testing.T) {
	files := injectedFiles(t)
	for _, f := range files {
		for _, v := range []struct {
			name               string
			dangling, relative bool
		}{{"existing", false, false}, {"dangling", true, false}, {"existing-relative", false, true}, {"dangling-relative", true, true}} {
			t.Run(f+"/"+v.name, func(t *testing.T) {
				wt, outside := t.TempDir(), t.TempDir()
				victim := filepath.Join(outside, "victim")
				// Valid JSON, or the merging writers would refuse it for its syntax.
				const secret = `{"secret":"from outside"}`
				if !v.dangling {
					mustWrite(t, victim, secret)
				}
				link := filepath.Join(wt, filepath.FromSlash(f))
				symlinkOrSkip(t, linkTarget(t, v.relative, link, victim), link)

				settingsErr, skillsErr := inject(wt)

				if v.dangling {
					if got := filesUnder(t, outside); len(got) != 0 {
						t.Errorf("created outside the tree: %v", got)
					}
				} else if got := mustRead(t, victim); got != secret {
					t.Errorf("the file outside was rewritten: %.80q", got)
				}
				for _, o := range files {
					if o == f {
						continue
					}
					if _, err := os.Lstat(filepath.Join(wt, filepath.FromSlash(o))); err != nil {
						t.Errorf("%s was not injected because of the link at %s: %v", o, f, err)
					}
				}

				// What becomes of the link itself.
				fi, err := os.Lstat(link)
				if err != nil {
					t.Fatal(err)
				}
				isLink := fi.Mode()&os.ModeSymlink != 0
				switch f {
				case ".claude/settings.json", ".codex/hooks.json", ".agents/hooks.json":
					// Its content is the project's and cannot be read, so it is
					// refused rather than replaced by a file without it.
					if settingsErr == nil || !isLink {
						t.Errorf("a merged file linked outside must be refused and left: err=%v link=%v", settingsErr, isLink)
					}
				case "CLAUDE.md", "AGENTS.md", "GEMINI.md":
					if skillsErr != nil || !isLink {
						t.Errorf("a linked pointer file is the project's: err=%v link=%v", skillsErr, isLink)
					}
				default:
					// The harness's own file, written whole.
					if settingsErr != nil || skillsErr != nil || !fi.Mode().IsRegular() {
						t.Errorf("want the link replaced by the harness's file: %v / %v, mode %v", settingsErr, skillsErr, fi.Mode())
					}
				}
			})
		}
	}
}

// Every directory on the way to an injected file, planted as a link to a
// directory outside: nothing is written there, the writer reports it, and the
// files not below it are still injected.
func TestInjectionDoesNotFollowADirectoryLinkOut(t *testing.T) {
	files := injectedFiles(t)
	var dirs []string
	for _, f := range files {
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	for _, d := range dirs {
		for _, v := range []struct {
			name               string
			dangling, relative bool
		}{{"existing", false, false}, {"dangling", true, false}, {"existing-relative", false, true}} {
			t.Run(d+"/"+v.name, func(t *testing.T) {
				wt, base := t.TempDir(), t.TempDir()
				outside := filepath.Join(base, "dir")
				if !v.dangling {
					mustWrite(t, filepath.Join(outside, "settings.json"), `{"secret":1}`)
				}
				before := filesUnder(t, base)
				link := filepath.Join(wt, filepath.FromSlash(d))
				symlinkOrSkip(t, linkTarget(t, v.relative, link, outside), link)

				settingsErr, skillsErr := inject(wt)

				if settingsErr == nil && skillsErr == nil {
					t.Error("no error reported for a directory that leads out")
				}
				if after := filesUnder(t, base); !slices.Equal(before, after) {
					t.Errorf("outside the tree: %v, want %v", after, before)
				}
				if !v.dangling {
					if got := mustRead(t, filepath.Join(outside, "settings.json")); got != `{"secret":1}` {
						t.Errorf("the file outside was rewritten: %.80q", got)
					}
				} else if _, err := os.Lstat(outside); err == nil {
					t.Error("the directory outside was created")
				}
				skill := ""
				if strings.HasPrefix(d, ".claude/skills/") || strings.HasPrefix(d, ".agents/skills/") {
					skill = strings.Join(strings.Split(d, "/")[:3], "/") + "/"
				}
				for _, f := range files {
					if strings.HasPrefix(f, d+"/") || (skill != "" && strings.HasPrefix(f, skill)) {
						continue
					}
					if _, err := os.Lstat(filepath.Join(wt, filepath.FromSlash(f))); err != nil {
						t.Errorf("%s was not injected because of the link at %s", f, d)
					}
				}
			})
		}
	}
}

// Links that stay inside the tree. A linked directory is a layout projects use
// (.claude/skills -> ../.agents/skills) and is written through; a linked file
// is read through and then replaced, so its target keeps its bytes.
func TestInjectionLinksInsideTheTree(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		wt := t.TempDir()
		if err := os.MkdirAll(filepath.Join(wt, "shared", "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		symlinkOrSkip(t, filepath.Join("..", "shared", "skills"), filepath.Join(wt, ".claude", "skills"))
		if a, b := inject(wt); a != nil || b != nil {
			t.Fatalf("%v / %v", a, b)
		}
		mustRead(t, filepath.Join(wt, "shared", "skills", "demo", "SKILL.md"))
		if fi, err := os.Lstat(filepath.Join(wt, ".claude", "skills")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the directory link was replaced: %v %v", fi, err)
		}
	})
	t.Run("merged file", func(t *testing.T) {
		wt := t.TempDir()
		target, link := filepath.Join(wt, "conf", "claude.json"), filepath.Join(wt, ".claude", "settings.json")
		const own = `{"model":"project-choice"}`
		mustWrite(t, target, own)
		symlinkOrSkip(t, filepath.Join("..", "conf", "claude.json"), link)
		if a, b := inject(wt); a != nil || b != nil {
			t.Fatalf("%v / %v", a, b)
		}
		if got := mustRead(t, target); got != own {
			t.Errorf("the link's target was rewritten: %.80q", got)
		}
		if fi, err := os.Lstat(link); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("want a regular file in the link's place: %v %v", fi, err)
		}
		s := readSettings(t, wt)
		if s["model"] != "project-choice" || s["hooks"] == nil {
			t.Errorf("want the project's settings plus the hooks, got %v", s)
		}
	})
	t.Run("harness's own file onto .git", func(t *testing.T) {
		wt := t.TempDir()
		conf := filepath.Join(wt, ".git", "config")
		mustWrite(t, conf, "[core]\n")
		symlinkOrSkip(t, filepath.Join("..", "..", ".git", "config"), filepath.Join(wt, ".kiro", "hooks", "harness.json"))
		if a, b := inject(wt); a != nil || b != nil {
			t.Fatalf("%v / %v", a, b)
		}
		if got := mustRead(t, conf); got != "[core]\n" {
			t.Errorf(".git/config was rewritten through the link: %.80q", got)
		}
	})
	t.Run("pointer file", func(t *testing.T) {
		// CLAUDE.md -> AGENTS.md with no AGENTS.md yet: the link is left, and
		// writing AGENTS.md is what makes it resolve.
		wt := t.TempDir()
		symlinkOrSkip(t, "AGENTS.md", filepath.Join(wt, "CLAUDE.md"))
		if a, b := inject(wt); a != nil || b != nil {
			t.Fatalf("%v / %v", a, b)
		}
		if got := mustRead(t, filepath.Join(wt, "CLAUDE.md")); got != claudeMdMinimal {
			t.Errorf("CLAUDE.md reads %.80q", got)
		}
	})
}

// A second hard link to an outside file has no link to detect: only replacing
// the name, instead of writing into the file, keeps the other name's bytes.
func TestInjectionReplacesRatherThanWritesInto(t *testing.T) {
	for _, f := range injectedFiles(t) {
		if strings.HasSuffix(f, ".md") && !strings.Contains(f, "/") {
			continue // an existing pointer file is never written
		}
		wt, outside := t.TempDir(), filepath.Join(t.TempDir(), "victim")
		mustWrite(t, outside, `{}`)
		name := filepath.Join(wt, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(outside, name); err != nil {
			t.Skipf("hard link: %v", err)
		}
		if a, b := inject(wt); a != nil || b != nil {
			t.Fatalf("%s: %v / %v", f, a, b)
		}
		if got := mustRead(t, outside); got != `{}` {
			t.Errorf("%s: written into the hard-linked file: %.80q", f, got)
		}
	}
}

// Controls: what injection did before still holds. A project's own settings
// are merged, an existing file keeps its mode, a second run changes nothing,
// and no temporary file is left behind.
func TestInjectionMergesAndLeavesNoTemporaryFile(t *testing.T) {
	files := injectedFiles(t)
	wt := t.TempDir()
	mustWrite(t, filepath.Join(wt, ".claude", "settings.json"), `{"model":"m","permissions":{"deny":["Read(x)"]}}`)
	mustWrite(t, filepath.Join(wt, ".agents", "hooks.json"), `{"mine":{"Stop":[]}}`)
	script := filepath.Join(wt, ".claude", "skills", "demo", "SKILL.md")
	mustWrite(t, script, "old")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	for run := range 2 {
		if a, b := inject(wt); a != nil || b != nil {
			t.Fatalf("run %d: %v / %v", run, a, b)
		}
		if got := filesUnder(t, wt); !slices.Equal(got, files) {
			t.Fatalf("run %d: files %v, want %v", run, got, files)
		}
	}
	s := readSettings(t, wt)
	perms, _ := s["permissions"].(map[string]any)
	if s["model"] != "m" || perms["deny"] == nil || perms["allow"] == nil || s["hooks"] == nil {
		t.Errorf("claude settings not merged: %v", s)
	}
	var agy map[string]any
	if err := json.Unmarshal([]byte(mustRead(t, filepath.Join(wt, ".agents", "hooks.json"))), &agy); err != nil {
		t.Fatal(err)
	}
	if agy["mine"] == nil || agy["harness"] == nil {
		t.Errorf("agy hooks not merged: %v", agy)
	}
	if got := mustRead(t, script); got != string(linkSkills["demo/SKILL.md"].Data) {
		t.Errorf("skill not refreshed: %q", got)
	}
	if fi, err := os.Stat(script); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755) {
		t.Errorf("mode of an existing file changed: %v %v", fi.Mode(), err)
	}
}

// openKeeping runs one task on repo whose agent leaves an uncommitted file, so
// that its worktree outlives it.
func openKeeping(t *testing.T, s *Session, repo string) *mockSender {
	t.Helper()
	ps, err := NewProfileSet(AgentProfile{Name: "default", Bin: testsh.Shell(t), OneshotArgv: []string{"-c", "echo x > keep", "sh", "{prompt}"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const streamID, promptID trsf.StreamID = 78, 7
	held := &heldStream{noopBidiStream: &noopBidiStream{streamID: streamID}, release: make(chan struct{})}
	release := time.AfterFunc(10*time.Second, func() { held.once.Do(func() { close(held.release) }) })
	defer release.Stop()
	ms := &mockSender{}
	s.Sender, s.Profiles, s.Now = ms, ps, time.Now
	s.Streams = &fakeBidiLookup{
		streams: map[trsf.StreamID]trsf.BidirectionalStream{streamID: held},
		recv:    map[trsf.StreamID]trsf.ReceiveStream{promptID: &promptRecv{data: promptBodyBytes("p")}},
	}
	oer := &protocol.OpenExecRunnerRequest{TaskId: protocol.TaskID{Id: [16]byte{0x78}}, StreamId: uint64(streamID)}
	oer.SetRepoPath([]byte(repo))
	oer.SetOneshot(true)
	oer.SetPromptPresent(true)
	oer.SetPromptStreamId(uint64(promptID))
	s.handleOpenExec(context.Background(), oer)
	return ms
}

// Through handleOpenExec, on the three ways a task's tree reaches the writers.
func TestOpenExecInjectionStaysInTheTree(t *testing.T) {
	outside := func(t *testing.T) (victim, missing string) {
		dir := t.TempDir()
		victim = filepath.Join(dir, "victim")
		mustWrite(t, victim, "ORIGINAL")
		return victim, filepath.Join(dir, "missing")
	}
	plant := func(t *testing.T, tree, victim, missing string) {
		symlinkOrSkip(t, victim, filepath.Join(tree, ".kiro", "hooks", "harness.json"))
		symlinkOrSkip(t, missing, filepath.Join(tree, "CLAUDE.md"))
	}
	check := func(t *testing.T, tree, victim, missing string) {
		t.Helper()
		if got := mustRead(t, victim); got != "ORIGINAL" {
			t.Errorf("host file overwritten: %.60q", got)
		}
		if _, err := os.Lstat(missing); err == nil {
			t.Error("host file created through the dangling link")
		}
		// The control: injection did run, and the task was not refused.
		if s := readSettings(t, tree); s["hooks"] == nil {
			t.Error("the hooks were not injected")
		}
	}
	started := func(t *testing.T, ms *mockSender) string {
		t.Helper()
		for _, raw := range ms.sent {
			if m := decodeRunnerMsg(t, raw); m.Kind == protocol.RunnerMessageType_TaskStarted {
				return string(m.TaskStarted().WorktreeDir)
			}
		}
		t.Fatal("the task did not start")
		return ""
	}

	t.Run("first start, links committed", func(t *testing.T) {
		repo := newTestRepo(t)
		victim, missing := outside(t)
		plant(t, repo, victim, missing)
		gitRun(t, repo, "add", ".")
		gitRun(t, repo, "commit", "-q", "-m", "links")
		s := &Session{Roots: []Root{{Path: repo, Worktree: true, Inject: true}}}
		dir := started(t, openKeeping(t, s, repo))
		check(t, dir, victim, missing)
	})
	t.Run("resume, links left by the previous run", func(t *testing.T) {
		repo := newTestRepo(t)
		victim, missing := outside(t)
		s := &Session{Roots: []Root{{Path: repo, Worktree: true, Inject: true}}}
		first := started(t, openKeeping(t, s, repo))
		for _, f := range []string{".kiro/hooks/harness.json", "CLAUDE.md"} {
			if err := os.Remove(filepath.Join(first, f)); err != nil {
				t.Fatal(err)
			}
		}
		plant(t, first, victim, missing)
		if dir := started(t, openKeeping(t, s, repo)); dir != first {
			t.Fatalf("resumed in %s, want %s", dir, first)
		}
		check(t, first, victim, missing)
	})
	t.Run("no worktree, injection on", func(t *testing.T) {
		repo := filepath.ToSlash(t.TempDir())
		victim, missing := outside(t)
		plant(t, repo, victim, missing)
		s := &Session{AllowedRoots: []string{repo}, NoWorktree: true, ForceInjectHarnessSettings: true}
		if dir := started(t, openKeeping(t, s, repo)); dir != repo {
			t.Fatalf("ran in %s, want %s", dir, repo)
		}
		check(t, repo, victim, missing)
	})
}

// The cases above plant links before the writers run. An agent of another task
// in the same no-worktree root can plant one between two calls, so every call
// has to go through the os.Root: no path-based filesystem call in the writers.
func TestInjectionResolvesPathsOnlyThroughTheRoot(t *testing.T) {
	for _, file := range []string{"settings.go", "agentskill.go", "inject.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "os" && sel.Sel.Name != "OpenRoot" {
				t.Errorf("%s calls os.%s: it resolves a path by name; use the os.Root", file, sel.Sel.Name)
			}
			return true
		})
	}
}

// The task's directory itself replaced by a link to another repository, which
// a no-worktree task of the same root can do to an ended one's. git lists it
// as attached, and os.OpenRoot follows a link in the root's own name, so the
// resume is refused: it would also run the agent there.
func TestResumeRefusesALinkedWorktreeDirectory(t *testing.T) {
	repo, other := newTestRepo(t), newTestRepo(t)
	wm := &WorktreeManager{Repo: repo}
	dir, err := wm.Create("swapped")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := wm.Create("swapped"); err != nil || again != dir {
		t.Fatalf("control: resume of an untouched worktree: %q %v", again, err)
	}
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, other, dir)
	if got, err := wm.Create("swapped"); err == nil {
		t.Errorf("Create accepted a link to %s as the worktree %s", other, got)
	}
	if fi, err := os.Lstat(dir); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was touched: %v %v", fi, err)
	}
}

// The same one level up: a repository can commit .harness-worktrees as a link,
// and a task's first start would then make its whole tree outside.
func TestCreateRefusesALinkedWorktreesDirectory(t *testing.T) {
	repo, outside := newTestRepo(t), t.TempDir()
	symlinkOrSkip(t, outside, filepath.Join(repo, ".harness-worktrees"))
	if got, err := (&WorktreeManager{Repo: repo}).Create("first"); err == nil {
		t.Errorf("Create made %s through the link", got)
	}
	if got, err := os.ReadDir(outside); err != nil || len(got) != 0 {
		t.Errorf("made outside the repository: %v %v", got, err)
	}
}

// The agent picks the size of what the runner reads back; a sparse file costs
// it nothing. A file of the harness's own is replaced without being read, and
// one to merge is refused.
func TestInjectionBoundsWhatItReads(t *testing.T) {
	wt := t.TempDir()
	const size = 1 << 40
	own, merged := filepath.Join(wt, ".kiro", "hooks", "harness.json"), filepath.Join(wt, ".claude", "settings.json")
	for _, p := range []string{own, merged} {
		mustWrite(t, p, "")
		if err := os.Truncate(p, size); err != nil {
			t.Skipf("sparse file: %v", err)
		}
	}
	if err := WriteAgentSettings(wt); err == nil || !strings.Contains(err.Error(), "settings.json") {
		t.Errorf("err = %v, want settings.json refused", err)
	}
	if fi, err := os.Stat(own); err != nil || fi.Size() == size {
		t.Errorf("the harness's own file was not replaced: %v", err)
	}
	if fi, err := os.Stat(merged); err != nil || fi.Size() != size {
		t.Errorf("the refused file was changed: %v", err)
	}
}

// Settings may hold secrets, so the merged file is no more readable than what
// it was read from, a link's target included.
func TestInjectionKeepsAPrivateFilePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	for _, linked := range []bool{false, true} {
		wt := t.TempDir()
		settings := filepath.Join(wt, ".claude", "settings.json")
		src := settings
		if linked {
			src = filepath.Join(wt, "priv.json")
			symlinkOrSkip(t, filepath.Join("..", "priv.json"), settings)
		}
		mustWrite(t, src, `{"env":{"K":"secret"}}`)
		if err := os.Chmod(src, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteAgentSettings(wt); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(settings); err != nil || fi.Mode() != 0o600 {
			t.Errorf("linked=%v: mode %v, want 0600 (%v)", linked, fi.Mode(), err)
		}
	}
}

// os.Root refuses an absolute link even when it points back into the tree.
func TestInjectionRefusesAnAbsoluteLinkInsideTheTree(t *testing.T) {
	wt := t.TempDir()
	shared := filepath.Join(wt, "shared")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, shared, filepath.Join(wt, ".claude", "skills"))
	if err := WriteAgentSkills(wt, linkSkills); err == nil {
		t.Error("an absolute directory link was not reported")
	}
	if got := filesUnder(t, shared); len(got) != 0 {
		t.Errorf("written through the absolute link: %v", got)
	}
}
