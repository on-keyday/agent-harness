package verb

import (
	"fmt"
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The issue list's repo filter, key-prefix filter and grouping: `issue ls
// --repo / --key-prefix / --group`, the TUI issue modal's R and g keys and the
// WebUI's repo chips and "repo でまとめる" toggle all apply them here, beside
// the state filter (issue_state.go), so the surfaces cannot disagree on which
// rows a repo admits or which group a row is listed under. The list answer is
// unchanged: every filter here is the client's.

// IssueRepoNone is the repo word of an issue filed with no repo: the heading
// its group is listed under, the chip that selects it, and the --repo value
// that admits it. A registered repo is a path, so it is never this word.
const IssueRepoNone = "-"

// IssueRepoWord is a repo as the filter and the group headings name it: the
// registered string itself, or IssueRepoNone when there is none.
func IssueRepoWord(repo string) string {
	if repo == "" {
		return IssueRepoNone
	}
	return repo
}

// IssueGroupBy is how a list is grouped: not at all, or one group per repo.
type IssueGroupBy uint8

const (
	IssueGroupNone IssueGroupBy = iota
	IssueGroupRepo
)

var issueGroupWords = []string{"none", "repo"}

func (g IssueGroupBy) String() string {
	if int(g) < len(issueGroupWords) {
		return issueGroupWords[g]
	}
	return fmt.Sprintf("IssueGroupBy(%d)", uint8(g))
}

// ParseIssueGroupBy reads --group's word: none or repo.
func ParseIssueGroupBy(s string) (IssueGroupBy, error) {
	for i, w := range issueGroupWords {
		if s == w {
			return IssueGroupBy(i), nil
		}
	}
	return IssueGroupNone, fmt.Errorf("%q: --group takes %s", s, strings.Join(issueGroupWords, " or "))
}

// parseIssueGroupFlag is --group's Convert.
func parseIssueGroupFlag(s string) (IssueGroupBy, error) { return ParseIssueGroupBy(s) }

// Admits reports whether the list a describes shows r: its state is one
// a.State admits, its repo word is one of a.Repos (any repo when none is
// named; matched EXACTLY, IssueRepoNone for no repo), and its key starts with
// a.KeyPrefix (any key, none included, when that is empty).
func (a IssueLsAction) Admits(r protocol.IssueRow) bool {
	if !a.State.Admits(r.IssueState, r.CloseReason) {
		return false
	}
	if len(a.Repos) > 0 {
		w, found := IssueRepoWord(string(r.Repo)), false
		for _, want := range a.Repos {
			if w == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return a.KeyPrefix == "" || strings.HasPrefix(string(r.Key), a.KeyPrefix)
}

// Filter is the rows a admits, in their order.
func (a IssueLsAction) Filter(rows []protocol.IssueRow) []protocol.IssueRow {
	if a.AdmitsAll() {
		return rows
	}
	out := make([]protocol.IssueRow, 0, len(rows))
	for _, r := range rows {
		if a.Admits(r) {
			out = append(out, r)
		}
	}
	return out
}

// AdmitsAll reports whether a names no filter.
func (a IssueLsAction) AdmitsAll() bool {
	return a.State.IsAll() && len(a.Repos) == 0 && a.KeyPrefix == ""
}

// FilterFlags is a's filters as they are typed on the command line, for the
// note an empty answer prints: --state open --repo /r --key-prefix flaky:.
func (a IssueLsAction) FilterFlags() string {
	var parts []string
	if !a.State.IsAll() {
		parts = append(parts, "--state "+a.State.String())
	}
	for _, r := range a.Repos {
		parts = append(parts, "--repo "+r)
	}
	if a.KeyPrefix != "" {
		parts = append(parts, "--key-prefix "+a.KeyPrefix)
	}
	return strings.Join(parts, " ")
}

// IssueRepoGroup is one repo's rows of a grouped list.
type IssueRepoGroup struct {
	Repo string // as registered; "" for no repo
	Rows []protocol.IssueRow
}

// Word is the group's heading: the repo, or IssueRepoNone.
func (g IssueRepoGroup) Word() string { return IssueRepoWord(g.Repo) }

// GroupIssueRowsByRepo is rows in one group per repo: the groups in the repo
// strings' byte order with the no-repo group last, each group's rows in their
// order in rows. Every row lands in exactly one group.
func GroupIssueRowsByRepo(rows []protocol.IssueRow) []IssueRepoGroup {
	at := map[string]int{}
	var groups []IssueRepoGroup
	for _, r := range rows {
		repo := string(r.Repo)
		i, ok := at[repo]
		if !ok {
			i = len(groups)
			at[repo] = i
			groups = append(groups, IssueRepoGroup{Repo: repo})
		}
		groups[i].Rows = append(groups[i].Rows, r)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		gi, gj := groups[i].Repo, groups[j].Repo
		if (gi == "") != (gj == "") {
			return gj == ""
		}
		return gi < gj
	})
	return groups
}

// IssueRepoChoices are the repo words a surface offers one key step or chip
// each: every repo present in rows, in GroupIssueRowsByRepo's order. The TUI's
// R key steps through all and then these; the WebUI draws one chip each.
func IssueRepoChoices(rows []protocol.IssueRow) []string {
	groups := GroupIssueRowsByRepo(rows)
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g.Word()
	}
	return out
}
