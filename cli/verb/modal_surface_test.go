package verb

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A declaration that names an entry point is only worth more than a comment if
// something checks the entry point is still there. This walks every
// ModalSurfaces row and resolves its At to a DEFINITION: a Go type or func of
// that name, a JS function of that name, an element with that id. A substring
// match used to be enough, and it let `forward ls` point at PortForwardModal —
// the prompt that OPENS a forward — while the list-and-kill pane it meant,
// ForwardsModal, sat in the same file; both spellings were "in the file".
//
// What this canNOT do is detect an UNDECLARED modal: nothing here can tell that
// a new TUI panel exists and went unrecorded. The TUI half of that direction is
// tui/surface_coverage_test.go, which walks the App's overlays and asks this
// table about each one.
func TestModalSurfaceEntryPointsExist(t *testing.T) {
	for _, v := range Verbs {
		for _, ms := range v.ModalSurfaces {
			path, name, kind := splitEntryPoint(t, v.Path, ms.At)
			b, err := os.ReadFile("../../" + path)
			if err != nil {
				t.Errorf("%v: ModalSurfaces At %q: %v", v.Path, ms.At, err)
				continue
			}
			if !definesEntryPoint(string(b), path, name, kind) {
				t.Errorf("%v: ModalSurfaces At %q: no %s %q is defined in %s —\n"+
					"  the surface was renamed or removed, the entry point was mistyped, "+
					"or it names something merely mentioned there rather than defined there",
					v.Path, ms.At, kind, name, path)
			}
			if ms.Surface == 0 {
				t.Errorf("%v: ModalSurfaces %q names no surface", v.Path, ms.At)
			}
		}
	}
}

// splitEntryPoint accepts "file.go:Symbol", "file.js:Symbol" and
// "page.html#element-id". The spellings exist because the surfaces are found in
// different ways: a symbol by its definition, a page element by its id
// attribute.
func splitEntryPoint(t *testing.T, verbPath []string, at string) (path, name, kind string) {
	t.Helper()
	path, name, kind, ok := parseEntryPoint(at)
	if !ok {
		t.Errorf("%v: ModalSurfaces At %q has no ':Symbol' or '#element-id'", verbPath, at)
	}
	return path, name, kind
}

// parseEntryPoint is splitEntryPoint without the test: ok is false when at has
// neither spelling.
func parseEntryPoint(at string) (path, name, kind string, ok bool) {
	if i := strings.LastIndex(at, "#"); i > 0 {
		return at[:i], at[i+1:], "element id", true
	}
	if i := strings.LastIndex(at, ":"); i > 0 {
		return at[:i], at[i+1:], "symbol", true
	}
	return at, at, "?", false
}

// entryPointProblem is the whole ModalSurface.At check for one At, read through
// read (a path relative to the repository root): "" when at names a definition
// that exists.
func entryPointProblem(at string, read func(string) ([]byte, error)) string {
	path, name, kind, ok := parseEntryPoint(at)
	if !ok {
		return fmt.Sprintf("At %q has no ':Symbol' or '#element-id'", at)
	}
	b, err := read(path)
	if err != nil {
		return fmt.Sprintf("At %q: %v", at, err)
	}
	if !definesEntryPoint(string(b), path, name, kind) {
		return fmt.Sprintf("At %q: no %s %q is defined in %s", at, kind, name, path)
	}
	return ""
}

// readRepoFile reads a path relative to the repository root.
func readRepoFile(path string) ([]byte, error) { return os.ReadFile("../../" + path) }

