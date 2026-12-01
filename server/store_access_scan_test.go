package server

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// typedServer is package server's non-test sources type-checked from source,
// its dependencies read from the export data `go list -deps -export` reports.
// The scan resolves each selector to the method or field it selects, so a
// store reached through a local variable, a method value or an aliased import
// is the same store, and an unrelated type's Get is not.
type typedServer struct {
	fset  *token.FileSet
	files []*ast.File
	info  *types.Info
	pkg   *types.Package
}

var (
	typedServerOnce sync.Once
	typedServerVal  *typedServer
	typedServerErr  error
)

func loadTypedServer(t *testing.T) *typedServer {
	t.Helper()
	typedServerOnce.Do(func() { typedServerVal, typedServerErr = typeCheckServer() })
	if typedServerErr != nil {
		// Fail closed: a scan that cannot resolve a receiver cannot vouch for it.
		t.Fatalf("type-check package server for the store-access scan: %v", typedServerErr)
	}
	return typedServerVal
}

func typeCheckServer() (*typedServer, error) {
	listed, err := exec.Command("go", "list", "-f", "{{.Dir}}\n{{join .GoFiles \"\\n\"}}", ".").Output()
	if err != nil {
		return nil, fmt.Errorf("go list .: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(listed)), "\n")
	dir, names := lines[0], lines[1:]

	deps, err := exec.Command("go", "list", "-deps", "-export", "-f", "{{.ImportPath}}\t{{.Export}}", ".").Output()
	if err != nil {
		var ee *exec.ExitError
		if errorsAs(err, &ee) {
			return nil, fmt.Errorf("go list -deps -export: %w\n%s", err, ee.Stderr)
		}
		return nil, fmt.Errorf("go list -deps -export: %w", err)
	}
	exports := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(deps))
	for sc.Scan() {
		path, file, _ := strings.Cut(sc.Text(), "\t")
		if file != "" {
			exports[path] = file
		}
	}

	fset := token.NewFileSet()
	var files []*ast.File
	for _, n := range names {
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	lookup := func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok {
			return nil, fmt.Errorf("no export data for %q", path)
		}
		return os.Open(file)
	}
	var firstErr error
	conf := types.Config{
		Importer: importer.ForCompiler(fset, "gc", lookup),
		Error: func(err error) {
			if firstErr == nil {
				firstErr = err
			}
		},
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Uses:       map[*ast.Ident]types.Object{},
		Defs:       map[*ast.Ident]types.Object{},
	}
	pkg, _ := conf.Check("github.com/on-keyday/agent-harness/server", fset, files, info)
	if firstErr != nil {
		return nil, firstErr
	}
	return &typedServer{fset: fset, files: files, info: info, pkg: pkg}, nil
}

func errorsAs(err error, target **exec.ExitError) bool {
	ee, ok := err.(*exec.ExitError)
	if ok {
		*target = ee
	}
	return ok
}

// storeRef is one reference to a member of a watched type: "Type.Member" and
// "file.go:Func" of the top-level function it sits in (a closure counts as its
// enclosing function; a method by its name alone, as server/gate/callers.go
// spells callers).
type storeRef struct {
	Member string
	Site   string
}

// storeRefs returns every selector in the server's non-test sources that
// selects a method or field of one of types ("pkgpath.Name"), as a method
// call, a method value, a method expression or a field read. References from
// a method of the same type are its own implementation and are left out.
func storeRefs(t *testing.T, typeNames ...string) []storeRef {
	t.Helper()
	ts := loadTypedServer(t)
	watched := map[string]bool{}
	for _, n := range typeNames {
		watched[n] = true
	}
	named := func(typ types.Type) (string, bool) {
		if p, ok := typ.(*types.Pointer); ok {
			typ = p.Elem()
		}
		n, ok := typ.(*types.Named)
		if !ok || n.Obj().Pkg() == nil {
			return "", false
		}
		full := n.Obj().Pkg().Path() + "." + n.Obj().Name()
		return n.Obj().Name(), watched[full]
	}
	var refs []storeRef
	for _, f := range ts.files {
		file := filepath.Base(ts.fset.Position(f.Pos()).Filename)
		for _, d := range f.Decls {
			where := file + ":package-level"
			own := ""
			if fd, ok := d.(*ast.FuncDecl); ok {
				where = file + ":" + fd.Name.Name
				if fd.Recv != nil && len(fd.Recv.List) == 1 {
					if tv := ts.info.TypeOf(fd.Recv.List[0].Type); tv != nil {
						own, _ = named(tv)
					}
				}
			}
			ast.Inspect(d, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				s, ok := ts.info.Selections[sel]
				if !ok {
					return true
				}
				recv := s.Recv()
				if s.Kind() != types.FieldVal {
					// The method's declared receiver, not the static type
					// it was selected through (an embedded store's method
					// is still the store's).
					recv = s.Obj().(*types.Func).Type().(*types.Signature).Recv().Type()
				}
				tn, ok := named(recv)
				if !ok || tn == own {
					return true
				}
				refs = append(refs, storeRef{Member: tn + "." + sel.Sel.Name, Site: where})
				return true
			})
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Member != refs[j].Member {
			return refs[i].Member < refs[j].Member
		}
		return refs[i].Site < refs[j].Site
	})
	return refs
}

