package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/server/gate"
)

// gateCallSites is every call to gate.<one of names> in the server's non-test
// sources, as "file.go:Func" of the top-level function it sits in (a closure
// counts as its enclosing function).
func gateCallSites(t *testing.T, names ...string) map[string]bool {
	t.Helper()
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	sites := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "gate" && want[sel.Sel.Name] {
					sites[name+":"+fd.Name.Name] = true
				}
				return true
			})
		}
	}
	return sites
}

// checkCallers fails for a site not in listed and for a listed entry with no
// site (a stale entry would let the next caller in for free).
func checkCallers(t *testing.T, what string, sites map[string]bool, listed []string) {
	t.Helper()
	allowed := map[string]bool{}
	for _, l := range listed {
		allowed[l] = true
		if !sites[l] {
			t.Errorf("%s: %s is listed in server/gate/callers.go but no longer calls it: remove the entry", what, l)
		}
	}
	var extra []string
	for s := range sites {
		if !allowed[s] {
			extra = append(extra, s)
		}
	}
	sort.Strings(extra)
	for _, s := range extra {
		t.Errorf("%s: %s calls it but is not listed in server/gate/callers.go. "+
			"Listing it widens what the gate lets the server do, and that change is shown when it lands", what, s)
	}
}

// G3: only the handshake records who a connection is.
func TestIdentityConstructorsOnlyInHandshake(t *testing.T) {
	checkCallers(t, "identity constructor", gateCallSites(t, "OperatorIdentity", "TaskIdentity"), gate.IdentityCallers)
}

// G3: a principal outside a request comes only from the listed paths; a
// request's comes from the router.
func TestResolveOnlyFromListedPaths(t *testing.T) {
	checkCallers(t, "gate.Resolve", gateCallSites(t, "Resolve"), gate.ResolveCallers)
}