// definesEntryPoint reports whether src DEFINES name: not mentions, defines. Go
// is a type / func / var / const declaration (a method with any receiver
// counts, so a key handler on *App is nameable); JS is a function declaration,
// a const/let/var binding, or a method shorthand; HTML is an id attribute.
func definesEntryPoint(src, path, name, kind string) bool {
	q := regexp.QuoteMeta(name)
	var re *regexp.Regexp
	switch {
	case kind == "element id":
		re = regexp.MustCompile(fmt.Sprintf(`\bid=%q`, name))
	case filepath.Ext(path) == ".go":
		re = regexp.MustCompile(`(?m)^(?:func|type|var|const)\s+(?:\([^)]*\)\s*)?` + q + `\b`)
	case filepath.Ext(path) == ".js" || filepath.Ext(path) == ".mjs":
		re = regexp.MustCompile(`(?m)(?:^|[\s;{])(?:(?:async\s+)?function\s+` + q + `\s*\(|(?:const|let|var)\s+` + q + `\b|` + q + `\s*\([^)]*\)\s*\{)`)
	default:
		re = regexp.MustCompile(`\b` + q + `\b`)
	}
	return re.MatchString(src)
}

// The two axes answer different questions and a verb may be on either, both, or
// neither. What must never happen is a verb reachable NOWHERE, which is a row
// nobody can use.
func TestEveryVerbIsReachableSomehow(t *testing.T) {
	for _, v := range Verbs {
		if v.CmdlineSurfaces == 0 && len(v.ModalSurfaces) == 0 {
			t.Errorf("%v is on no cmdline and has no modal surface: nothing can reach it", v.Path)
		}
	}
}

// Every verb must carry a VERDICT about its non-cmdline surfaces: either at
// least one ModalSurfaces row, or a NoModalSurface reason saying it was looked
// for and is not there.
//
// This is the completeness claim the other test cannot make. Nothing can detect
// an UNDECLARED modal, so "the table is complete" is unprovable — but "somebody
// has looked at every row" is checkable, and it is what makes a blank row
// meaningful. Before this, an empty ModalSurfaces meant either "surveyed, none"
// or "nobody has been here", and a reader could not tell which. That ambiguity
// is the whole reason `conns` was called CLI-only while two of its surfaces sat
// in the tree.
func TestEveryVerbHasASurfaceVerdict(t *testing.T) {
	for _, v := range Verbs {
		if gap := screenGaps[strings.Join(v.Path, " ")]; gap != 0 || v.LineCommand {
			continue
		}
		if len(v.ModalSurfaces) == 0 && len(v.NoModalSurface) == 0 {
			t.Errorf("%v has no verdict about non-cmdline surfaces.\n"+
				"  Look for a TUI action or a WebUI element. `grep -rl DoThing tui/*.go`:\n"+
				"  dispatch.go only means the cmdline, which CmdlineSurfaces already covers.\n"+
				"  Then add a ModalSurfaces row. NoModalSurface is accepted only for a verb typable on\n"+
				"  no UI's command line (TestNoModalSurfaceOnlyForVerbsTypableNowhere).",
				v.Path)
		}
	}
}

// The two answers are exclusive. A verb that declares a surface AND says there
// is none has been edited twice and read once.
func TestNoVerbBothDeclaresAndDeniesASurface(t *testing.T) {
	for _, v := range Verbs {
		if len(v.ModalSurfaces) > 0 && len(v.NoModalSurface) > 0 {
			t.Errorf("%v declares %d modal surface(s) and also says there are none: %+v",
				v.Path, len(v.ModalSurfaces), v.NoModalSurface)
		}
	}
}

// A NoModalSurface answer is one of two kinds, and each kind has the part a
// reader needs: Impossible says what stops that surface, OtherForm says where
// the surface does it, and the place is checked as a ModalSurfaces At is.
// Before the kinds, the answer was one free sentence, and 27 rows carried the
// same one, which said only that no screen existed.
func TestNoModalSurfaceAnswersAreWellFormed(t *testing.T) {
	for _, p := range checkNoScreens(Verbs, readRepoFile) {
		t.Error(p)
	}
}