// TestStoreAccessInventory prints every reference to the stores P3 guards,
// one "Type.Member<TAB>file.go:Func<TAB>count" per line. It asserts nothing;
// the plan's Task 1 inventory is read from it.
func TestStoreAccessInventory(t *testing.T) {
	if os.Getenv("STORE_ACCESS_INVENTORY") == "" {
		t.Skip("set STORE_ACCESS_INVENTORY=1 to print the inventory")
	}
	const pkg = "github.com/on-keyday/agent-harness/"
	refs := storeRefs(t,
		pkg+"server.TaskStore", pkg+"server.Registry", pkg+"server.RunnerKeyStore",
		pkg+"server.ScheduleStore", pkg+"server.RecordStore", pkg+"server.ActionStore",
		pkg+"server.execRegistry", pkg+"server.portForwardRegistry", pkg+"agentboard.Board")
	counts := map[storeRef]int{}
	var order []storeRef
	for _, r := range refs {
		if counts[r] == 0 {
			order = append(order, r)
		}
		counts[r]++
	}
	var b strings.Builder
	for _, r := range order {
		fmt.Fprintf(&b, "%s\t%s\t%d\n", r.Member, r.Site, counts[r])
	}
	if out := os.Getenv("STORE_ACCESS_INVENTORY_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Log("\n" + b.String())
}

// serverCallGraph maps each package-level function or method of package
// server to the package functions its body references (a call, a method
// value or a function value, closures included). Calls through an interface
// are not resolved to an implementation.
func serverCallGraph(t *testing.T) (refs map[*types.Func]map[*types.Func]bool, site map[*types.Func]string) {
	t.Helper()
	ts := loadTypedServer(t)
	refs = map[*types.Func]map[*types.Func]bool{}
	site = map[*types.Func]string{}
	for _, f := range ts.files {
		file := filepath.Base(ts.fset.Position(f.Pos()).Filename)
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			self, _ := ts.info.Defs[fd.Name].(*types.Func)
			if self == nil {
				continue
			}
			site[self] = file + ":" + fd.Name.Name
			out := map[*types.Func]bool{}
			ast.Inspect(fd, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				if fn, ok := ts.info.Uses[id].(*types.Func); ok && fn.Pkg() == ts.pkg {
					out[fn.Origin()] = true
				}
				return true
			})
			refs[self] = out
		}
	}
	return refs, site
}

// TestStoreAccessReachers prints, for every function holding a store read
// (TestStoreAccessInventory), the entry functions that reach it: the route
// table (routes), the runner message dispatch, or a function nothing in the
// package references (an exported entry or a goroutine root).
func TestStoreAccessReachers(t *testing.T) {
	out := os.Getenv("STORE_ACCESS_REACHERS_OUT")
	if out == "" {
		t.Skip("set STORE_ACCESS_REACHERS_OUT=<file> to print the reachers")
	}
	refs, site := serverCallGraph(t)
	callers := map[*types.Func][]*types.Func{}
	referenced := map[*types.Func]bool{}
	for from, tos := range refs {
		for to := range tos {
			if to != from {
				callers[to] = append(callers[to], from)
				referenced[to] = true
			}
		}
	}
	bySite := map[string]*types.Func{}
	for fn, s := range site {
		bySite[s] = fn
	}
	entry := func(fn *types.Func) bool {
		s := site[fn]
		return !referenced[fn] || strings.HasSuffix(s, ":routes") || s == "runner_handler.go:Handle"
	}
	reachers := func(start *types.Func) []string {
		seen := map[*types.Func]bool{start: true}
		queue := []*types.Func{start}
		roots := map[string]bool{}
		for len(queue) > 0 {
			fn := queue[0]
			queue = queue[1:]
			if entry(fn) {
				roots[site[fn]] = true
				if fn != start {
					continue
				}
			}
			for _, c := range callers[fn] {
				if !seen[c] {
					seen[c] = true
					queue = append(queue, c)
				}
			}
		}
		var list []string
		for r := range roots {
			list = append(list, r)
		}
		sort.Strings(list)
		return list
	}
	in, err := os.ReadFile(os.Getenv("STORE_ACCESS_SITES"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	done := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(in)), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || done[s] {
			continue
		}
		done[s] = true
		fn, ok := bySite[s]
		if !ok {
			fmt.Fprintf(&b, "%s\t?\n", s)
			continue
		}
		fmt.Fprintf(&b, "%s\t%s\n", s, strings.Join(reachers(fn), " "))
	}
	if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}
