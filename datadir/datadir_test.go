package datadir

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func skipModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
}

func TestCreateTightensAnExistingDirectory(t *testing.T) {
	skipModes(t)
	dir := filepath.Join(t.TempDir(), "a", "b")
	for range 2 {
		if err := Create(dir); err != nil {
			t.Fatal(err)
		}
		if m := mode(t, dir); m != 0o700 {
			t.Fatalf("mode %o", m)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreateLeavesASharedDirectoryAlone(t *testing.T) {
	skipModes(t)
	dir := t.TempDir()
	want := os.FileMode(0o777) | os.ModeSticky
	if err := os.Chmod(dir, want); err != nil {
		t.Fatal(err)
	}
	if err := Create(dir); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode()&(os.ModePerm|os.ModeSticky) != want {
		t.Fatalf("mode %v, %v", fi.Mode(), err)
	}
}

// Tighten reaches the named entries, however deep, and nothing else: not a
// neighbour, and not what a symlink among them points at.
func TestTightenChangesOnlyWhatIsNamed(t *testing.T) {
	skipModes(t)
	base := t.TempDir()
	want := map[string]os.FileMode{"d/log": 0o600, "d/held/a": 0o600, "d/board/archive/b": 0o600, "d/board/archive": 0o700,
		"d/held": 0o700, "d/other": 0o644, "out": 0o644}
	for name := range want {
		p := filepath.Join(base, name)
		if name == "d/held" || name == "d/board/archive" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{p, filepath.Dir(p)} {
			m := os.FileMode(0o644)
			if q != p {
				m = 0o755
			}
			if err := os.Chmod(q, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Symlink(filepath.Join(base, "out"), filepath.Join(base, "d", "held", "link")); err != nil {
		t.Fatal(err)
	}
	if err := Tighten(filepath.Join(base, "d"), "log", "held", "board", "absent"); err != nil {
		t.Fatal(err)
	}
	for name, m := range want {
		if got := mode(t, filepath.Join(base, name)); got != m {
			t.Errorf("%s: mode %o, want %o", name, got, m)
		}
	}
}

func TestFilesAreCreatedAndMadePrivate(t *testing.T) {
	skipModes(t)
	dir := t.TempDir()
	old := filepath.Join(dir, "log")
	for _, p := range []string{old, filepath.Join(dir, "conf"), filepath.Join(dir, "conf.tmp")} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o644); err != nil { // whatever the umask
			t.Fatal(err)
		}
	}
	h, err := At(old).OpenFile(os.O_APPEND | os.O_CREATE | os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	h.Close()
	if err := In(dir, "conf").Write([]byte("y")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"log", "conf"} {
		if m := mode(t, filepath.Join(dir, n)); m != 0o600 {
			t.Errorf("%s: mode %o", n, m)
		}
	}
}

// Every operation refuses a name that leads out of the directory, by ".." and
// by a symlink on the way, and works beside it.
func TestNothingLeavesTheDirectory(t *testing.T) {
	base := t.TempDir()
	dir, out := filepath.Join(base, "in"), filepath.Join(base, "out")
	for _, d := range []string{dir, out} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(out, "f")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(dir, "link")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	ops := map[string]func(File) error{
		"ReadFile":  func(f File) error { _, err := f.ReadFile(); return err },
		"Stat":      func(f File) error { _, err := f.Stat(); return err },
		"Truncate":  func(f File) error { return f.Truncate(0) },
		"Write":     func(f File) error { return f.Write([]byte("x")) },
		"Remove":    File.Remove,
		"RemoveAll": File.RemoveAll,
		"OpenFile":  func(f File) error { h, err := f.OpenFile(os.O_RDWR); h.Close(); return err },
	}
	for name, op := range ops {
		for _, f := range []File{In(dir, "..", "out", "f"), In(dir, "link", "f")} {
			if err := op(f); err == nil {
				t.Errorf("%s reached %s", name, f)
			}
			if b, err := os.ReadFile(secret); err != nil || string(b) != "secret" {
				t.Fatalf("%s on %s changed the file outside: %q, %v", name, f, b, err)
			}
		}
		ok := In(dir, "f")
		if err := ok.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		if err := op(ok); err != nil {
			t.Errorf("control: %s: %v", name, err)
		}
	}
	for _, f := range []File{In(dir, "link", "d"), In(dir, "..", "out", "d")} {
		if f.MkdirAll() == nil {
			t.Errorf("MkdirAll reached %s", f)
		}
	}
	if _, err := In(dir, "link").ReadDir(); err == nil {
		t.Error("ReadDir listed the directory outside")
	}
}

func TestReadDirIsSorted(t *testing.T) {
	dir := t.TempDir()
	want := "a b c d e"
	for _, n := range []string{"d", "b", "e", "a", "c"} {
		if err := In(dir, n).Write(nil); err != nil {
			t.Fatal(err)
		}
	}
	es, err := In(dir, ".").ReadDir()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range es {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != want {
		t.Fatalf("%v", got)
	}
}

func TestAFailedRewriteKeepsTheOldFile(t *testing.T) {
	f := In(t.TempDir(), "f")
	if err := f.Write([]byte("old")); err != nil {
		t.Fatal(err)
	}
	fail := errors.New("no")
	if err := f.Rewrite(func(w io.Writer) error { _, _ = w.Write([]byte("new")); return fail }); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	if b, err := f.ReadFile(); err != nil || string(b) != "old" {
		t.Fatalf("%q, %v", b, err)
	}
	if _, err := f.Suffixed(".tmp").Stat(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the temporary file is left: %v", err)
	}
}

// The packages that keep state in the data directory touch files through this
// package only.
func TestStoresOpenFilesOnlyThroughDatadir(t *testing.T) {
	banned := map[string]bool{}
	for _, n := range strings.Fields("Open OpenFile Create ReadFile WriteFile ReadDir Stat Lstat Mkdir MkdirAll Remove RemoveAll Rename Truncate Chmod Symlink Link DirFS OpenRoot") {
		banned["os."+n] = true
	}
	for _, n := range []string{"Walk", "WalkDir", "Glob", "EvalSymlinks"} {
		banned["filepath."+n] = true
	}
	for _, dir := range []string{"../server", "../agentboard"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) < 5 {
			t.Fatalf("%s: %d files, %v", dir, len(files), err)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok && banned[pkg.Name+"."+sel.Sel.Name] {
						t.Errorf("%s: %s.%s: use datadir", fset.Position(sel.Pos()), pkg.Name, sel.Sel.Name)
					}
				}
				return true
			})
		}
	}
}