// checkNoScreens is the rule over a verb table's NoModalSurface answers: what
// TestNoModalSurfaceAnswersAreWellFormed reports. read resolves an OtherForm At.
func checkNoScreens(verbs []VerbSpec, read func(string) ([]byte, error)) []string {
	var problems []string
	family := map[string]string{} // an Impossible Why -> the first path word using it
	for _, v := range verbs {
		var covered Surface
		for _, ns := range v.NoModalSurface {
			name := fmt.Sprintf("%v NoModalSurface %v", v.Path, ns)
			switch {
			case ns.Surface == 0:
				problems = append(problems, name+": names no surface")
			case ns.Surface&^(TUI|WebUI) != 0:
				problems = append(problems, name+": only TUI and WebUI are answered for; the CLI is CmdlineSurfaces")
			case covered&ns.Surface != 0:
				problems = append(problems, fmt.Sprintf("%s: %v is answered twice", name, surfaceList(covered&ns.Surface)))
			}
			covered |= ns.Surface
			switch ns.Kind {
			case Impossible:
				if strings.TrimSpace(ns.Why) == "" {
					problems = append(problems, name+": Impossible says what stops that surface (Why)")
				}
				if ns.At != "" {
					problems = append(problems, name+": Impossible names no place; a place where the surface does it is OtherForm")
				}
				if fam, ok := family[ns.Why]; ok && fam != v.Path[0] {
					problems = append(problems, fmt.Sprintf("%s: the same Why is given for a %q verb: a reason "+
						"is the verb family's own, so one sentence across families is a stand-in, not a reason", name, fam))
				} else if !ok {
					family[ns.Why] = v.Path[0]
				}
			case OtherForm:
				if ns.Surface&(ns.Surface-1) != 0 {
					problems = append(problems, name+": OtherForm names one place, so it answers for one surface")
				}
				if ns.At == "" {
					problems = append(problems, name+": OtherForm names the place the surface does it (At)")
				} else if p := entryPointProblem(ns.At, read); p != "" {
					problems = append(problems, name+": "+p)
				} else if !surfaceOwnsPath(ns.Surface, ns.At) {
					problems = append(problems, fmt.Sprintf("%s: At %q is not %v code", name, ns.At, surfaceList(ns.Surface)))
				}
			default:
				problems = append(problems, name+": Kind is neither Impossible nor OtherForm")
			}
		}
	}
	return problems
}

// surfaceOwnsPath reports whether at lies in the code of surface s: an OtherForm
// on the WebUI that names a TUI model says nothing about the WebUI.
func surfaceOwnsPath(s Surface, at string) bool {
	var roots []string
	switch s {
	case TUI:
		roots = []string{"tui/", "cmd/harness-tui/"}
	case WebUI:
		roots = []string{"webui/", "cmd/harness-webui-wasm/"}
	}
	for _, r := range roots {
		if strings.HasPrefix(at, r) {
			return true
		}
	}
	return false
}

