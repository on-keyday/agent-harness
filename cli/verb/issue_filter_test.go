package verb

import (
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func issueRowFor(id byte, repo, key string, s protocol.IssueState) protocol.IssueRow {
	var r protocol.IssueRow
	r.Id.Id[0] = id
	r.IssueState = s
	r.SetRepo([]byte(repo))
	r.SetKey([]byte(key))
	return r
}

func issueIDs(rows []protocol.IssueRow) []byte {
	out := []byte{}
	for _, r := range rows {
		out = append(out, r.Id.Id[0])
	}
	return out
}

var filterRows = []protocol.IssueRow{
	issueRowFor(1, "/src/b", "flaky:x", protocol.IssueState_Open),
	issueRowFor(2, "", "", protocol.IssueState_Open),
	issueRowFor(3, "/src/a", "flaky:y", protocol.IssueState_Running),
	issueRowFor(4, "/src/b", "lint:z", protocol.IssueState_Closed),
	issueRowFor(5, "/src/a/sub", "", protocol.IssueState_Open),
}

func TestIssueLsFilterRepoIsExact(t *testing.T) {
	cases := []struct {
		repos []string
		want  []byte
	}{
		{nil, []byte{1, 2, 3, 4, 5}},
		{[]string{"/src/a"}, []byte{3}}, // not /src/a/sub: no prefix match
		{[]string{"/src/a", "/src/b"}, []byte{1, 3, 4}},
		{[]string{"src/a"}, []byte{}},   // no substring match
		{[]string{"/src/a/"}, []byte{}}, // no path cleaning
		{[]string{IssueRepoNone}, []byte{2}},
	}
	for _, c := range cases {
		a := IssueLsAction{Repos: c.repos}
		if got := issueIDs(a.Filter(filterRows)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("--repo %v = %v, want %v", c.repos, got, c.want)
		}
	}
}

func TestIssueLsFiltersCombineWithAnd(t *testing.T) {
	open, _ := ParseIssueStateFilter("open")
	a := IssueLsAction{State: open, Repos: []string{"/src/b"}, KeyPrefix: "flaky:"}
	if got := issueIDs(a.Filter(filterRows)); !reflect.DeepEqual(got, []byte{1}) {
		t.Errorf("state+repo+key = %v, want [1]", got)
	}
	if got := issueIDs(IssueLsAction{KeyPrefix: "flaky:"}.Filter(filterRows)); !reflect.DeepEqual(got, []byte{1, 3}) {
		t.Errorf("--key-prefix flaky: = %v, want [1 3] (no key never matches)", got)
	}
	if got := a.FilterFlags(); got != "--state open --repo /src/b --key-prefix flaky:" {
		t.Errorf("FilterFlags = %q", got)
	}
	if !(IssueLsAction{}).AdmitsAll() || a.AdmitsAll() {
		t.Error("AdmitsAll")
	}
}

func TestGroupIssueRowsRepo(t *testing.T) {
	groups := GroupIssueRows(filterRows, IssueGroupRepo)
	var words []string
	var ids [][]byte
	n := 0
	for _, g := range groups {
		words = append(words, g.Word())
		ids = append(ids, issueIDs(g.Rows))
		n += len(g.Rows)
	}
	// byte order of the repo strings, the no-repo group last as "-"; rows keep
	// their order inside a group; every row in exactly one group.
	if want := []string{"/src/a", "/src/a/sub", "/src/b", "-"}; !reflect.DeepEqual(words, want) {
		t.Errorf("groups = %v, want %v", words, want)
	}
	if want := [][]byte{{3}, {5}, {1, 4}, {2}}; !reflect.DeepEqual(ids, want) {
		t.Errorf("rows = %v, want %v", ids, want)
	}
	if n != len(filterRows) {
		t.Errorf("%d rows grouped, want %d", n, len(filterRows))
	}
	if groups[3].Value != "" {
		t.Errorf("no-repo group Value = %q, want empty", groups[3].Value)
	}
	if got := IssueRepoChoices(filterRows); !reflect.DeepEqual(got, words) {
		t.Errorf("choices = %v, want the group words %v", got, words)
	}
	if len(GroupIssueRows(nil, IssueGroupRepo)) != 0 {
		t.Error("no rows, no groups")
	}
}

func TestIssueGroupByWords(t *testing.T) {
	for _, w := range []string{"none", "repo", "key-prefix"} {
		g, err := ParseIssueGroupBy(w)
		if err != nil || g.String() != w {
			t.Errorf("%q: %v %v", w, g, err)
		}
	}
	if _, err := ParseIssueGroupBy("state"); err == nil || !strings.Contains(err.Error(), "none or repo or key-prefix") {
		t.Errorf("bad word: %v", err)
	}
}

// A key's group is its part up to the first ":", the word --key-prefix takes:
// filtering by a heading lists that group's rows. A key with no ":" and no key
// share the last group.
func TestGroupIssueRowsKeyPrefix(t *testing.T) {
	var rows []protocol.IssueRow
	for i, k := range []string{"ux:a", "", "flaky:TestX", "ux:b:c", "no-colon"} {
		var r protocol.IssueRow
		r.Id.Id[0] = byte(i + 1)
		r.SetKey([]byte(k))
		rows = append(rows, r)
	}
	var words []string
	var ids [][]byte
	for _, g := range GroupIssueRows(rows, IssueGroupKeyPrefix) {
		words = append(words, g.Word())
		ids = append(ids, issueIDs(g.Rows))
		if g.Value != "" {
			if got := issueIDs(IssueLsAction{KeyPrefix: g.Word()}.Filter(rows)); !reflect.DeepEqual(got, issueIDs(g.Rows)) {
				t.Errorf("--key-prefix %s = %v, want the group's rows", g.Word(), got)
			}
		}
	}
	if want := []string{"flaky:", "ux:", "-"}; !reflect.DeepEqual(words, want) {
		t.Errorf("groups = %v, want %v", words, want)
	}
	if want := [][]byte{{3}, {1, 4}, {2, 5}}; !reflect.DeepEqual(ids, want) {
		t.Errorf("rows = %v, want %v", ids, want)
	}
}

func TestIssueGroupByNext(t *testing.T) {
	g := IssueGroupNone
	for _, want := range []IssueGroupBy{IssueGroupRepo, IssueGroupKeyPrefix, IssueGroupNone} {
		if g = g.Next(); g != want {
			t.Fatalf("Next = %v, want %v", g, want)
		}
	}
}
