package server

import (
	"go/token"
	"go/types"
	"sort"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/server/gate"
)

const modulePath = "github.com/on-keyday/agent-harness/"

// p3Pending holds the request paths authz gate P3 has not yet moved behind
// an accessor (P3 plan, Tasks 3-5). Each may still read raw; the entry goes
// when its function does, and Task 5 leaves the map empty.
var p3Pending = map[string]bool{
	"server.go:New": true,
}

// rawStoreRefs are the references G2 restricts: a raw read of a guarded type
// (gate.RawStoreAccess) or an unexported member of one, from outside the
// type's own methods. Effects (gate.StoreEffects) and exported fields (the
// store's hooks) are not G2's.
func rawStoreRefs(t *testing.T) []storeRef {
	t.Helper()
	var full []string
	for _, n := range gate.StoreTypes {
		full = append(full, modulePath+n)
	}
	effects := map[string]bool{}
	for _, e := range gate.StoreEffects {
		effects[e] = true
	}
	methods := guardedMethods(t)
	var out []storeRef
	for _, r := range storeRefs(t, full...) {
		_, member, _ := strings.Cut(r.Member, ".")
		if effects[r.Member] {
			continue
		}
		if _, listed := gate.RawStoreAccess[r.Member]; !listed && token.IsExported(member) {
			if !methods[r.Member] {
				continue // an exported field: a hook, not the store's state
			}
		}
		out = append(out, r)
	}
	return out
}

// guardedMethods is every method of every guarded type, as "Type.Method".
func guardedMethods(t *testing.T) map[string]bool {
	t.Helper()
	ts := loadTypedServer(t)
	pkgs := map[string]*types.Package{ts.pkg.Path(): ts.pkg}
	for _, p := range ts.pkg.Imports() {
		pkgs[p.Path()] = p
	}
	out := map[string]bool{}
	for _, n := range gate.StoreTypes {
		pkgName, typeName, _ := strings.Cut(n, ".")
		p := pkgs[modulePath+pkgName]
		if p == nil {
			t.Fatalf("guarded type %s: package not loaded", n)
		}
		obj, ok := p.Scope().Lookup(typeName).(*types.TypeName)
		if !ok {
			t.Fatalf("guarded type %s not found", n)
		}
		ms := types.NewMethodSet(types.NewPointer(obj.Type()))
		for i := 0; i < ms.Len(); i++ {
			out[typeName+"."+ms.At(i).Obj().Name()] = true
		}
	}
	return out
}

// G2: a guarded store is read raw only from the functions listed for that
// read in server/gate/storeaccess.go.
func TestRawStoreAccessOnlyFromListedFunctions(t *testing.T) {
	allowed := map[string]map[string]bool{}
	for m, sites := range gate.RawStoreAccess {
		allowed[m] = map[string]bool{}
		for _, s := range sites {
			allowed[m][s] = true
		}
	}
	seen := map[string]bool{}
	pendingSeen := map[string]bool{}
	var bad []string
	for _, r := range rawStoreRefs(t) {
		seen[r.Member+" "+r.Site] = true
		switch {
		case allowed[r.Member][r.Site]:
		case p3Pending[r.Site]:
			pendingSeen[r.Site] = true
		default:
			bad = append(bad, r.Member+" from "+r.Site)
		}
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Errorf("raw store access %s: not listed in server/gate/storeaccess.go. A request path reads through an "+
			"accessor that takes a gate value (server/read_access.go); listing it widens what the server may read unchecked, "+
			"and that change is shown when it lands", b)
	}
	for m, sites := range gate.RawStoreAccess {
		for _, s := range sites {
			if !seen[m+" "+s] {
				t.Errorf("%s is listed for %s in server/gate/storeaccess.go but no longer uses it: remove the entry", s, m)
			}
		}
	}
	for s := range p3Pending {
		if !pendingSeen[s] {
			t.Errorf("%s is in p3Pending but reads no store raw any more: remove it", s)
		}
	}
}

// G2: every method of a guarded type is classified, so a method added later
// is a decision, not a default.
func TestEveryGuardedMethodIsClassified(t *testing.T) {
	effects := map[string]bool{}
	for _, e := range gate.StoreEffects {
		if effects[e] {
			t.Errorf("%s is listed twice in StoreEffects", e)
		}
		effects[e] = true
	}
	methods := guardedMethods(t)
	for m := range methods {
		_, raw := gate.RawStoreAccess[m]
		_, member, _ := strings.Cut(m, ".")
		switch {
		case raw && effects[m]:
			t.Errorf("%s is both a raw read and an effect", m)
		case !raw && !effects[m] && token.IsExported(member):
			t.Errorf("%s is in neither RawStoreAccess nor StoreEffects (server/gate/storeaccess.go)", m)
		}
	}
	for m := range gate.RawStoreAccess {
		if _, member, _ := strings.Cut(m, "."); token.IsExported(member) && !methods[m] {
			t.Errorf("RawStoreAccess names %s, which is no method of a guarded type", m)
		}
	}
	for m := range effects {
		if !methods[m] {
			t.Errorf("StoreEffects names %s, which is no method of a guarded type", m)
		}
	}
}