// Each refusal of checkNoScreens, with the well-formed shapes beside it so a
// rule that refuses everything does not pass.
func TestCheckNoScreensRefuses(t *testing.T) {
	files := map[string]string{
		"tui/x.go":        "package tui\n\ntype XModal struct{}\n",
		"webui/page.html": `<div id="x-feed"></div>`,
	}
	read := func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, os.ErrNotExist
	}
	verb := func(first string, ns ...NoScreen) VerbSpec {
		return VerbSpec{Path: []string{first, "y"}, CmdlineSurfaces: CLI, NoModalSurface: ns}
	}
	good := []VerbSpec{
		verb("a", NoScreen{Surface: TUI | WebUI, Kind: Impossible, Why: "a reason"}),
		verb("a", NoScreen{Surface: TUI | WebUI, Kind: Impossible, Why: "a reason"}), // one family, one reason
		verb("b", NoScreen{Surface: TUI, Kind: OtherForm, At: "tui/x.go:XModal"},
			NoScreen{Surface: WebUI, Kind: OtherForm, At: "webui/page.html#x-feed", Why: "how it differs"}),
	}
	if p := checkNoScreens(good, read); len(p) != 0 {
		t.Fatalf("well-formed answers refused: %v", p)
	}
	bad := map[string]VerbSpec{
		"no kind":                  verb("c", NoScreen{Surface: TUI | WebUI, Why: "a reason"}),
		"no surface":               verb("c", NoScreen{Kind: Impossible, Why: "a reason"}),
		"the CLI":                  verb("c", NoScreen{Surface: CLI | TUI, Kind: Impossible, Why: "a reason"}),
		"answered twice":           verb("c", NoScreen{Surface: TUI | WebUI, Kind: Impossible, Why: "r1"}, NoScreen{Surface: TUI, Kind: Impossible, Why: "r2"}),
		"impossible without why":   verb("c", NoScreen{Surface: TUI | WebUI, Kind: Impossible}),
		"impossible with a place":  verb("c", NoScreen{Surface: TUI, Kind: Impossible, Why: "r", At: "tui/x.go:XModal"}),
		"other form without At":    verb("c", NoScreen{Surface: TUI, Kind: OtherForm, Why: "r"}),
		"other form, two surfaces": verb("c", NoScreen{Surface: TUI | WebUI, Kind: OtherForm, At: "tui/x.go:XModal"}),
		"At with no spelling":      verb("c", NoScreen{Surface: TUI, Kind: OtherForm, At: "tui/x.go"}),
		"At in a missing file":     verb("c", NoScreen{Surface: TUI, Kind: OtherForm, At: "tui/gone.go:XModal"}),
		"At defining nothing":      verb("c", NoScreen{Surface: TUI, Kind: OtherForm, At: "tui/x.go:YModal"}),
		"At naming no element":     verb("c", NoScreen{Surface: WebUI, Kind: OtherForm, At: "webui/page.html#x"}),
		"At on the other surface":  verb("c", NoScreen{Surface: WebUI, Kind: OtherForm, At: "tui/x.go:XModal"}),
	}
	for name, v := range bad {
		if p := checkNoScreens([]VerbSpec{v}, read); len(p) == 0 {
			t.Errorf("%s: passed", name)
		}
	}
	// One sentence across two families: the shape of the 27 identical rows.
	shared := []VerbSpec{
		verb("a", NoScreen{Surface: TUI | WebUI, Kind: Impossible, Why: "the command line is the only way in"}),
		verb("b", NoScreen{Surface: TUI | WebUI, Kind: Impossible, Why: "the command line is the only way in"}),
	}
	if p := checkNoScreens(shared, read); len(p) == 0 {
		t.Error("one Why across two families: passed")
	}
}

// definesEntryPoint must tell a definition from a mention, or the entry-point
// check is back to being a substring search. Each case pairs the thing a row
// may legitimately name with the shape that fooled the old check.
func TestDefinesEntryPointIsADefinitionNotAMention(t *testing.T) {
	goSrc := "package x\n\ntype ForwardsModal struct{}\n\nfunc (a *App) onCancel(m K) (C, bool) { return a.forwardsModal.Update(m) }\n\nfunc DoCancel() {}\n"
	jsSrc := "  function buildTaskSheet(sheet, t) {\n    const doResume = async (a) => {};\n    kill.addEventListener(\"click\", renderExecList);\n  }\n"
	html := `<section id="compose"><button id="reattach">Reattach</button></section>`
	cases := []struct {
		src, path, name, kind string
		want                  bool
	}{
		{goSrc, "tui/portforward.go", "ForwardsModal", "symbol", true},
		{goSrc, "tui/actions.go", "onCancel", "symbol", true}, // a method: receiver allowed
		{goSrc, "tui/client.go", "DoCancel", "symbol", true},
		{goSrc, "tui/portforward.go", "PortForwardModal", "symbol", false}, // absent entirely
		{goSrc, "tui/portforward.go", "forwardsModal", "symbol", false},    // a field use is a mention
		{goSrc, "tui/portforward.go", "Update", "symbol", false},           // a call is a mention
		{jsSrc, "webui/static/main.js", "buildTaskSheet", "symbol", true},
		{jsSrc, "webui/static/main.js", "doResume", "symbol", true},
		{jsSrc, "webui/static/main.js", "renderExecList", "symbol", false}, // passed as a value: a mention
		{html, "webui/index.html", "compose", "element id", true},
		{html, "webui/index.html", "reattach", "element id", true},
		{html, "webui/index.html", "reattach-quick", "element id", false},
		{html, "webui/index.html", "attach", "element id", false}, // a substring of an id is not that id
	}
	for _, c := range cases {
		if got := definesEntryPoint(c.src, c.path, c.name, c.kind); got != c.want {
			t.Errorf("definesEntryPoint(%s %q in %s) = %v, want %v", c.kind, c.name, c.path, got, c.want)
		}
	}
}

