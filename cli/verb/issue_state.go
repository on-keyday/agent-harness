package verb

import (
	"fmt"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The issue list's state filter: `issue ls --state`, the TUI issue modal's s
// key and the WebUI's state chips all parse and apply it here, so the three
// cannot disagree on which rows a word admits. Its words are the ones
// IssueStateWord prints (open, running, closed:dropped, ...), the bare state
// words, and all — built by enumerating the generated enums, so a state or
// close reason added to the schema becomes a word without an edit here.

// EnumWireName turns a generated enum's Go name (TurnDoneQuiet) into the
// schema's name (turn_done_quiet), the form operators read and type.
func EnumWireName(goName string) string {
	var b strings.Builder
	for i, r := range goName {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// IssueStateWord is an issue's state as `issue ls` prints it: open, running,
// or closed with its reason (closed:task_succeeded, closed:dropped, …).
func IssueStateWord(s protocol.IssueState, r protocol.IssueCloseReason) string {
	w := EnumWireName(s.String())
	if s == protocol.IssueState_Closed {
		w += ":" + EnumWireName(r.String())
	}
	return w
}

// IssueStateAll is the filter word that admits every issue.
const IssueStateAll = "all"

// IssueStateFilter is which issues a list shows, by state. The zero value
// admits every issue (the word all).
type IssueStateFilter struct {
	terms []issueStateTerm // nil: every issue
}

// issueStateTerm admits one state; a closed term with reasonNamed admits only
// that close reason.
type issueStateTerm struct {
	state       protocol.IssueState
	reason      protocol.IssueCloseReason
	reasonNamed bool
}

func (t issueStateTerm) word() string {
	if t.reasonNamed {
		return IssueStateWord(t.state, t.reason)
	}
	return EnumWireName(t.state.String())
}

func (t issueStateTerm) admits(s protocol.IssueState, r protocol.IssueCloseReason) bool {
	return s == t.state && (!t.reasonNamed || r == t.reason)
}

// generatedEnum reports whether String() named a declared value: the
// generated String answers "Type(n)" for any other.
func generatedEnum(s string) bool { return !strings.Contains(s, "(") }

func issueStates() []protocol.IssueState {
	var out []protocol.IssueState
	for v := 0; v < 256; v++ {
		if s := protocol.IssueState(v); generatedEnum(s.String()) {
			out = append(out, s)
		}
	}
	return out
}

func issueCloseReasons() []protocol.IssueCloseReason {
	var out []protocol.IssueCloseReason
	for v := 0; v < 256; v++ {
		if r := protocol.IssueCloseReason(v); generatedEnum(r.String()) {
			out = append(out, r)
		}
	}
	return out
}

// issueStateTerms is every term a word can name, in the order the words are
// listed: each state, and after closed each of its reasons.
func issueStateTerms() []issueStateTerm {
	var out []issueStateTerm
	for _, s := range issueStates() {
		out = append(out, issueStateTerm{state: s})
		if s == protocol.IssueState_Closed {
			for _, r := range issueCloseReasons() {
				out = append(out, issueStateTerm{state: s, reason: r, reasonNamed: true})
			}
		}
	}
	return out
}

// IssueStateWords is the vocabulary ParseIssueStateFilter accepts, one word
// per entry: all, then each state, a closed reason after closed.
func IssueStateWords() []string {
	out := []string{IssueStateAll}
	for _, t := range issueStateTerms() {
		out = append(out, t.word())
	}
	return out
}

// ParseIssueStateFilter reads a filter: one word, or several joined by commas
// (open,running), each admitting more. all stands alone.
func ParseIssueStateFilter(s string) (IssueStateFilter, error) {
	words := strings.Split(s, ",")
	if len(words) == 1 && strings.TrimSpace(words[0]) == IssueStateAll {
		return IssueStateFilter{}, nil
	}
	known := issueStateTerms()
	var f IssueStateFilter
	for _, w := range words {
		w = strings.TrimSpace(w)
		if w == IssueStateAll {
			return IssueStateFilter{}, fmt.Errorf("%q: all admits every issue, so it is not combined with another word", s)
		}
		found := false
		for _, t := range known {
			if t.word() == w {
				f.terms = append(f.terms, t)
				found = true
				break
			}
		}
		if !found {
			return IssueStateFilter{}, fmt.Errorf("%q is not an issue state: one of %s, or several joined by commas", w, strings.Join(IssueStateWords(), ", "))
		}
	}
	return f, nil
}

// parseIssueStateFlag is --state's Convert.
func parseIssueStateFlag(s string) (IssueStateFilter, error) { return ParseIssueStateFilter(s) }

// IssueStateChoices are the filters a surface offers one key or chip each:
// all, then one per state (closed with any reason). The TUI's s key steps
// through them in this order; the WebUI draws one chip each.
func IssueStateChoices() []IssueStateFilter {
	out := []IssueStateFilter{{}}
	for _, s := range issueStates() {
		out = append(out, IssueStateFilter{terms: []issueStateTerm{{state: s}}})
	}
	return out
}

// Next is the choice after f in IssueStateChoices, wrapping to all; a filter
// that is not a choice (open,running) steps to all.
func (f IssueStateFilter) Next() IssueStateFilter {
	cs := IssueStateChoices()
	for i, c := range cs {
		if c.String() == f.String() {
			return cs[(i+1)%len(cs)]
		}
	}
	return IssueStateFilter{}
}

// String is the filter as it is typed: all, or the words joined by commas.
func (f IssueStateFilter) String() string {
	if len(f.terms) == 0 {
		return IssueStateAll
	}
	ws := make([]string, len(f.terms))
	for i, t := range f.terms {
		ws[i] = t.word()
	}
	return strings.Join(ws, ",")
}

// IsAll reports whether f admits every issue.
func (f IssueStateFilter) IsAll() bool { return len(f.terms) == 0 }

// Admits reports whether f shows an issue in state s closed for reason r (r
// is read only when s is closed).
func (f IssueStateFilter) Admits(s protocol.IssueState, r protocol.IssueCloseReason) bool {
	if len(f.terms) == 0 {
		return true
	}
	for _, t := range f.terms {
		if t.admits(s, r) {
			return true
		}
	}
	return false
}

// FilterIssueRows is the rows f admits, in their order.
func FilterIssueRows(rows []protocol.IssueRow, f IssueStateFilter) []protocol.IssueRow {
	if f.IsAll() {
		return rows
	}
	out := make([]protocol.IssueRow, 0, len(rows))
	for _, r := range rows {
		if f.Admits(r.IssueState, r.CloseReason) {
			out = append(out, r)
		}
	}
	return out
}
