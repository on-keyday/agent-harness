package agentskills

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDescription(t *testing.T) {
	// Every listed skill must expose a non-empty frontmatter description.
	names, err := List()
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	for _, n := range names {
		d, err := Description(n)
		if err != nil {
			t.Errorf("Description(%q): %v", n, err)
			continue
		}
		if d == "" {
			t.Errorf("skill %q has an empty description", n)
		}
	}
	// A skill without frontmatter yields "" (not an error path we can hit via
	// real skills, so exercise the parser directly).
	if got := frontmatterField([]byte("# no frontmatter\n"), "description"); got != "" {
		t.Errorf("frontmatterField(no frontmatter) = %q, want empty", got)
	}
	if got := frontmatterField([]byte("---\ndescription: hi there\n---\n"), "description"); got != "hi there" {
		t.Errorf("frontmatterField = %q, want %q", got, "hi there")
	}
}

func TestList(t *testing.T) {
	names, err := List()
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	// Every listed name must resolve to a non-empty skill, and the list must
	// stay sorted. Names are enumerated from the embed FS, so this also guards
	// against a directory sneaking in without a SKILL.md.
	if len(names) == 0 {
		t.Fatal("List() returned no skills")
	}
	for i, n := range names {
		if i > 0 && names[i-1] > n {
			t.Errorf("List() not sorted: %q before %q", names[i-1], n)
		}
		b, err := Skill(n)
		if err != nil || len(b) == 0 {
			t.Errorf("listed skill %q does not resolve: err=%v len=%d", n, err, len(b))
		}
	}
	// The core skills must be present.
	want := map[string]bool{"codebase-tour": false, "harness-cli": false, "independent-review": false, "landing-to-main": false, "session-debugging": false}
	for _, n := range names {
		if _, ok := want[n]; ok {
			want[n] = true
		}
	}
	for n, seen := range want {
		if !seen {
			t.Errorf("List() missing expected skill %q", n)
		}
	}
}

func TestSkillHarnessCLI(t *testing.T) {
	b, err := Skill("harness-cli")
	if err != nil {
		t.Fatalf("Skill(harness-cli): %v", err)
	}
	if len(b) == 0 {
		t.Fatal("harness-cli skill is empty")
	}
}

func TestSkillIndependentReview(t *testing.T) {
	b, err := Skill("independent-review")
	if err != nil {
		t.Fatalf("Skill(independent-review): %v", err)
	}
	if len(b) == 0 {
		t.Fatal("independent-review skill is empty")
	}
}

func TestSkillLandingToMain(t *testing.T) {
	b, err := Skill("landing-to-main")
	if err != nil {
		t.Fatalf("Skill(landing-to-main): %v", err)
	}
	if len(b) == 0 {
		t.Fatal("landing-to-main skill is empty")
	}
}

func TestSkillSessionDebugging(t *testing.T) {
	b, err := Skill("session-debugging")
	if err != nil {
		t.Fatalf("Skill(session-debugging): %v", err)
	}
	if len(b) == 0 {
		t.Fatal("session-debugging skill is empty")
	}
}

func TestSkillUnknown(t *testing.T) {
	if _, err := Skill("nope"); err == nil {
		t.Fatal("expected error for unknown skill")
	}
}