// screenGaps is every (verb, surface) with no screen there yet, where one can
// be built: the shrinking list. Two ways in. A verb typable on that surface's
// command line: being typable proves the UI can run it, so the answer is a
// screen, and a NoModalSurface answer is refused. A verb typable on no UI and
// with no ModalSurfaces row: each of TUI and WebUI carries a NoModalSurface
// answer (Impossible, OtherForm) or is listed here, which records "it could
// be built, and is not". An entry leaves when its screen is declared in
// ModalSurfaces or its surface is answered, and TestTypableOnAUIMeansAScreenThere
// fails until it does, so the list cannot keep a verb that has one.
//
// Not covered: a verb typable on no UI that has a screen on ONE surface. It
// keeps the one-verdict rule, so its other surface is asked nothing, and once
// a screen is built on one surface of a verb listed for both, the other
// surface's entry must go with it.
var screenGaps = map[string]Surface{
	"caps":                     TUI | WebUI,
	"caps set-defaults":        TUI | WebUI,
	"caps request":             TUI | WebUI, // buildable: a TUI or a page connected as a credential is a task that lacks bits, and its refusals name the command to run instead
	"caps what-if":             TUI,
	"credential bind":          TUI | WebUI, // buildable, as credential keygen
	"credential keygen":        TUI | WebUI, // buildable: a TUI started on the host that will use the key can write the seed there, and a page can generate it in the wasm module and save it as a download
	"credential new":           TUI,
	"exec tap":                 WebUI,
	"file delete":              WebUI,
	"file ls":                  WebUI,
	"file mkdir":               WebUI,
	"file new":                 WebUI,
	"file pull":                WebUI,
	"file push":                WebUI,
	"forward tap":              WebUI,
	"ls":                       WebUI,
	"prune":                    TUI | WebUI, // before the rule: the TUI has an action for this (Do…) but dispatch.go is its only caller, so it IS the command line running the verb — already CmdlineSurfaces
	"prune-local":              TUI | WebUI, // buildable: the TUI resolves the repository at startup (HARNESS_REPO_PATH, the workspace config) and can remove directories on its own host as this verb does; for the WebUI a runner would remove them, on a request that does not exist yet
	"record get":               TUI,
	"record off":               TUI,
	"record on":                TUI,
	"record rm":                TUI,
	"restore":                  TUI | WebUI, // before the rule: the TUI has an action for this (Do…) but dispatch.go is its only caller, so it IS the command line running the verb — already CmdlineSurfaces
	"session exec":             TUI | WebUI, // buildable: a command typed at an attached shell runs, but its output and exit code come back as nothing but screen, and the TUI's attach (onResume) takes the session over where exec attaches cowrite
	"session kill":             TUI,
	"session ls":               TUI,         // before the rule: DoSessionList has no caller but dispatch.go, so it is the command line running the verb. The grid was considered and is NOT this: it tiles live sessions selected from the TASK list (gridLiveTasks over []TaskInfo), where this verb enumerates the server's session registry
	"session rename":           TUI | WebUI, // before the rule: looked for: a name is one typed value; every surface's command line runs the verb, and the WebUI task sheet's rename item only prompts for the name and calls the same bridge function
	"session resize":           TUI | WebUI, // buildable: an attached PTY follows the window's size, and choosing a size, which is this verb, is offered nowhere
	"session stream answer":    TUI,
	"session stream approve":   TUI,
	"session stream finish":    TUI,
	"session stream interrupt": TUI,
	"session stream turn":      TUI | WebUI, // before the rule: the TUI has an action for this (Do…) but dispatch.go is its only caller, so it IS the command line running the verb — already CmdlineSurfaces
	"skill":                    TUI | WebUI, // buildable: the skills are embedded files, which a TUI or the wasm bridge can embed and show
	"skill ls":                 TUI | WebUI, // buildable, as skill
	"ssh-gateway status":       TUI,
	"ssh-gateway stop":         TUI,
	"version":                  TUI | WebUI, // buildable: the TUI binary and the wasm module each carry their own build stamp (buildinfo), and neither shows it
	"whoami":                   TUI | WebUI, // buildable: the operator connection is answered too, and the answer carries the commit the SERVER runs, which no screen shows
	"workspace detach":         TUI,
	"workspace rm":             TUI,
	"workspace save":           TUI,
	"workspace show":           TUI,
}

