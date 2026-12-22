package runner

import (
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// osRoots makes the /-rooted paths of a roots file, or a list of paths, absolute on
// Windows, where /a names no drive: /a becomes C:/a.
func osRoots(s string) string {
	if runtime.GOOS != "windows" {
		return s
	}
	return regexp.MustCompile(`("path": ?"|"argv":\["|^|,)/`).ReplaceAllString(s, "${1}C:/")
}

func osRoot(p string) Root { return Root{Path: osRoots(p), Worktree: true, Inject: true} }

func TestParseRootsFile(t *testing.T) {
	ok := `{
  "roots": [
    { "path": "/abs/path/repo-a" },
    { "path": "/abs/path/workspace", "worktree": false },
    { "path": "/abs/path/shared-repo", "worktree": false, "inject": true }
  ]
}`
	got, err := ParseRootsFile([]byte(osRoots(ok)))
	if err != nil {
		t.Fatalf("valid file: %v", err)
	}
	want := []Root{
		{Path: osRoots("/abs/path/repo-a"), Worktree: true, Inject: true},
		{Path: osRoots("/abs/path/workspace"), Worktree: false, Inject: false},
		{Path: osRoots("/abs/path/shared-repo"), Worktree: false, Inject: true},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("roots = %+v, want %+v", got, want)
	}

	many := make([]string, 256)
	for i := range many {
		many[i] = fmt.Sprintf(`{"path":"/r%d"}`, i)
	}
	for _, tc := range []struct{ name, file, wantErr string }{
		{"no roots key", `{}`, "roots"},
		{"empty roots", `{"roots":[]}`, "roots"},
		{"relative path", `{"roots":[{"path":"rel/x"}]}`, "rel/x"},
		{"duplicate after cleaning", `{"roots":[{"path":"/a/b"},{"path":"/a/b/"}]}`, "/a/b"},
		{"unknown key", `{"roots":[{"path":"/a","wt":false}]}`, "wt"},
		{"wrong type", `{"roots":[{"path":"/a","worktree":"no"}]}`, "worktree"},
		{"too many", `{"roots":[` + strings.Join(many, ",") + `]}`, "255"},
		{"not json", `roots: /a`, "roots"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRootsFile([]byte(osRoots(tc.file)))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want one mentioning %q", err, tc.wantErr)
			}
		})
	}
}

// Review Focus 1: a Windows root reads as `--roots` sends it today.
func TestParseRootsFileWindowsPath(t *testing.T) {
	got, err := ParseRootsFile([]byte(`{"roots":[{"path":"C:\\ws\\x"}]}`))
	if runtime.GOOS != "windows" {
		if err == nil {
			t.Fatalf("a drive path on %s parsed as absolute: %+v", runtime.GOOS, got)
		}
		return
	}
	if err != nil || got[0].Path != "C:/ws/x" {
		t.Fatalf("got %+v, %v; want C:/ws/x", got, err)
	}
}

func TestMarshalRootsFileRoundTrip(t *testing.T) {
	for _, in := range [][]Root{
		RootsFromFlags([]string{osRoots("/a"), osRoots("/b")}, true, true),
		RootsFromFlags([]string{osRoots("/a")}, false, false),
		RootsFromFlags([]string{osRoots("/a")}, true, false),
	} {
		got, err := ParseRootsFile(MarshalRootsFile(in))
		if err != nil || fmt.Sprint(got) != fmt.Sprint(in) {
			t.Fatalf("round trip of %+v = %+v, %v", in, got, err)
		}
	}
	if got := RootsFromFlags([]string{"/a"}, true, true); got[0].Worktree || !got[0].Inject {
		t.Fatalf("--no-worktree --force-inject-harness-settings = %+v", got[0])
	}
	if got := RootsFromFlags([]string{"/a"}, true, false); got[0].Worktree || got[0].Inject {
		t.Fatalf("--no-worktree = %+v", got[0])
	}
}

func TestLookupRoot(t *testing.T) {
	roots := []Root{{Path: "/a", Worktree: true, Inject: true}, {Path: "/a/b", Inject: true}}
	if r, ok := LookupRoot(roots, "/a/b"); !ok || r.Worktree {
		t.Fatalf("lookup /a/b = %+v, %v", r, ok)
	}
	if _, ok := LookupRoot(roots, "/a/c"); ok {
		t.Fatal("/a/c matched a root it is only under")
	}
}

// Roots-reload spec R5: the file may carry max_tasks, 1..8192 (bodies-streamed spec B10).
func TestParseRootsConfigMaxTasks(t *testing.T) {
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/a"}]}`)))
	if err != nil || c.MaxTasks != 0 {
		t.Fatalf("absent: %+v %v", c, err)
	}
	c, err = ParseRootsConfig([]byte(osRoots(`{"max_tasks":24,"roots":[{"path":"/a"}]}`)))
	if err != nil || c.MaxTasks != 24 || len(c.Roots) != 1 {
		t.Fatalf("24: %+v %v", c, err)
	}
	for _, bad := range []string{`0`, `-1`, `65536`, `"8"`, `1.5`} {
		if _, err := ParseRootsConfig([]byte(osRoots(`{"max_tasks":` + bad + `,"roots":[{"path":"/a"}]}`))); err == nil || !strings.Contains(err.Error(), "max_tasks") {
			t.Errorf("max_tasks %s: %v, want an error naming max_tasks", bad, err)
		}
	}
}

func TestEffectiveMaxTasks(t *testing.T) {
	if n := EffectiveMaxTasks(RootsConfig{MaxTasks: 24}, 4); n != 24 {
		t.Errorf("file 24, flag 4: %d", n)
	}
	if n := EffectiveMaxTasks(RootsConfig{}, 4); n != 4 {
		t.Errorf("no key, flag 4: %d", n)
	}
}

func TestMarshalRootsConfigMaxTasks(t *testing.T) {
	in := RootsConfig{Roots: []Root{osRoot("/a")}, MaxTasks: 6}
	got, err := ParseRootsConfig(MarshalRootsConfig(in))
	if err != nil || got.MaxTasks != 6 {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if b := MarshalRootsConfig(RootsConfig{Roots: in.Roots}); strings.Contains(string(b), "max_tasks") {
		t.Fatalf("no max_tasks written: %s", b)
	}
}

// Bodies-streamed spec B10: a runner runs at most protocol.MaxRunnerTasks
// tasks, so the answer's accepted bitmap fits one datagram.
func TestRootsFileMaxTasksBound(t *testing.T) {
	if c, err := ParseRootsConfig([]byte(osRoots(`{"max_tasks":8192,"roots":[{"path":"/a"}]}`))); err != nil || c.MaxTasks != 8192 {
		t.Fatalf("8192: %+v %v", c, err)
	}
	_, err := ParseRootsConfig([]byte(osRoots(`{"max_tasks":8193,"roots":[{"path":"/a"}]}`)))
	if err == nil || !strings.Contains(err.Error(), "8192") {
		t.Fatalf("8193: %v, want an error naming 8192", err)
	}
}