// TestListFSFiltersNonSkillEntries pins the filter the runner's on-disk source
// depends on. The embed FS is curated by the //go:embed directive, so List()
// never had to reject anything; an os.DirFS handed to ListFS is not curated —
// os.DirFS("runner/agentskills") also carries this package's .go files, and a
// checkout's .claude/skills carries repo-only skills. Only a top-level
// directory holding a SKILL.md counts.
func TestListFSFiltersNonSkillEntries(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"beta-skill", "alpha-skill"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte("body\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A directory with no SKILL.md, and a plain file at top level.
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "embed.go"), []byte("package agentskills\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	names, err := ListFS(os.DirFS(dir))
	if err != nil {
		t.Fatalf("ListFS: %v", err)
	}
	want := []string{"alpha-skill", "beta-skill"} // sorted
	if len(names) != len(want) {
		t.Fatalf("ListFS = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("ListFS = %v, want %v", names, want)
		}
	}
}

// TestListFSEmptyDir: a directory with nothing skill-shaped in it lists no
// skills rather than erroring. agent-runner turns that into a startup failure
// (see resolveAgentSkillsDir) — the distinction matters because injection
// itself is a Warn-only step, so a typo'd path must be caught before any task
// runs, not per task.
func TestListFSEmptyDir(t *testing.T) {
	names, err := ListFS(os.DirFS(t.TempDir()))
	if err != nil {
		t.Fatalf("ListFS on an empty dir: %v", err)
	}
	if len(names) != 0 {
		t.Fatalf("ListFS on an empty dir = %v, want none", names)
	}
}

// TestListFSOverEmbedMatchesList keeps the two entry points from drifting:
// List() must stay a thin wrapper, or the embedded and on-disk paths could
// start disagreeing about what a skill is.
func TestListFSOverEmbedMatchesList(t *testing.T) {
	viaList, err := List()
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	viaFS, err := ListFS(FS)
	if err != nil {
		t.Fatalf("ListFS(FS): %v", err)
	}
	if len(viaList) != len(viaFS) {
		t.Fatalf("List() = %v, ListFS(FS) = %v", viaList, viaFS)
	}
	for i := range viaList {
		if viaList[i] != viaFS[i] {
			t.Fatalf("List() = %v, ListFS(FS) = %v", viaList, viaFS)
		}
	}
}

// mirrorDirs are the checked-in copies of the embedded skills, relative to the
// repo root: .claude/ is what a claude session in THIS repo loads, .agents/ is
// what other harnesses read. This package is the go:embed source of truth, so
// both are copies and neither may drift from it.
var mirrorDirs = []string{".claude/skills", ".agents/skills"}

// repoRoot is this package's directory (the test's working dir) walked back to
// the checkout root.
const repoRoot = "../.."

// TestMirrorsMatchEmbeddedSkills is the mechanical form of surface-parity
// checklist item 35: an embedded skill is edited HERE and mirrored to
// .claude/skills and .agents/skills in the same commit.
//
// It exists because that rule was manual and drifted three times in a row: at
// the time this test was written, .agents/ carried an older harness-cli,
// landing-to-main and supervising-workers than the embed FS did, so agents in
// other repositories were reading instructions this repo had already replaced —
// silently, because nothing compared the two. Same reasoning as keys_test's
// binding/help pair: a rule that only lives in a checklist is a rule that gets
// walked past.
//
// Byte-identical, not "close enough": a mirror that is merely similar is the
// state that produced the drift, and there is no editorial difference between
// the copies to preserve.
func TestMirrorsMatchEmbeddedSkills(t *testing.T) {
	names, err := List()
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	for _, n := range names {
		want, err := Skill(n)
		if err != nil {
			t.Fatalf("Skill(%q): %v", n, err)
		}
		for _, dir := range mirrorDirs {
			path := filepath.Join(repoRoot, dir, n, "SKILL.md")
			got, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("%s: %v — mirror the embedded skill there in the same commit", path, err)
				continue
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s differs from the embedded runner/agentskills/%s/SKILL.md "+
					"(%d vs %d bytes); copy the embedded file over it", path, n, len(got), len(want))
			}
		}
	}
}