// Typing a verb on a UI's command line proves that UI can run it, so
// "functionally impossible there" cannot be claimed for it: it has a
// ModalSurfaces row for that UI, unless it is a command of the line itself
// (LineCommand). A reason in free text is not accepted — no test can tell a
// reason from a sentence saying only that no screen exists yet. It also holds
// screenGaps' second rule, for a verb typable on no UI and with no screen.
func TestTypableOnAUIMeansAScreenThere(t *testing.T) {
	for _, p := range checkScreenGaps(Verbs, screenGaps) {
		t.Error(p)
	}
}

// checkScreenGaps is the rule over a verb table and its list of gaps: what
// TestTypableOnAUIMeansAScreenThere reports.
func checkScreenGaps(verbs []VerbSpec, gaps map[string]Surface) []string {
	var problems []string
	seen := map[string]bool{}
	for _, v := range verbs {
		path := strings.Join(v.Path, " ")
		var lacking, unanswered Surface
		var answered Surface
		for _, ns := range v.NoModalSurface {
			answered |= ns.Surface
		}
		for _, s := range []Surface{TUI, WebUI} {
			if v.LineCommand {
				continue
			}
			has := false
			for _, ms := range v.ModalSurfaces {
				has = has || ms.Surface == s
			}
			switch {
			case v.CmdlineSurfaces&s != 0:
				if !has {
					lacking |= s
				}
			case v.CmdlineSurfaces&(TUI|WebUI) == 0 && len(v.ModalSurfaces) == 0 && answered&s == 0:
				lacking |= s
				unanswered |= s
			}
		}
		listed, inList := gaps[path]
		seen[path] = inList
		switch {
		case inList && listed == 0:
			problems = append(problems, fmt.Sprintf("screenGaps lists %q with no surface: an entry names what the verb lacks, so a 0 is an exemption in disguise", path))
		case unanswered&^listed != 0:
			problems = append(problems, fmt.Sprintf("%q has no screen on %v and no NoModalSurface answer for it.\n"+
				"  Build one and add it to ModalSurfaces; or answer {Surface: %v, Kind: Impossible, Why: what stops it}\n"+
				"  or {Kind: OtherForm, At: where that surface does it}; or, if it can be built and is not, list it in screenGaps.",
				path, surfaceList(unanswered&^listed), surfaceList(unanswered&^listed)))
		case lacking != 0 && listed&lacking != lacking:
			problems = append(problems, fmt.Sprintf("%q is typable on %v's command line with no screen there.\n"+
				"  Build one and add {Surface: %v, At: ...} to ModalSurfaces. If it is a command of\n"+
				"  the line itself (quit, help), set LineCommand: true.", path, surfaceList(lacking&^listed), surfaceList(lacking&^listed)))
		case inList && listed&^lacking != 0:
			problems = append(problems, fmt.Sprintf("screenGaps lists %q for %v, which it no longer lacks: remove it from the list", path, surfaceList(listed&^lacking)))
		}
	}
	for path := range gaps {
		if _, ok := seen[path]; !ok {
			problems = append(problems, fmt.Sprintf("screenGaps lists %q, which is not a verb", path))
		}
	}
	return problems
}

