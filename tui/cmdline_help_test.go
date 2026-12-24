package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/cli/verb"
)

// TestHelpListsExactlyTheCmdlineVerbs holds the help window's command list to
// what the cmdline parses, both ways: an operation missing from it is one an
// operator concludes does not exist, and a name that does not parse is one
// they type and get an error for.
func TestHelpListsExactlyTheCmdlineVerbs(t *testing.T) {
	rows := map[string]helpRow{}
	for _, r := range commandHelpRows() {
		rows[r.name] = r
	}
	paths := verb.PathsForSurface(verb.TUI)
	for _, p := range paths {
		r, ok := rows[p]
		if !ok {
			t.Errorf("`%s` is reachable from the TUI cmdline and the help does not list it", p)
			continue
		}
		if r.text == "" || r.full == nil || !strings.HasPrefix(r.full(0)[0], strings.Fields(p)[0]) {
			t.Errorf("`%s` is listed without its text or its full help", p)
		}
	}
	if len(rows) != len(paths) {
		t.Errorf("the help lists %d commands, the cmdline takes %d", len(rows), len(paths))
	}
}

// TestPlaceholderNamesNothingUnreachable applies the same one-way check to the
// cmdline's placeholder text.
//
// It is a width-limited SUMMARY, so it does not have to name every verb -- the
// help does that. What it must not do is name one the cmdline cannot parse:
// the placeholder is the first thing an operator reads, and a verb listed
// there is a promise.
func TestPlaceholderNamesNothingUnreachable(t *testing.T) {
	reachable := map[string]bool{}
	for _, p := range verb.PathsForSurface(verb.TUI) {
		reachable[strings.Fields(p)[0]] = true
	}

	for _, part := range strings.Split(cmdlinePlaceholder, "/") {
		f := strings.Fields(strings.TrimSpace(part))
		if len(f) == 0 {
			continue
		}
		if !reachable[f[0]] {
			t.Errorf("the placeholder names %q, which the cmdline does not accept", f[0])
		}
	}
}

// TestEveryTuiVerbHasADescription is the control the help's own comment
// claims. Without it a path added to the table gets a synopsis line and NO
// description, and TestHelpDescribesEveryDeclaredVerb passes anyway --
// because a generated synopsis always mentions the verb. The completeness
// that used to be interesting (is it listed?) became free the moment the list
// was generated; what is left to check is whether the line SAYS anything.
//
// It reads the DECLARATION now. The descriptions used to live in a tuiVerbHelp
// map in tui/app.go, and this test existed to keep that map in step with the
// table — which is what a test does when there are two copies. There is one
// now, so this checks only that the copy which remains is non-empty.
func TestEveryTuiVerbHasADescription(t *testing.T) {
	for _, path := range verb.PathsForSurface(verb.TUI) {
		sp, ok := verb.Lookup(strings.Fields(path)...)
		if !ok {
			t.Errorf("`%s` is declared for the TUI but Lookup does not find it", path)
			continue
		}
		notes := sp.For(verb.TUI).Notes
		if len(notes) == 0 || strings.TrimSpace(notes[0]) == "" {
			t.Errorf("`%s` is declared for the TUI and its Notes say nothing about it.\n"+
				"The synopsis is generated, so the line appears either way -- and an "+
				"operator reading a bare synopsis learns the flags and not the point.\n"+
				"Add it to that verb's Notes, or to SurfaceNotes[TUI] when it only "+
				"applies here.", path)
		}
	}
}

// The other direction is GONE, and its absence is the point: an entry for a
// path nobody can type used to be possible because the descriptions were a
// separate map keyed by path — it survived in the hand-written list as
// `ssh-gateway [start|stop|status]` long after the paths were split. A note
// inside the VerbSpec cannot name a path that does not exist.
//
// What replaced it is verb.TestSurfaceNotesOnlyForReachableSurfaces: the new
// way to write a note nobody can read is to scope it to a surface the verb is
// not reachable on, and that is a property of the table, so it is checked
// there for every surface at once.