// TestAgentsMirrorHasNoExtraSkills guards the other direction for .agents/,
// which is read by non-Claude agents working in THIS repository (other
// repositories receive only the embedded skills via runner/agentskills): a
// skill there that is neither embedded nor a repo-local skill in
// .claude/skills/ is a stale copy of a removed skill (or a broken symlink).
func TestAgentsMirrorHasNoExtraSkills(t *testing.T) {
	names, err := List()
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	embedded := make(map[string]bool, len(names))
	for _, n := range names {
		embedded[n] = true
	}
	entries, err := os.ReadDir(filepath.Join(repoRoot, ".agents/skills"))
	if err != nil {
		t.Fatalf("read .agents/skills: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(repoRoot, ".agents/skills", name)
		info, err := os.Stat(full)
		if err != nil {
			t.Errorf(".agents/skills/%s: %v", name, err)
			continue
		}
		if !info.IsDir() || embedded[name] {
			continue
		}
		// Repo-local skills (dummy-harness, implementation-pitfalls,
		// surface-parity-checklist) live canonically in .claude/skills/ and may
		// be symlinked into .agents/skills/ for non-Claude agents in this repo.
		if _, err := os.Stat(filepath.Join(repoRoot, ".claude/skills", name, "SKILL.md")); err == nil {
			continue
		}
		t.Errorf(".agents/skills/%s is neither an embedded skill nor a repo-local "+
			"skill in .claude/skills/: remove it, or add it to runner/agentskills", name)
	}
}

// plainScalarProblem reports WHY a frontmatter value would be read differently
// by frontmatterField (which returns the rest of the line verbatim) and by a
// real YAML parser, or "" when the two agree.
//
// The fix for any of these is to rewrite the value, never to quote it:
// frontmatterField does not strip quotes, so a quoted value reaches
// `harness-cli skill ls` with the quotes attached.
func plainScalarProblem(value string) string {
	switch {
	case value == "":
		return "empty"
	case strings.Contains(value, ": ") || strings.HasSuffix(value, ":"):
		return "a colon here opens a nested mapping and YAML refuses the whole file (an em dash reads the same)"
	case strings.Contains(value, " #"):
		return `" #" opens a YAML comment: YAML truncates the value there and frontmatterField does not`
	case strings.ContainsAny(value[:1], "'\"[]{}&*!|>%@`"):
		return "leading YAML indicator " + value[:1] + ": frontmatterField keeps it verbatim while YAML gives it a meaning"
	}
	return ""
}

// frontmatterLines returns the top-level lines between the opening and closing
// `---`. Indented and comment lines are skipped — frontmatterField matches on a
// line prefix, so a nested value is invisible to it either way.
func frontmatterLines(md []byte) []string {
	s := string(md)
	if !strings.HasPrefix(s, "---\n") && !strings.HasPrefix(s, "---\r\n") {
		return nil
	}
	var out []string
	for _, raw := range strings.Split(s, "\n")[1:] {
		line := strings.TrimRight(raw, "\r")
		if line == "---" {
			break
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		out = append(out, line)
	}
	return out
}

// TestFrontmatterFieldsArePlainScalars pins a contract frontmatterField has
// always depended on and never stated: it hands back the rest of the line
// untouched, so a value means the same thing to it and to a YAML parser only
// while it stays a PLAIN scalar.
//
// It exists because the contract was implicit and broke silently.
// harness-cli-from-a-tool's description carried "the additive part: the send
// call" — a colon-space inside an unquoted value. Go's scanner returned the
// line and every other test in this file passed, while a strict YAML loader
// rejected the file outright ("mapping values are not allowed here"), so on a
// runtime that parses frontmatter properly the skill did not load AT ALL.
// Found 2026-09-22 on a live peer whose runtime loads frontmatter through a
// strict YAML parser: its session listed the file under "[Skill conflicts]".
// Claude Code tolerates it, which is why nothing on this side had noticed —
// and why the guards here were blind to it. TestDescription and
// TestMirrorsMatchEmbeddedSkills both read the file through frontmatterField,
// the same lenient scanner the bug lives under.
func TestFrontmatterFieldsArePlainScalars(t *testing.T) {
	// The checker must catch the shape that got through, and the silent
	// variants beside it — a lint that cannot fail is not a guard.
	for _, bad := range []string{
		"A recipe for the additive part: the send call",
		"a value ending in a colon:",
		"a value with a trailing # comment",
		`"quoted, so YAML strips what frontmatterField keeps"`,
		"",
	} {
		if plainScalarProblem(bad) == "" {
			t.Errorf("plainScalarProblem(%q) reported no problem, want one", bad)
		}
	}
	if why := plainScalarProblem("Use when talking to other agents — prose, an em dash, no indicators"); why != "" {
		t.Errorf("plainScalarProblem(plain prose) = %q, want no problem", why)
	}

	names, err := List()
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	for _, n := range names {
		b, err := Skill(n)
		if err != nil {
			t.Fatalf("Skill(%q): %v", n, err)
		}
		lines := frontmatterLines(b)
		if len(lines) == 0 {
			t.Errorf("%s: no frontmatter — Description() and every consumer of it read empty", n)
			continue
		}
		for _, line := range lines {
			key, value, ok := strings.Cut(line, ":")
			if !ok {
				t.Errorf("%s: frontmatter line is not `key: value`, so frontmatterField cannot read it:\n    %s", n, line)
				continue
			}
			if why := plainScalarProblem(strings.TrimSpace(value)); why != "" {
				t.Errorf("%s: frontmatter %q is not a plain scalar — %s:\n    %s", n, key, why, line)
			}
		}
	}
}

// The embed directive leaves out names starting with "_" or ".": a cache a
// script left behind stays out, and a skill's own file named so would go
// missing silently, so it fails here.
func TestSkillFilesAreEmbedded(t *testing.T) {
	names, err := List()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		err := fs.WalkDir(FS, name, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Name() == "__pycache__" {
				t.Errorf("%s is embedded", p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		err = fs.WalkDir(os.DirFS("."), name, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Name() == "__pycache__" {
				return fs.SkipDir
			}
			if !d.IsDir() {
				if _, err := fs.Stat(FS, p); err != nil {
					t.Errorf("%s is not embedded: rename it, its name (or a directory's) starts with _ or .", p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestEveryClaudeSkillIsInAgents is the direction the mirror tests leave out: a
// repo-local skill added under .claude/skills alone is one no agent but claude
// lists.
func TestEveryClaudeSkillIsInAgents(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(repoRoot, ".claude/skills"))
	if err != nil {
		t.Fatalf("read .claude/skills: %v", err)
	}
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(repoRoot, ".agents/skills", e.Name(), "SKILL.md")); err != nil {
			t.Errorf(".claude/skills/%s is not in .agents/skills (%v): "+
				"ln -s ../../.claude/skills/%s .agents/skills/", e.Name(), err, e.Name())
		}
	}
}
