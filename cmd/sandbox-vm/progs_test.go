//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func progFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "harness-cli")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, mode)
	return p
}

func TestProgsKey(t *testing.T) {
	a := progFile(t, "A", 0o755)
	k := func(ps ...Program) string {
		t.Helper()
		key, err := progsKey(ps)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	base := k(Program{a, "/usr/local/bin/harness-cli"})
	if base != k(Program{a, "/usr/local/bin/harness-cli"}) {
		t.Fatal("not stable")
	}
	b := progFile(t, "B", 0o755)
	m := progFile(t, "A", 0o700)
	c := progFile(t, "C", 0o755)
	for name, other := range map[string]string{
		"content": k(Program{b, "/usr/local/bin/harness-cli"}),
		"mode":    k(Program{m, "/usr/local/bin/harness-cli"}),
		"guest":   k(Program{a, "/usr/bin/harness-cli"}),
		"order":   k(Program{c, "/x"}, Program{a, "/usr/local/bin/harness-cli"}),
		// The image holds /<i>/<basename of Host> (final review, 3).
		"host basename": k(Program{renamedCopy(t, a, "harness-cli-2"), "/usr/local/bin/harness-cli"}),
	} {
		if other == base {
			t.Errorf("key does not change with %s", name)
		}
	}
	if k(Program{a, "/a"}, Program{c, "/c"}) == k(Program{c, "/c"}, Program{a, "/a"}) {
		t.Error("key does not change with order")
	}
}

func TestProgsImageReuses(t *testing.T) {
	_, log := stubTools(t)
	cache := t.TempDir()
	ps := []Program{{progFile(t, "A", 0o755), "/usr/local/bin/harness-cli"}}
	var wg sync.WaitGroup
	outs := make([]string, 2)
	for i := range outs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := progsImage(cache, ps, 1000, 1000)
			if err != nil {
				t.Errorf("progsImage %d: %v", i, err)
			}
			outs[i] = p
		}(i)
	}
	wg.Wait()
	if outs[0] == "" || outs[0] != outs[1] || !strings.HasPrefix(filepath.Base(outs[0]), "progs-") {
		t.Fatalf("paths %q %q", outs[0], outs[1])
	}
	again, err := progsImage(cache, ps, 1000, 1000)
	if err != nil || again != outs[0] {
		t.Fatalf("third call: %q %v", again, err)
	}
	calls, _ := os.ReadFile(log)
	if n := strings.Count(string(calls), "mkfs"); n != 1 {
		t.Fatalf("mkfs ran %d times, want 1", n)
	}
	entries, _ := os.ReadDir(cache)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".building") || strings.HasSuffix(e.Name(), ".staging") {
			t.Fatalf("leftover %s", e.Name())
		}
	}
}

func TestProgsImageRebuildsOnChangeAndPrunesOld(t *testing.T) {
	stubTools(t)
	cache := t.TempDir()
	src := progFile(t, "A", 0o755)
	ps := []Program{{src, "/usr/local/bin/harness-cli"}}
	a, err := progsImage(cache, ps, 1000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-25 * time.Hour)
	os.Chtimes(a, old, old)
	os.WriteFile(src, []byte("B"), 0o755) // a make build
	b, err := progsImage(cache, ps, 1000, 1000)
	if err != nil || b == a {
		t.Fatalf("no rebuild: %q %v", b, err)
	}
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Fatalf("image unused for 25 h kept: %v", err)
	}
	// A fresh image of another build is kept: a run may have just started on it.
	os.WriteFile(src, []byte("A"), 0o755)
	a2, err := progsImage(cache, ps, 1000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(src, []byte("B"), 0o755)
	if _, err := progsImage(cache, ps, 1000, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a2); err != nil {
		t.Fatalf("fresh image of another build removed: %v", err)
	}
}

func renamedCopy(t *testing.T, src, name string) string {
	t.Helper()
	b, _ := os.ReadFile(src)
	fi, _ := os.Stat(src)
	p := filepath.Join(t.TempDir(), name)
	os.WriteFile(p, b, fi.Mode().Perm())
	os.Chmod(p, fi.Mode().Perm())
	return p
}