// A command of the line has nothing to put on a screen and nothing to explain.
func TestLineCommandHasNoScreenAndNoReason(t *testing.T) {
	for _, v := range Verbs {
		if v.LineCommand && (len(v.ModalSurfaces) > 0 || len(v.NoModalSurface) > 0) {
			t.Errorf("%v is a LineCommand and also declares a screen or a reason", v.Path)
		}
	}
}

// NoModalSurface is a note for verbs typable on no UI's command line. On a
// verb typable somewhere it would be the free-text excuse the rule replaces.
func TestNoModalSurfaceOnlyForVerbsTypableNowhere(t *testing.T) {
	for _, v := range Verbs {
		if len(v.NoModalSurface) > 0 && v.CmdlineSurfaces&(TUI|WebUI) != 0 {
			t.Errorf("%v is typable on %v's command line, so it needs a screen (or screenGaps), not a NoModalSurface reason",
				v.Path, surfaceList(v.CmdlineSurfaces&(TUI|WebUI)))
		}
	}
}

// surfaceList names the UI surfaces in s, for messages.
func surfaceList(s Surface) string {
	var out []string
	if s&TUI != 0 {
		out = append(out, "TUI")
	}
	if s&WebUI != 0 {
		out = append(out, "WebUI")
	}
	return strings.Join(out, "|")
}

// A zero entry is listed but lacks nothing, and must not pass as an
// exemption (minor 2): the verdict test skips listed verbs.
func TestScreenGapsRuleRefusesZeroEntry(t *testing.T) {
	verbs := []VerbSpec{{Path: []string{"x"}, CmdlineSurfaces: CLI,
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: "r"}}}}
	if p := checkScreenGaps(verbs, map[string]Surface{"x": 0}); len(p) == 0 {
		t.Fatal("a zero entry passed")
	}
	if p := checkScreenGaps(verbs, map[string]Surface{}); len(p) != 0 {
		t.Fatalf("a verb typable nowhere and answered on both surfaces needs no entry: %v", p)
	}
}

// A verb typable on no UI and with no screen answers for TUI and WebUI one by
// one: by NoModalSurface, or by a screenGaps entry when a screen could be built.
func TestScreenGapsRuleForAVerbTypableNowhere(t *testing.T) {
	bare := VerbSpec{Path: []string{"x"}, CmdlineSurfaces: CLI}
	half := VerbSpec{Path: []string{"x"}, CmdlineSurfaces: CLI,
		NoModalSurface: []NoScreen{{Surface: WebUI, Kind: Impossible, Why: "r"}}}
	withScreen := VerbSpec{Path: []string{"x"}, CmdlineSurfaces: CLI,
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/x.go:XModal"}}}
	typableOnTUI := VerbSpec{Path: []string{"x"}, CmdlineSurfaces: CLI | TUI}
	cases := []struct {
		name string
		v    VerbSpec
		gaps map[string]Surface
		ok   bool
	}{
		{"no answer, not listed", bare, map[string]Surface{}, false},
		{"no answer, listed for one surface", bare, map[string]Surface{"x": TUI}, false},
		{"no answer, listed for both", bare, map[string]Surface{"x": TUI | WebUI}, true},
		{"one surface answered, the other not listed", half, map[string]Surface{}, false},
		{"one surface answered, the other listed", half, map[string]Surface{"x": TUI}, true},
		{"listed for the surface it answers", half, map[string]Surface{"x": TUI | WebUI}, false},
		// A verb with a screen keeps the rule it had: a verdict, not one per surface.
		{"a screen on one surface", withScreen, map[string]Surface{}, true},
		// So does a verb typable on one UI: its gap there is the typable rule's,
		// and the other surface is not asked.
		{"typable on the TUI, listed there", typableOnTUI, map[string]Surface{"x": TUI}, true},
	}
	for _, c := range cases {
		p := checkScreenGaps([]VerbSpec{c.v}, c.gaps)
		if got := len(p) == 0; got != c.ok {
			t.Errorf("%s: passed=%v, want %v (%v)", c.name, got, c.ok, p)
		}
	}
}
