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

// g2Problems is G2's verdict on refs against raw (gate.RawStoreAccess): an
// access from a function not listed for that member, and a listed entry
// with no access.
func g2Problems(refs []storeRef, raw map[string][]string) []string {
	allowed := map[string]map[string]bool{}
	for m, sites := range raw {
		allowed[m] = map[string]bool{}
		for _, s := range sites {
			allowed[m][s] = true
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range refs {
		seen[r.Member+" "+r.Site] = true
		if !allowed[r.Member][r.Site] {
			out = append(out, "raw store access "+r.Member+" from "+r.Site+": not listed in server/gate/storeaccess.go. "+
				"A request path reads through an accessor that takes a gate value (server/read_access.go); listing it "+
				"widens what the server may read unchecked, and that change is shown when it lands")
		}
	}
	var stale []string
	for m, sites := range raw {
		for _, s := range sites {
			if !seen[m+" "+s] {
				stale = append(stale, s+" is listed for "+m+" in server/gate/storeaccess.go but no longer uses it: remove the entry")
			}
		}
	}
	sort.Strings(out)
	sort.Strings(stale)
	return append(out, stale...)
}

// G2: a guarded store is read raw only from the functions listed for that
// read in server/gate/storeaccess.go.
func TestRawStoreAccessOnlyFromListedFunctions(t *testing.T) {
	for _, p := range g2Problems(rawStoreRefs(t), gate.RawStoreAccess) {
		t.Error(p)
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

// G2: a helper that reads a row for a raw id is called only from the
// functions listed for it (gate.ReadHelperCallers).
func TestReadHelpersOnlyFromListedCallers(t *testing.T) {
	refs, site := serverCallGraph(t)
	bySite := map[string]*types.Func{}
	for fn, s := range site {
		bySite[s] = fn
	}
	for helper, callers := range gate.ReadHelperCallers {
		target, ok := bySite[helper]
		if !ok {
			t.Errorf("%s is listed in ReadHelperCallers but no such function exists: remove it", helper)
			continue
		}
		got := map[string]bool{}
		for from, tos := range refs {
			if from != target && tos[target] {
				got[site[from]] = true
			}
		}
		allowed := map[string]bool{}
		for _, c := range callers {
			allowed[c] = true
			if !got[c] {
				t.Errorf("%s is listed as a caller of %s but no longer calls it: remove the entry", c, helper)
			}
		}
		var extra []string
		for c := range got {
			if !allowed[c] {
				extra = append(extra, c)
			}
		}
		sort.Strings(extra)
		for _, c := range extra {
			t.Errorf("%s calls %s, which reads a row for any id it is handed, and is not listed in gate.ReadHelperCallers", c, helper)
		}
	}
}

// A site key is "file.go:Name" with no receiver, so two methods of one name
// in one file share it, and an entry for one would admit the other. Every
// site the gate's lists name must be one function.
func TestListedSitesAreUnambiguous(t *testing.T) {
	_, site := serverCallGraph(t)
	count := map[string]int{}
	for _, s := range site {
		count[s]++
	}
	// The check can see a collision: this one exists (RecordStore.Read and
	// countingReader.Read) and is named by no list.
	if count["recordstore.go:Read"] < 2 {
		t.Fatalf("recordstore.go:Read resolves to %d functions; the collision check cannot see collisions", count["recordstore.go:Read"])
	}
	check := func(list, s string) {
		if count[s] > 1 {
			t.Errorf("%s names %s, which is %d functions: rename one of them so the entry names one", list, s, count[s])
		}
	}
	for _, sites := range gate.RawStoreAccess {
		for _, s := range sites {
			check("RawStoreAccess", s)
		}
	}
	for helper, callers := range gate.ReadHelperCallers {
		check("ReadHelperCallers", helper)
		for _, c := range callers {
			check("ReadHelperCallers", c)
		}
	}
}