// A program replaced between the key and the copy (a make build racing the
// start) must not be cached under the old content's name (final review, 2).
func TestProgsBuildRefusesContentChangedSinceKey(t *testing.T) {
	stubTools(t)
	cache := t.TempDir()
	src := progFile(t, "A", 0o755)
	ps := []Program{{src, "/usr/local/bin/harness-cli"}}
	key, digests, err := progsKeyDigests(ps)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(src, []byte("B"), 0o755)
	final := filepath.Join(cache, "progs-"+key[:16]+".ext4")
	if err := buildProgs(cache, "progs-"+key[:16], final, ps, digests, 1000, 1000); err == nil {
		t.Fatal("built from content that changed since the key")
	}
	if _, err := os.Stat(final); !os.IsNotExist(err) {
		t.Fatalf("an image was left under the old key: %v", err)
	}
}

// progTree is a package-like directory: a, sub/b and a relative link l -> a.
func progTree(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "pkg")
	os.MkdirAll(filepath.Join(d, "sub"), 0o755)
	os.WriteFile(filepath.Join(d, "a"), []byte("A"), 0o644)
	os.WriteFile(filepath.Join(d, "sub", "b"), []byte("B"), 0o755)
	os.Chmod(filepath.Join(d, "sub", "b"), 0o755)
	if err := os.Symlink("a", filepath.Join(d, "l")); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestProgsKeyTree(t *testing.T) {
	key := func(d string) string {
		t.Helper()
		k, err := progsKey([]Program{{d, "/opt/pkg"}})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	d := progTree(t)
	base := key(d)
	if key(d) != base {
		t.Fatal("not stable")
	}
	for name, mut := range map[string]func(string){
		"content": func(d string) { os.WriteFile(filepath.Join(d, "sub", "b"), []byte("C"), 0o755) },
		"mode":    func(d string) { os.Chmod(filepath.Join(d, "a"), 0o600) },
		"name":    func(d string) { os.Rename(filepath.Join(d, "sub", "b"), filepath.Join(d, "sub", "c")) },
		"link":    func(d string) { os.Remove(filepath.Join(d, "l")); os.Symlink("sub/b", filepath.Join(d, "l")) },
	} {
		d := progTree(t)
		mut(d)
		if key(d) == base {
			t.Errorf("key does not change with %s", name)
		}
	}
}

func TestProgsImageCopiesTree(t *testing.T) {
	_, _ = stubTools(t)
	// A mkfs stand-in that keeps a copy of the tree it was given.
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "mkfs.ext4"), []byte("#!/bin/sh\nfor a; do last=$a; done\n"+
		"for a; do case $p in -d) cp -a \"$a\" \"$last.tree\";; esac; p=$a; done\necho image > \"$last\"\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	cache := t.TempDir()
	img, err := progsImage(cache, []Program{{progTree(t), "/opt/pkg"}}, 1000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSuffix(img, ".ext4") + ".building.tree"
	if b, err := os.ReadFile(filepath.Join(tree, "0", "pkg", "sub", "b")); err != nil || string(b) != "B" {
		t.Fatalf("sub/b: %q %v", b, err)
	}
	if l, err := os.Readlink(filepath.Join(tree, "0", "pkg", "l")); err != nil || l != "a" {
		t.Fatalf("link: %q %v", l, err)
	}
	if fi, err := os.Stat(filepath.Join(tree, "0", "pkg", "sub", "b")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode: %v %v", fi, err)
	}
}

func TestCopyTreeRefusesEscapingLink(t *testing.T) {
	for _, target := range []string{"../../etc/passwd", "/etc/passwd", "sub/../../x"} {
		d := progTree(t)
		os.Symlink(target, filepath.Join(d, "bad"))
		if _, _, err := programDigest(d, filepath.Join(t.TempDir(), "out")); err == nil {
			t.Errorf("link %q copied", target)
		}
		if _, err := progsKey([]Program{{d, "/opt/pkg"}}); err == nil {
			t.Errorf("link %q accepted in the key", target)
		}
	}
}
