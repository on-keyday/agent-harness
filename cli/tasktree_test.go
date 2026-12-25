package cli

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// mkTask builds a TaskInfo with the two fields the tree cares about plus a
// creation time for sibling ordering. id/parent are single bytes so the tests
// read as a shape, not as hex noise.
func mkTask(id, parent byte, createdAt uint64) protocol.TaskInfo {
	var t protocol.TaskInfo
	t.Id.Id[0] = id
	t.CreatorTaskId.Id[0] = parent // 0 = operator-created root
	t.CreatedAt = createdAt
	return t
}

// shape renders the tree as "depth:id" lines so a test asserts ORDER and DEPTH
// together — the two things a reader of the tree actually consumes.
func shape(rows []TaskTreeRow) string {
	var b strings.Builder
	for _, r := range rows {
		b.WriteByte(byte('0' + r.Depth))
		b.WriteByte(':')
		b.WriteByte(r.Task.Id.Id[0])
		if r.Orphan {
			b.WriteString("(orphan)")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestBuildTaskTree_NestsChildrenUnderTheirCreator(t *testing.T) {
	// 'a' is operator-created; 'b' and 'c' are its children; 'd' is b's child.
	got := shape(BuildTaskTree([]protocol.TaskInfo{
		mkTask('d', 'b', 40),
		mkTask('b', 'a', 20),
		mkTask('a', 0, 10),
		mkTask('c', 'a', 30),
	}))
	want := "0:a\n1:b\n2:d\n1:c\n"
	if got != want {
		t.Errorf("tree shape:\ngot:\n%swant:\n%s", got, want)
	}
}

func TestBuildTaskTree_SiblingsOrderByCreationThenID(t *testing.T) {
	got := shape(BuildTaskTree([]protocol.TaskInfo{
		mkTask('z', 'a', 20),
		mkTask('a', 0, 10),
		mkTask('y', 'a', 20), // same instant as z: id breaks the tie
		mkTask('m', 'a', 15),
	}))
	want := "0:a\n1:m\n1:y\n1:z\n"
	if got != want {
		t.Errorf("sibling order:\ngot:\n%swant:\n%s", got, want)
	}
}

func TestBuildTaskTree_OrphanSurfacesAtRoot(t *testing.T) {
	// 'b' names a parent that is not in the visible set (pruned, or out of
	// scope). Hiding it would make a task disappear from a listing that is
	// supposed to show everything the caller can see.
	rows := BuildTaskTree([]protocol.TaskInfo{
		mkTask('b', 'x', 20),
		mkTask('a', 0, 10),
	})
	if got, want := shape(rows), "0:a\n0:b(orphan)\n"; got != want {
		t.Errorf("orphan handling:\ngot:\n%swant:\n%s", got, want)
	}
}

func TestBuildTaskTree_IsLastDrivesTheConnectors(t *testing.T) {
	// IsLast[d] answers "is this row the last child at depth d", which is what
	// decides └─ vs ├─ and whether an ancestor column keeps drawing │.
	rows := BuildTaskTree([]protocol.TaskInfo{
		mkTask('a', 0, 10),
		mkTask('b', 'a', 20),
		mkTask('d', 'b', 30),
		mkTask('c', 'a', 40),
	})
	byID := map[byte][]bool{}
	for _, r := range rows {
		byID[r.Task.Id.Id[0]] = r.IsLast
	}
	// b is a's first of two children; d is b's only child; c is a's last.
	for _, tc := range []struct {
		id   byte
		want []bool
	}{
		{'a', []bool{}},
		{'b', []bool{false}},
		{'d', []bool{false, true}},
		{'c', []bool{true}},
	} {
		got := byID[tc.id]
		if len(got) != len(tc.want) {
			t.Errorf("%c: IsLast = %v, want %v", tc.id, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%c: IsLast = %v, want %v", tc.id, got, tc.want)
				break
			}
		}
	}
}

func TestBuildTaskTree_EveryTaskAppearsExactlyOnce(t *testing.T) {
	// The property a listing must not break: a tree view is a re-ORDERING, not
	// a filter. Includes a defensive cycle (a<-b, b<-a), which the server
	// refuses with SetParentStatus.would_cycle but a broken WAL replay could
	// still hand us — it must not hang or drop rows.
	in := []protocol.TaskInfo{
		mkTask('a', 'b', 10),
		mkTask('b', 'a', 20),
		mkTask('c', 0, 30),
	}
	rows := BuildTaskTree(in)
	if len(rows) != len(in) {
		t.Fatalf("got %d rows for %d tasks: %s", len(rows), len(in), shape(rows))
	}
	seen := map[byte]int{}
	for _, r := range rows {
		seen[r.Task.Id.Id[0]]++
	}
	for _, id := range []byte{'a', 'b', 'c'} {
		if seen[id] != 1 {
			t.Errorf("task %c appears %d times, want exactly 1: %s", id, seen[id], shape(rows))
		}
	}
}

func TestBuildTaskTree_EmptyInput(t *testing.T) {
	if rows := BuildTaskTree(nil); len(rows) != 0 {
		t.Errorf("nil input produced %d rows", len(rows))
	}
}

// hexOf renders the id mkTask built, so a test can name an anchor the way
// every caller does: a full 32-char task-id hex.
func hexOf(id byte) string {
	var t protocol.TaskID
	t.Id[0] = id
	return hex.EncodeToString(t.Id[:])
}

// ids renders a task slice as its single-byte ids, matching shape()'s idiom.
func ids(ts []protocol.TaskInfo) string {
	var b strings.Builder
	for _, t := range ts {
		b.WriteByte(t.Id.Id[0])
	}
	return b.String()
}

func TestTaskSubtree_AnchorPlusEveryDescendant(t *testing.T) {
	// a ├─ b ─ d
	//   └─ c        and an unrelated root e.
	in := []protocol.TaskInfo{
		mkTask('a', 0, 10),
		mkTask('b', 'a', 20),
		mkTask('d', 'b', 30),
		mkTask('c', 'a', 40),
		mkTask('e', 0, 50),
	}
	if got, want := ids(TaskSubtree(in, hexOf('a'))), "abdc"; got != want {
		t.Errorf("subtree of a = %q, want %q", got, want)
	}
	// From b: itself and d only — a's other branch and the unrelated root are
	// not below it.
	if got, want := ids(TaskSubtree(in, hexOf('b'))), "bd"; got != want {
		t.Errorf("subtree of b = %q, want %q", got, want)
	}
}

func TestTaskSubtree_LeafIsJustItself(t *testing.T) {
	in := []protocol.TaskInfo{
		mkTask('a', 0, 10),
		mkTask('b', 'a', 20),
	}
	if got, want := ids(TaskSubtree(in, hexOf('b'))), "b"; got != want {
		t.Errorf("subtree of leaf b = %q, want %q", got, want)
	}
}

func TestTaskSubtree_UnknownAnchorIsEmpty(t *testing.T) {
	// Empty, not "everything": a caller that mistyped an id must see nothing
	// happen and be told, never get the unfiltered set back.
	in := []protocol.TaskInfo{mkTask('a', 0, 10)}
	if got := TaskSubtree(in, hexOf('z')); len(got) != 0 {
		t.Errorf("unknown anchor returned %q, want empty", ids(got))
	}
	if got := TaskSubtree(in, ""); len(got) != 0 {
		t.Errorf("empty anchor returned %q, want empty", ids(got))
	}
	if got := TaskSubtree(nil, hexOf('a')); len(got) != 0 {
		t.Errorf("nil input returned %q, want empty", ids(got))
	}
}

func TestTaskSubtree_OrphanAnchorKeepsItsDescendants(t *testing.T) {
	// b's creator is not in the visible set, so BuildTaskTree re-roots it as an
	// orphan. Its own children are still its children — anchoring on a task
	// whose parent is out of scope must not come back empty-handed.
	in := []protocol.TaskInfo{
		mkTask('a', 0, 10),
		mkTask('b', 'x', 20), // creator 'x' not present
		mkTask('c', 'b', 30),
	}
	if got, want := ids(TaskSubtree(in, hexOf('b'))), "bc"; got != want {
		t.Errorf("subtree of orphan b = %q, want %q", got, want)
	}
}

func TestTaskSubtree_CycleMemberTerminates(t *testing.T) {
	// a<-b, b<-a: the server refuses to build this (would_cycle) but a broken
	// WAL replay could. BuildTaskTree parks cycle members at the end as depth-0
	// rows, so a subtree query must return the anchor alone rather than hang or
	// swallow the row after it.
	in := []protocol.TaskInfo{
		mkTask('a', 'b', 10),
		mkTask('b', 'a', 20),
		mkTask('c', 0, 30),
	}
	if got, want := ids(TaskSubtree(in, hexOf('a'))), "a"; got != want {
		t.Errorf("subtree of cycle member a = %q, want %q", got, want)
	}
}

func TestTaskSubtree_AnchorHexIsCaseAndSpaceInsensitive(t *testing.T) {
	// Ids reach this from a WebUI command line and a pasted id as readily as
	// from a table row, so normalise the way ParseScope does.
	in := []protocol.TaskInfo{
		mkTask('a', 0, 10),
		mkTask('b', 'a', 20),
	}
	if got, want := ids(TaskSubtree(in, "  "+strings.ToUpper(hexOf('a'))+" ")), "ab"; got != want {
		t.Errorf("subtree of padded upper-case anchor = %q, want %q", got, want)
	}
}

// withScope attaches a TaskScope to a task built by mkTask, so the
// scope-target tests read as "this task may point at …".
func withScope(t protocol.TaskInfo, base protocol.ScopeBase, ids ...byte) protocol.TaskInfo {
	t.Scope = protocol.TaskScope{Base: base}
	for _, id := range ids {
		var tid protocol.TaskID
		tid.Id[0] = id
		t.Scope.Ids = append(t.Scope.Ids, tid)
	}
	t.Scope.IdsLen = uint16(len(t.Scope.Ids))
	return t
}

func TestTaskScopeIDs_NamedTasksOnly(t *testing.T) {
	// b names e explicitly: e is nobody's descendant here, which is exactly
	// why a scope had to name it. d IS b's child and is NOT returned — the
	// creator tree already covers that half.
	in := []protocol.TaskInfo{
		mkTask('a', 0, 10),
		withScope(mkTask('b', 'a', 20), protocol.ScopeBase_Subtree, 'e'),
		mkTask('d', 'b', 30),
		mkTask('e', 0, 40),
	}
	if got, want := ids(TaskScopeIDs(in, hexOf('b'))), "e"; got != want {
		t.Errorf("scope ids = %q, want %q", got, want)
	}
	// A task that names nobody has no named tasks, whatever its base.
	if got := TaskScopeIDs(in, hexOf('a')); len(got) != 0 {
		t.Errorf("scope ids of a = %q, want empty", ids(got))
	}
}

func TestTaskScopeIDs_UnknownTaskIsEmpty(t *testing.T) {
	in := []protocol.TaskInfo{mkTask('a', 0, 10)}
	if got := TaskScopeIDs(in, hexOf('z')); len(got) != 0 {
		t.Errorf("unknown task returned %q, want empty", ids(got))
	}
}

func TestTaskScopeIDs_NamedIdOutsideTheVisibleSetIsSkipped(t *testing.T) {
	// A scope can name a task this operator cannot see (pruned, or granted
	// before it ended). There is nothing to tile for it, and inventing a row
	// would claim a session exists.
	in := []protocol.TaskInfo{
		withScope(mkTask('a', 0, 10), protocol.ScopeBase_None, 'q'),
	}
	if got := TaskScopeIDs(in, hexOf('a')); len(got) != 0 {
		t.Errorf("targets = %q, want empty", ids(got))
	}
}

func TestGridSet_ModesAndLabels(t *testing.T) {
	in := []protocol.TaskInfo{
		mkTask('a', 0, 10),
		withScope(mkTask('b', 'a', 20), protocol.ScopeBase_Subtree, 'e'),
		mkTask('d', 'b', 30),
		mkTask('e', 0, 40),
	}
	for _, tc := range []struct {
		name      string
		mode      GridScopeMode
		anchor    string
		idList    []string
		wantIDs   string
		wantLabel string
	}{
		{"all", GridAll, "", nil, "abde", "all"},
		// a names nobody, so its set is the plain subtree and the label says so.
		{"subtree", GridSubtree, hexOf('a'), nil, "abd", hexOf('a')[:8] + "+desc"},
		{"descendants", GridDescendants, hexOf('a'), nil, "bd", hexOf('a')[:8] + "/desc-only"},
		// b names e, which is nobody's descendant: the subtree half misses it
		// entirely, and the label announces that the set grew by one.
		{"subtree with granted peers", GridSubtree, hexOf('b'), nil, "bde", hexOf('b')[:8] + "+desc+ids×1"},
		{"descendants with granted peers", GridDescendants, hexOf('b'), nil, "de", hexOf('b')[:8] + "/desc-only+ids×1"},
		{"ids", GridIds, "", []string{hexOf('e'), hexOf('b')}, "eb", "ids×2"},
	} {
		got, label, err := GridSet(in, tc.mode, tc.anchor, tc.idList)
		if err != nil {
			t.Errorf("%s: GridSet: %v", tc.name, err)
			continue
		}
		if ids(got) != tc.wantIDs {
			t.Errorf("%s: ids = %q, want %q", tc.name, ids(got), tc.wantIDs)
		}
		if label != tc.wantLabel {
			t.Errorf("%s: label = %q, want %q", tc.name, label, tc.wantLabel)
		}
	}
}

func TestGridSet_IdsModeKeepsTheOrderAsked(t *testing.T) {
	// The caller named them in an order; a grid is a layout, so honour it
	// rather than re-sorting into tree order behind their back.
	in := []protocol.TaskInfo{mkTask('a', 0, 10), mkTask('b', 0, 20), mkTask('c', 0, 30)}
	got, _, err := GridSet(in, GridIds, "", []string{hexOf('c'), hexOf('a')})
	if err != nil {
		t.Fatalf("GridSet: %v", err)
	}
	if want := "ca"; ids(got) != want {
		t.Errorf("ids = %q, want %q", ids(got), want)
	}
}

func TestGridSet_RejectsWhatItCannotAnswer(t *testing.T) {
	in := []protocol.TaskInfo{mkTask('a', 0, 10)}
	for _, tc := range []struct {
		name   string
		mode   GridScopeMode
		anchor string
		idList []string
	}{
		{"unknown mode", GridScopeMode("sideways"), "", nil},
		{"subtree without an anchor", GridSubtree, "", nil},
		{"descendants without an anchor", GridDescendants, "", nil},
		{"ids with no ids", GridIds, "", nil},
		{"anchor not visible", GridSubtree, hexOf('z'), nil},
		{"named id not visible", GridIds, "", []string{hexOf('z')}},
	} {
		if _, _, err := GridSet(in, tc.mode, tc.anchor, tc.idList); err == nil {
			t.Errorf("%s: want an error, got none", tc.name)
		}
	}
}

func TestGridSet_DescendantsOfALeafIsEmptyNotAnError(t *testing.T) {
	// "I am watching this one myself, grid the rest" against a task with no
	// children: an empty set is the honest answer, and the caller reports it.
	// An error here would read as "you typed something wrong".
	in := []protocol.TaskInfo{mkTask('a', 0, 10)}
	got, label, err := GridSet(in, GridDescendants, hexOf('a'), nil)
	if err != nil {
		t.Fatalf("GridSet: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("ids = %q, want empty", ids(got))
	}
	if want := hexOf('a')[:8] + "/desc-only"; label != want {
		t.Errorf("label = %q, want %q", label, want)
	}
}

func TestTreePrefix_DrawsAncestorGutters(t *testing.T) {
	// A row two levels deep whose grandparent still has siblings below it keeps
	// a │ in the outer column; one whose grandparent was the last child leaves
	// that column blank. Getting this wrong is what makes a text tree look
	// like it forked somewhere it did not.
	for _, tc := range []struct {
		name   string
		isLast []bool
		want   string
	}{
		{"root", nil, ""},
		{"first of several", []bool{false}, "├─ "},
		{"last child", []bool{true}, "└─ "},
		{"deep, ancestor continues", []bool{false, true}, "│  └─ "},
		{"deep, ancestor finished", []bool{true, false}, "   ├─ "},
	} {
		if got := TreePrefix(tc.isLast); got != tc.want {
			t.Errorf("%s: TreePrefix(%v) = %q, want %q", tc.name, tc.isLast, got, tc.want)
		}
	}
}

// grantShape renders grants as "from>to:kind:caps" lines, ids as their single
// byte, so a test asserts which pairs exist and what each carries.
func grantShape(g TaskGrants) string {
	b1 := func(h string) string { raw, _ := hex.DecodeString(h); return string(raw[:1]) }
	var b strings.Builder
	for _, e := range g.Edges {
		b.WriteString(b1(e.From) + ">" + b1(e.To) + ":" + e.Kind.String() + ":" + CapsLabel(e.Caps) + "\n")
	}
	return b.String()
}

func tid(b byte) protocol.TaskID {
	var id protocol.TaskID
	id.Id[0] = b
	return id
}

func idHex(b byte) string { id := tid(b); return hex.EncodeToString(id.Id[:]) }

func TestBuildTaskGrants_KindPerClause(t *testing.T) {
	a := mkTask('a', 0, 10)
	a.Capabilities = protocol.Capability_Cancel | protocol.Capability_ExecView
	a.Scope = protocol.TaskScope{Base: protocol.ScopeBase_Subtree,
		Ids: []protocol.TaskID{tid('b')}, IdsLen: 1,
		VisIds: []protocol.TaskID{tid('d')}, VisIdsLen: 1}
	a.Overrides = []protocol.ScopeOverride{{Caps: protocol.Capability_ExecView,
		Base: protocol.ScopeBase_None, Ids: []protocol.TaskID{tid('c')}, IdsLen: 1}}
	got := grantShape(BuildTaskGrants([]protocol.TaskInfo{
		a, mkTask('b', 0, 20), mkTask('c', 0, 30), mkTask('d', 0, 40)}))
	// b gets the bits no override claims; c only the override's; d is seen.
	want := "a>b:action:cancel\na>c:override:exec_view\na>d:view:none\n"
	if got != want {
		t.Errorf("grants:\ngot:\n%swant:\n%s", got, want)
	}
}

func TestBuildTaskGrants_StrongestClauseWinsAndSelfIsNoEdge(t *testing.T) {
	a := mkTask('a', 0, 10)
	a.Capabilities = protocol.Capability_Cancel
	a.Scope = protocol.TaskScope{Base: protocol.ScopeBase_None,
		Ids: []protocol.TaskID{tid('b'), tid('a')}, IdsLen: 2,
		VisIds: []protocol.TaskID{tid('b')}, VisIdsLen: 1}
	got := grantShape(BuildTaskGrants([]protocol.TaskInfo{a, mkTask('b', 0, 20)}))
	if want := "a>b:action:cancel\n"; got != want {
		t.Errorf("grants:\ngot:\n%swant:\n%s", got, want)
	}
}

// An id clause whose mask holds no bit still discloses the id.
func TestBuildTaskGrants_ZeroBitIDIsView(t *testing.T) {
	a := mkTask('a', 0, 10)
	a.Scope = protocol.TaskScope{Base: protocol.ScopeBase_None,
		Ids: []protocol.TaskID{tid('b')}, IdsLen: 1}
	got := grantShape(BuildTaskGrants([]protocol.TaskInfo{a, mkTask('b', 0, 20)}))
	if want := "a>b:view:none\n"; got != want {
		t.Errorf("grants:\ngot:\n%swant:\n%s", got, want)
	}
}

func TestBuildTaskGrants_GlobalMarksNodeAndSubsumesEdges(t *testing.T) {
	// a: global action, but visibility narrowed to subtree. Neither id adds
	// reach, but both add VISIBILITY: server visibilitySet unions action ids
	// in as well as vis-ids, so both survive as view edges.
	a := mkTask('a', 0, 10)
	a.Capabilities = protocol.Capability_Cancel
	a.Scope = protocol.TaskScope{Base: protocol.ScopeBase_Global,
		VisBase: protocol.ScopeBase_Subtree,
		Ids:     []protocol.TaskID{tid('c')}, IdsLen: 1,
		VisIds: []protocol.TaskID{tid('b')}, VisIdsLen: 1}
	a.Scope.SetVisBasePresent(true)
	// e: scope none, exec_view global — an observer that enumerates nothing.
	e := mkTask('e', 0, 50)
	e.Capabilities = protocol.Capability_ExecView | protocol.Capability_Cancel
	e.Scope = protocol.TaskScope{Base: protocol.ScopeBase_None}
	e.Overrides = []protocol.ScopeOverride{{Caps: protocol.Capability_ExecView, Base: protocol.ScopeBase_Global}}
	// v: visibility global only.
	v := mkTask('v', 0, 60)
	v.Scope = protocol.TaskScope{Base: protocol.ScopeBase_Subtree, VisBase: protocol.ScopeBase_Global,
		VisIds: []protocol.TaskID{tid('b')}, VisIdsLen: 1}
	v.Scope.SetVisBasePresent(true)

	g := BuildTaskGrants([]protocol.TaskInfo{a, mkTask('b', 0, 20), mkTask('c', 0, 30), e, v})
	if got, want := grantShape(g), "a>b:view:none\na>c:view:none\n"; got != want {
		t.Errorf("grants:\ngot:\n%swant:\n%s", got, want)
	}
	for id, want := range map[byte]TaskGlobalGrant{
		'a': {Kind: GrantAction, Caps: protocol.Capability_Cancel},
		'e': {Kind: GrantOverride, Caps: protocol.Capability_ExecView},
		'v': {Kind: GrantView},
	} {
		if got := g.Global[idHex(id)]; got != want {
			t.Errorf("global %c = %+v, want %+v", id, got, want)
		}
	}
	if len(g.Global) != 3 {
		t.Errorf("global marks %d, want 3", len(g.Global))
	}
}

func TestBuildTaskGrants_PrunedTargetIsCountedNotDrawn(t *testing.T) {
	a := mkTask('a', 0, 10)
	a.Scope = protocol.TaskScope{Base: protocol.ScopeBase_Subtree,
		VisIds: []protocol.TaskID{tid('x'), tid('y')}, VisIdsLen: 2}
	g := BuildTaskGrants([]protocol.TaskInfo{a})
	if len(g.Edges) != 0 || g.Offscreen[idHex('a')] != 2 {
		t.Errorf("edges=%v offscreen=%v, want none and 2", g.Edges, g.Offscreen)
	}
}

// The parents filter hides s; x is in no listing. The two are counted apart.
func TestTaskGrantsDrawnOver_HiddenTargetIsNotUnlisted(t *testing.T) {
	a := mkTask('a', 0, 10)
	a.Scope = protocol.TaskScope{Base: protocol.ScopeBase_Subtree,
		VisIds: []protocol.TaskID{tid('b'), tid('s'), tid('x')}, VisIdsLen: 3}
	s := mkTask('s', 0, 30)
	s.Scope = protocol.TaskScope{Base: protocol.ScopeBase_Subtree,
		VisIds: []protocol.TaskID{tid('a')}, VisIdsLen: 1}
	all := []protocol.TaskInfo{a, mkTask('b', 0, 20), mkTask('c', 'a', 25), mkTask('d', 'b', 26), s}
	drawn := ParentTreeTasks(all)
	if len(drawn) != 4 {
		t.Fatalf("the filter draws %d tasks, want 4 (all but s)", len(drawn))
	}
	g := BuildTaskGrants(all).DrawnOver(drawn)
	if len(g.Edges) != 1 || g.Edges[0].To != idHex('b') {
		t.Errorf("edges = %v, want a to b only", g.Edges)
	}
	if g.Undrawn[idHex('a')] != 1 || g.Offscreen[idHex('a')] != 1 {
		t.Errorf("undrawn = %v, offscreen = %v, want 1 (s) and 1 (x)", g.Undrawn, g.Offscreen)
	}
	if whole := BuildTaskGrants(all).DrawnOver(all); len(whole.Undrawn) != 0 || len(whole.Edges) != 3 {
		t.Errorf("drawing everything: undrawn = %v, edges = %v, want none and 3", whole.Undrawn, whole.Edges)
	}
}

func TestBuildTaskGrants_ParentReach(t *testing.T) {
	// p: subtree base, but exec_view narrowed to none — the child gets every
	// bit except exec_view.
	p := mkTask('p', 0, 10)
	p.Capabilities = protocol.Capability_Cancel | protocol.Capability_ExecView
	p.Overrides = []protocol.ScopeOverride{{Caps: protocol.Capability_ExecView, Base: protocol.ScopeBase_None}}
	// n: base none — reaches its children only by naming them.
	n := mkTask('n', 0, 20)
	n.Capabilities = protocol.Capability_Cancel
	n.Scope = protocol.TaskScope{Base: protocol.ScopeBase_None, Ids: []protocol.TaskID{tid('y')}, IdsLen: 1}
	// o: none + exec_view:global — acts on the child, does not list it.
	o := mkTask('o', 0, 30)
	o.Capabilities = protocol.Capability_ExecView
	o.Scope = protocol.TaskScope{Base: protocol.ScopeBase_None}
	o.Overrides = []protocol.ScopeOverride{{Caps: protocol.Capability_ExecView, Base: protocol.ScopeBase_Global}}
	// v: none/none with a vis-id on its child.
	v := mkTask('v', 0, 40)
	v.Capabilities = protocol.Capability_Cancel
	v.Scope = protocol.TaskScope{Base: protocol.ScopeBase_None, VisIds: []protocol.TaskID{tid('w')}, VisIdsLen: 1}

	g := BuildTaskGrants([]protocol.TaskInfo{p, n, o, v,
		mkTask('a', 'p', 11), mkTask('x', 'n', 21), mkTask('y', 'n', 22),
		mkTask('z', 'o', 31), mkTask('w', 'v', 41), mkTask('q', 'g', 50)}) // q's creator g is not listed: an orphan
	for id, want := range map[byte]TaskReach{
		'a': {Caps: protocol.Capability_Cancel, Visible: true},
		'x': {},
		'y': {Caps: protocol.Capability_Cancel, Visible: true},
		'z': {Caps: protocol.Capability_ExecView},
		'w': {Visible: true},
	} {
		got, ok := g.ParentReach[idHex(id)]
		if !ok || got != want {
			t.Errorf("reach of %c = %+v (present %v), want %+v", id, got, ok, want)
		}
	}
	if len(g.ParentReach) != 5 {
		t.Errorf("ParentReach has %d entries, want 5 (roots and orphans have none)", len(g.ParentReach))
	}
}
