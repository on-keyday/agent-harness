package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// gateCallSites is every reference to gate.<one of names> in the server's
// non-test sources -- a call, or the function taken as a value, under whatever
// name the file imports the package as -- as "file.go:Func" of the top-level
// function it sits in (a closure counts as its enclosing function). A
// reference outside any function (a package-level var) is "file.go:package-level".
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
		local := ""
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == "github.com/on-keyday/agent-harness/server/gate" {
				local = "gate"
				if imp.Name != nil {
					local = imp.Name.Name
				}
				if local == "." || local == "_" {
					t.Fatalf("%s imports server/gate as %q: the guards cannot see its calls", name, local)
				}
			}
		}
		if local == "" {
			continue
		}
		for _, d := range f.Decls {
			where := name + ":package-level"
			if fd, ok := d.(*ast.FuncDecl); ok {
				where = name + ":" + fd.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == local && want[sel.Sel.Name] {
					sites[where] = true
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
	checkCallers(t, "identity constructor", gateCallSites(t, "OperatorIdentity", "TaskIdentity", "RunnerIdentity"), gate.IdentityCallers)
}

// G3: a principal outside a request comes only from the listed paths; a
// request's comes from the router.
func TestResolveOnlyFromListedPaths(t *testing.T) {
	checkCallers(t, "gate.Resolve", gateCallSites(t, "Resolve"), gate.ResolveCallers)
}

// G4: an internal permit -- an effect's authority without a request -- is
// minted only by the server paths listed for it; TestPermit by none.
func TestInternalPermitConstructorsOnlyFromListedCallers(t *testing.T) {
	keys := make([]string, 0, len(gate.InternalPermitCallers))
	for k := range gate.InternalPermitCallers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		checkCallers(t, "gate."+k, gateCallSites(t, k), gate.InternalPermitCallers[k])
	}
}

// G5: a clause a route defers to its handler has a marker, so the effect it
// guards can take a permit for it.
func TestEveryDeferredClauseHasAMarker(t *testing.T) {
	h := &TaskHandler{}
	for kind, rt := range h.routes() {
		for _, id := range rt.Deferred {
			if !gate.HasClauseMarker(id) {
				t.Errorf("%s defers clause %d, which has no marker in server/gate/permit.go", kind, id)
			}
		}
	}
}

// The router is served only from Handle, with the identity of the connection
// the request arrived on: Serve accepts any Identity, so another caller could
// replay one connection's identity for another's request (P1 review minor,
// placed with P2b).
func TestRouterServedOnlyFromHandle(t *testing.T) {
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
			if !ok {
				continue
			}
			ast.Inspect(fd, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Serve" {
					return true
				}
				if call, ok := sel.X.(*ast.CallExpr); ok {
					if inner, ok := call.Fun.(*ast.SelectorExpr); ok && inner.Sel.Name == "gateRouter" {
						sites[name+":"+fd.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	checkCallers(t, "gateRouter().Serve", sites, gate.ServeCallers)
	checkCallers(t, "router().Serve", routerServeSites(t, "router"), gate.RunnerServeCallers)
}

// routerServeSites lists the functions that call <inner>().Serve.
func routerServeSites(t *testing.T, inner string) map[string]bool {
	t.Helper()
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
			if !ok {
				continue
			}
			ast.Inspect(fd, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Serve" {
					return true
				}
				if call, ok := sel.X.(*ast.CallExpr); ok {
					if f, ok := call.Fun.(*ast.SelectorExpr); ok && f.Sel.Name == inner {
						sites[name+":"+fd.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	return sites
}

// G5: every runner message kind the protocol names has a route, so a kind
// added to the schema is a decision about what it names, not a default.
func TestEveryRunnerMessageTypeHasARoute(t *testing.T) {
	routed := map[protocol.RunnerMessageType]bool{}
	for _, k := range (&RunnerHandler{}).router().Kinds() {
		routed[k] = true
	}
	n := 0
	for i := 0; i < 256; i++ {
		k := protocol.RunnerMessageType(i)
		if strings.HasPrefix(k.String(), "RunnerMessageType(") {
			continue
		}
		n++
		if !routed[k] {
			t.Errorf("runner message kind %v has no route", k)
		}
	}
	if n == 0 {
		t.Fatal("no runner message kind found: the scan is broken")
	}
}
