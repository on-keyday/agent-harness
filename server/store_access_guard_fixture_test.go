package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// G2's negative controls (spec §8 V2): every way a handler might reach a
// guarded store is caught by the scan, an unrelated type's same-named method
// is not, and the verdict fails on an unlisted access and on a stale entry.

// fixtureRefs type-checks src as package server against the server's own
// dependencies and scans it for TaskStore and agentboard.Board.
func fixtureRefs(t *testing.T, src string) []storeRef {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fixture.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := typeCheck(fset, []*ast.File{f}, loadTypedServer(t).lookup)
	if err != nil {
		t.Fatalf("type-check fixture: %v", err)
	}
	return refsIn(ts, modulePath+"server.TaskStore", modulePath+"agentboard.Board")
}

const g2Fixture = `package server

import ab "github.com/on-keyday/agent-harness/agentboard"

type TaskStore struct{ tasks map[string]int }

func (s *TaskStore) Get(id string) (int, bool) { v, ok := s.tasks[id]; return v, ok }
func (s *TaskStore) count() int                { return len(s.tasks) }

type unrelated struct{}

func (unrelated) Get(id string) (int, bool) { return 0, false }

type getter interface{ Get(string) (int, bool) }

type wrap struct{ *TaskStore }

type box struct{ g getter }

type handler struct {
	Tasks *TaskStore
	Board *ab.Board
}

func readVia[S getter](s S) { s.Get("x") }

func (h *handler) direct()       { h.Tasks.Get("x") }
func (h *handler) localAlias()   { store := h.Tasks; store.Get("x") }
func (h *handler) methodValue()  { get := h.Tasks.Get; get("x") }
func (h *handler) methodExpr()   { (*TaskStore).Get(h.Tasks, "x") }
func (h *handler) field()        { _ = h.Tasks.tasks }
func (h *handler) embedded()     { e := struct{ *TaskStore }{h.Tasks}; e.Get("x") }
func (h *handler) embeddedField() { _ = wrap{h.Tasks}.tasks }
func (h *handler) closure()      { func() { h.Tasks.Get("x") }() }
func (h *handler) aliasImport()  { h.Board.ListTopics() }
func (h *handler) viaInterface() { var g getter = h.Tasks; g.Get("x") }
func (h *handler) viaArgument()  { take(h.Tasks) }
func (h *handler) viaGeneric()   { readVia(h.Tasks) }
func (h *handler) other()        { var u unrelated; u.Get("x") }
func (h *handler) viaSlice()      { _ = []any{h.Tasks} }
func (h *handler) viaArray()      { _ = [1]getter{h.Tasks} }
func (h *handler) viaMap()        { _ = map[string]any{"s": h.Tasks} }
func (h *handler) viaBox()        { _ = box{h.Tasks} }
func (h *handler) viaChan(c chan getter) { c <- h.Tasks }

func take(g getter) { g.Get("x") }
`

func TestStoreAccessScanCatchesEveryReach(t *testing.T) {
	got := map[string]bool{}
	for _, r := range fixtureRefs(t, g2Fixture) {
		got[r.Member+" "+r.Site] = true
	}
	want := []string{
		"TaskStore.Get fixture.go:direct",
		"TaskStore.Get fixture.go:localAlias",
		"TaskStore.Get fixture.go:methodValue",
		"TaskStore.Get fixture.go:methodExpr",
		"TaskStore.tasks fixture.go:field",
		"TaskStore.Get fixture.go:embedded",
		"TaskStore.tasks fixture.go:embeddedField",
		"TaskStore.Get fixture.go:closure",
		"Board.ListTopics fixture.go:aliasImport",
		"TaskStore.(interface) fixture.go:viaInterface",
		"TaskStore.(interface) fixture.go:viaArgument",
		"TaskStore.(interface) fixture.go:viaGeneric",
		"TaskStore.(interface) fixture.go:viaSlice",
		"TaskStore.(interface) fixture.go:viaArray",
		"TaskStore.(interface) fixture.go:viaMap",
		"TaskStore.(interface) fixture.go:viaBox",
		"TaskStore.(interface) fixture.go:viaChan",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("the scan misses %s", w)
		}
	}
	for ref := range got {
		if strings.HasSuffix(ref, ":other") || strings.HasSuffix(ref, ":count") {
			t.Errorf("the scan reports %s: an unrelated type's Get, or the store's own method", ref)
		}
	}
}

func TestG2VerdictFailsOnUnlistedAndStale(t *testing.T) {
	refs := []storeRef{{Member: "TaskStore.Get", Site: "x.go:handler"}, {Member: "TaskStore.Get", Site: "x.go:internal"}}
	problems := g2Problems(refs, map[string][]string{"TaskStore.Get": {"x.go:internal", "x.go:gone"}})
	sort.Strings(problems)
	var kinds []string
	for _, p := range problems {
		switch {
		case strings.Contains(p, "from x.go:handler: not listed"):
			kinds = append(kinds, "unlisted")
		case strings.HasPrefix(p, "x.go:gone is listed"):
			kinds = append(kinds, "stale")
		default:
			t.Errorf("unexpected problem %q", p)
		}
	}
	sort.Strings(kinds)
	if !reflect.DeepEqual(kinds, []string{"stale", "unlisted"}) {
		t.Errorf("verdict = %q, want one unlisted access and one stale entry", problems)
	}
	if p := g2Problems(refs[1:], map[string][]string{"TaskStore.Get": {"x.go:internal"}}); len(p) != 0 {
		t.Errorf("a listed access is refused: %q", p)
	}
}
