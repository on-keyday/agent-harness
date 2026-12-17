// Package verb holds the single declaration of this project's command
// grammar: one VerbSpec per verb path, from which the CLI builds its FlagSet,
// the TUI parses, and the WebUI parses through the wasm bridge.
//
// It is deliberately BELOW package cli (see import_test.go): cli parses the
// board family itself, so cli imports verb and never the reverse.
//
// Parse only. What a surface DOES with a parsed Action -- stdout and an exit
// code, a tea.Cmd, a DOM update -- stays in that surface.
package verb

import (
	"flag"
	"fmt"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Surface is the set of front-ends a verb or option is reachable from.
// Which surfaces a verb appears on is part of the declaration, not an
// invariant over it: `trsf` is TUI-only and `board` is CLI-only, both on
// purpose.
type Surface uint8

const (
	CLI Surface = 1 << iota
	TUI
	WebUI
)

// Has reports whether s includes every bit of want.
func (s Surface) Has(want Surface) bool { return s&want == want }

// Action is what a parsed command becomes. Actions live above the surfaces,
// because the CLI, the TUI and the WebUI all reach the same operation and
// only differ in what they do with it -- and every one of them is generated
// from the declaration now, in actions_gen.go, so a field and the code that
// fills it cannot disagree.
//
// The marker is EXPORTED because surface-local actions live in their own
// packages -- tui's ClearAction and QuitAction cannot implement an unexported
// method declared here.
type Action interface{ IsAction() }

// ActionMarker is embedded by every action type to satisfy Action.
type ActionMarker struct{}

// IsAction marks the embedding type as an Action.
func (ActionMarker) IsAction() {}

// ArgType names how a positional is validated.
type ArgType int

const (
	ArgString ArgType = iota
	ArgTaskID         // 32 hex
	ArgTopic
	ArgUint
)

// Arg is one positional argument.
type Arg struct {
	Name     string
	Type     ArgType
	Variadic bool // absorbs the rest; only valid as the last Arg

	// Optional is a fixed position that may be omitted. Unlike Variadic it
	// keeps its index, so a verb can take two of them: `git diff [base]
	// [target]` counts revisions the way git does -- none, one, or two -- and
	// each lands in its own field rather than being interpreted from a slice.
	// Every Optional must follow the required ones.
	Optional bool

	// WidensIfUnset marks a positional whose ABSENCE makes a DESTRUCTIVE
	// operation cover more. `prune <task-id>...` is the case: naming ids
	// narrows the sweep to those tasks, and naming none forgets every
	// terminal task older than the default.
	//
	// Breadth alone is not the trigger. `grid` with no ids shows every live
	// session and that is the useful default -- it opens a viewer and destroys
	// nothing, so making an operator type a cutoff for it would be a tax with
	// no accident behind it. What this marks is a bare verb that TAKES
	// something away.
	//
	// Flag.WidensIfUnset says the same thing for a flag, and exists because
	// `board purge --seq` cost two live messages when the flag went unread.
	// This is the other half: there the value was dropped, here it was never
	// typed. A positional carrying it must appear in an AtLeastOne group, so
	// the widest form has to be asked for -- TestWidestFormIsNeverTheBareOne
	// requires it.
	WidensIfUnset bool

	// OneOfArg restricts a positional to a vocabulary, the way Flag.OneOf
	// does for a flag. `diag on|off` is the case: the word IS the request,
	// and a third word has to be refused at the parse rather than fall
	// through to a toggle nobody asked for.
	OneOfArg []string

	// Default is the value an OPTIONAL positional takes when it is omitted.
	// `ssh-gateway start` on the TUI and `ssh-gateway --listen` on the CLI
	// mean the same address, and it lived twice -- as the flag's Default here
	// and as a fallback inside a hand-written TUI parser. One of those two
	// was going to move.
	Default string

	// MaxCount caps a variadic positional. Zero means unbounded. `board
	// subscribers` takes at most one topic and `git diff` at most two
	// revisions -- both were `if len(b.Args) > N` inside a Build, which is a
	// count the declaration already knew.
	MaxCount int

	// Surfaces narrower than the verb's requires a reason: `file push` takes
	// one fewer positional in a browser, which has no local path to name.
	CmdlineSurfaces Surface
	SurfaceReason   string

	// Field is the Action field this positional lands in. Empty means the
	// generator skips it, which is how a verb whose Build interprets its
	// positionals (git counts revisions its own way) opts out.
	Field string
}

// FlagType names a flag's value type.
type FlagType int

const (
	FlagBool FlagType = iota
	FlagString
	FlagUint
	FlagUint64
	FlagDuration
)

// Flag is one option.
type Flag struct {
	Name string

	// Aliases are additional spellings for THIS flag. Declared explicitly and
	// never inferred from spelling: `session send` registers --enter (append a
	// carriage return) and -e (interpret backslash escapes) as two independent
	// flags, while `session new` binds --detach and -d to one variable and
	// `git diff` does the same for --staged and --cached. Pairing short with
	// long by shape would merge the first pair and inject a spurious Enter
	// into a live PTY.
	Aliases []string

	Type    FlagType
	Default any

	// Help is what `<verb> -h` prints beside this flag, on all three surfaces:
	// VerbSpec.HelpBlock renders it and the answer to -h is built from that.
	//
	// It reached no operator until then — `--help` rendered UsageLines() alone
	// and nothing called the flag package's PrintDefaults, so the string went
	// only to the FlagSet (which needs a usage argument) and to the generated
	// Action field's doc comment. That was never a decision: the hand-written
	// usage the generated one replaced printed a synopsis of flag NAMES too, so
	// nothing was dropped when it was generated. What it cost was visible in
	// table.go, where two dozen Notes lines began with a flag name because an
	// author who wanted a flag explained found that Help did not show and wrote
	// it into Notes instead — a flag's prose in two places, the copy beside the
	// flag being the unread one. Those lines are folded back in here.
	//
	// So: prose about THIS flag belongs here. Prose about how it combines with
	// another flag, or what the verb does, belongs in Notes, which prints above
	// the flag list and in the full listings where this does not.
	Help string

	// Custom supplies a flag.Value for options the stdlib types cannot carry:
	// --agent-arg accumulates one entry per occurrence, and --scope-for parses
	// and merges on every Set so an overlapping capability list is refused at
	// the flag rather than one round trip later. New() returns a fresh value
	// per FlagSet; Get() reads it back after parsing.
	Custom *CustomValue

	// Resolve names the tiers consulted when the flag is absent, in order.
	// The CLI reads flag > env > workspace config; the TUI and WebUI supply a
	// surface context instead (the TUI's defaultRepo, the WebUI's dropdowns).
	// Declared here because all three had their own version of this ladder.
	Resolve []Tier

	// WidensIfUnset marks a flag whose ABSENCE makes the operation cover more.
	// `board purge <topic> --seq N` -- the line the help text printed -- left
	// --seq at its zero value, which is the whole-topic form, and destroyed
	// two messages on a live board. Stated here so the property lives with the
	// flag instead of in a comment beside the parser.
	WidensIfUnset bool

	CmdlineSurfaces Surface
	SurfaceReason   string

	// Field is the Action field this flag lands in. The generator writes both
	// the struct field and the assignment, so the two cannot disagree -- the
	// seam where `ls --filtered` had no field to land in and `agent wait
	// --timeout` lost its default to a type mismatch.
	//
	// Empty means the flag is not carried into the Action by the generator.
	// That is a real case (--hex names the default render mode) and it must be
	// spelled with FieldReason.
	Field       string
	FieldReason string

	// PresenceField carries whether the operator TYPED the flag, not its
	// value. `agent send --data ""` is an explicit empty body and a missing
	// --data is not, and the spawn flags whose zero value is meaningful
	// ("none" caps, "subtree" scope) need the same distinction so a resume
	// does not re-grant on a flag nobody passed.
	PresenceField string

	// PresenceAlso names a SECOND flag whose presence ORs into
	// PresenceField. --scope and --scope-for are one half of the authority:
	// naming either makes the scope explicit, and letting a lone --scope-for
	// ride the session default would write an authority half typed and half
	// inherited.
	PresenceAlso string

	// Required refuses the verb when the flag is absent. `board retract --seq`
	// is required because there is no whole-topic retract, unlike purge.
	Required bool

	// Convert names a package-level function that turns the flag's parsed
	// value into Field's type: func(string) (T, error), or func([]string)
	// (T, error) for a Custom list. It exists because --caps and --scope
	// carry a GRAMMAR, not a string, and that grammar lives in this package
	// (ParseCaps / ParseScope) rather than in the generator. Named as a
	// string so the declaration never imports the generator's output; the
	// compiler still checks the name and the signature, because the emitted
	// build calls it.
	//
	// The value is converted only when the operator typed the flag, so a
	// pointer field keeps "said nothing" distinct from "said none".
	Convert string

	// FieldType overrides the Go type the generator gives Field. A wire struct
	// wanting uint32 where the flag parses as uint is the whole use: without
	// it every consumer casts, and one that forgets reads a different number.
	FieldType string

	// OneOf restricts a string flag to a vocabulary. A value outside it is
	// refused with the list, rather than passed through to mean whatever the
	// consumer makes of it -- `forward tap --dir sideways` used to reach the
	// server.
	OneOf []string
}

// Rule is one cross-flag constraint together with the sentence saying why.
//
// The reason is not decoration. "--x11 is incompatible with --detach" leaves
// the operator guessing; "(a detached session has no client to host the X
// tunnel)" tells them what is actually wrong. Every one of these rules was a
// hand-written check with its reason in the message, and moving them to
// attributes dropped those sentences until this field existed to hold them.
type Rule struct {
	// Flags are the names the rule constrains. A name matching a POSITIONAL
	// rather than a flag counts as supplied when any positional was given:
	// `prune` needs either ids or --before, and one half of that choice is
	// not a flag.
	Flags []string
	// Reason is appended in parentheses. Optional: a group whose names say
	// it themselves does not need one.
	Reason string
}

// Requirement says that naming any of Flags needs Needs.
//
// A GROUP rather than one flag per entry, because `session send --rows 10
// --style` without --snapshot has two orphans and reporting one at a time
// makes the operator re-run to discover the next. It was a map before, whose
// iteration order is random -- so which orphan got named was arbitrary.
type Requirement struct {
	Flags  []string
	Needs  string
	Reason string
}

// Derived is one Action field computed from the whole Bound.
//
// From takes a Bound and returns the field's value, so the named function
// never mentions a generated type -- which is what keeps this package
// compiling when the generated file is absent, and therefore what lets the
// generator run at all.
type Derived struct {
	Field string
	Type  string
	From  string // package-level func(Bound) (Type, error)
}

// Modes turns a set of mutually exclusive bool flags into one string field.
type Modes struct {
	// Field is the Action field carrying the chosen name.
	Field string
	// Names are the flag names, which are also the values Field takes.
	Names []string
	// Default is the name when the operator picked none. It must be one of
	// Names: a mode flag that names the default still has to be writable,
	// which is why --hex exists at all.
	Default string
}

// CustomValue is a flag whose value type the stdlib does not cover.
type CustomValue struct {
	New func() flag.Value
	Get func(flag.Value) any
}

// Tier is one step of a flag's fallback ladder.
type Tier struct {
	// Env names an environment variable; SurfaceContext takes the value the
	// calling surface injected under the flag's own name. Exactly one is set.
	Env            string
	SurfaceContext bool
	// Workspace names a key in .harness/config, resolved by the caller because
	// the file is read once per process and this package parses only.
	Workspace string
}

// Trailing describes free-form words after the positionals. Non-nil means the
// verb CANNOT permute: a '-'-leading word is indistinguishable from a flag, so
// flags must precede the text.
type Trailing struct {
	Name   string
	Reason string

	// Field is the Action field the joined text lands in; FieldArgs is the one
	// the word list lands in. A verb reads whichever it means.
	Field     string
	FieldArgs string

	// Required refuses an empty tail. Sending nothing is a mistyped command,
	// not a no-op send.
	Required bool

	// UnlessFlag lifts Required when the named flag is set: the verb then has
	// other work to do, so an empty tail is no longer a mistype.
	// `session send --resize 45x200 --snapshot <id>` sizes, forces a repaint
	// and captures it in one call, typing nothing.
	UnlessFlag string

	// JoinWhen names a bool flag that collapses the tail into ONE word.
	// `exec --shell` is the case: the operator asked for shell
	// interpretation, so those words were never an argv to preserve, and
	// joining them anywhere else would lose the boundaries the runner needs.
	JoinWhen string

	// List keeps the tail as separate words in Bound.TrailArgs instead of only
	// joining it into Bound.Trail. `exec <task-id> -- <cmd> [args...]` hands
	// the runner an argv, and joining it would lose the word boundaries the
	// runner needs; `session send` wants the joined text instead. Both forms
	// are always populated, so a Build takes whichever it means.
	List bool

	// AfterSeparator means a literal `--` MAY introduce the tail, and that
	// anything before it is still positional. The separator is optional: the
	// CLI's exec required it and the TUI's did not, so accepting both is a
	// widening that reconciles them. Without this flag the tail simply starts
	// once the declared positionals are satisfied.
	AfterSeparator bool
}

// ModalSurface is one place a verb's capability is reachable without typing
// it. At names the entry point so a reader can jump straight to it:
// "tui/conns.go:ConnsModal" for a Go symbol, "webui/index.html#conns-modal"
// for a page element. A bare bitmask would only say "somewhere".
//
// HOW TO TELL whether a TUI action belongs here, because "there is a file
// named after the verb" is not the test and answering it that way produced two
// wrong rows on the first pass:
//
//	grep -rl DoThing tui/*.go        # who calls it
//
// Called only from dispatch.go, the action is the TUI's COMMAND LINE running
// the verb — that is CmdlineSurfaces and it is already recorded. Called from
// app.go, a modal, or a keybinding, the capability is reachable without typing
// the verb, and that is this field. DoExecRun and DoServerDialRunner look like
// TUI surfaces by their filenames and are cmdline-only by this test;
// DoExecRunList in the same file is not.
type ModalSurface struct {
	Surface Surface
	At      string
}

// NoScreenKind is why a surface has no screen of a verb's own.
type NoScreenKind uint8

const (
	// Impossible: that surface cannot perform the verb's operation. Why says
	// what stops it, in terms of the surface (its connection, its process),
	// never the verb's audience or how often it is used.
	Impossible NoScreenKind = iota + 1
	// OtherForm: the surface performs it, in another shape, on a screen that
	// is there for something else. At names that screen.
	OtherForm
)

func (k NoScreenKind) String() string {
	switch k {
	case Impossible:
		return "Impossible"
	case OtherForm:
		return "OtherForm"
	}
	return fmt.Sprintf("NoScreenKind(%d)", uint8(k))
}

// NoScreen is one NoModalSurface answer (TestNoModalSurfaceAnswersAreWellFormed).
type NoScreen struct {
	// Surface is TUI, WebUI, or both for an Impossible that holds for both.
	Surface Surface
	Kind    NoScreenKind
	// Why is required for Impossible. For OtherForm it is optional: how the
	// form differs from the verb.
	Why string
	// At is required for OtherForm and refused for Impossible. It is spelled
	// and checked as ModalSurface.At is.
	At string
}

// MCPEffect is a tool's declared side effect. It fills the MCP
// readOnlyHint/destructiveHint annotations and is what `--read-only` filters
// on: the table already knows which verbs take something away, so the answer
// lives with the declaration instead of in the server.
type MCPEffect string

const (
	MCPRead  MCPEffect = "read"
	MCPWrite MCPEffect = "write"
)

// MCPTool is one verb's exposure as an MCP tool. Its name is the path joined
// with "_" and nothing else: MCP's tool-name grammar is [A-Za-z0-9_-], and a
// path that cannot be a name is a declaration to fix, not an override to add.
type MCPTool struct {
	// SideEffect is MCPRead or MCPWrite. It decides the annotations and whether
	// a --read-only server offers the tool. A verb that always can write -- the
	// server's state, or a file on this machine (file pull) -- is MCPWrite.
	SideEffect MCPEffect

	// WriteFlags are the flags whose presence makes an MCPRead verb write:
	// `record get -o` writes a local file. A --read-only server lists the verb
	// with these flags omitted and refuses them; any other server lists it
	// whole, not read-only.
	WriteFlags []string

	// Omit lists flags the tool's schema leaves out, and Fixed the tokens every
	// tool call passes ahead of the caller's arguments. Both exist for ONE
	// reason, which Why states: a verb that is a single request/response with
	// some flag set (or unset) would otherwise stream, block or take this
	// process's terminal -- `conns --follow` streams, `session new` without -d
	// attaches the terminal. A call naming an omitted flag is refused as an
	// unknown argument, as a flag the verb never had.
	Omit  []string
	Fixed []string
	Why   string
}

// VerbSpec is one verb path's whole grammar.
type VerbSpec struct {
	Path []string

	// CmdlineSurfaces is where this verb can be TYPED: the CLI's argv, the
	// TUI's command line, the WebUI's. It is reachability through the verb
	// machinery and nothing else.
	//
	// It was called Surfaces, and the name over-promised: a reader takes
	// "Surfaces: CLI" to mean the feature exists only on the CLI, and that is
	// how `conns` came to be described as CLI-only in a design discussion while
	// tui/conns.go's ConnsModal sat in the tree. The table said where the verb
	// dispatches; the reader heard where the feature lives. ModalSurfaces below
	// carries the other half, and the name here now refuses the wider reading.
	CmdlineSurfaces Surface

	// ModalSurfaces records where this verb's capability ALSO exists as a
	// surface's own UI -- a TUI modal, a WebUI panel -- reached by a keystroke
	// or a click rather than by typing the verb. Empty means "no such surface
	// is known", which is not the same as "none exists": nothing here can
	// detect an undeclared one. What the declarations buy is that they are
	// greppable, and that ModalSurfaceEntryPointsExist fails when one rots.
	ModalSurfaces []ModalSurface

	// NoModalSurface is the OTHER answer, and it exists because an empty
	// ModalSurfaces could not tell "nobody has looked" from "looked, and there
	// is none". Those are different facts and the second one is a result worth
	// keeping: it is what stops the next reader repeating the search, and what
	// stops them concluding a surface exists merely because the row is blank.
	//
	// It answers for TUI and WebUI one by one, each as Impossible (what stops
	// it) or OtherForm (where that surface does it); a surface where a screen
	// could be built and is not is listed in the test's screenGaps instead.
	// Empty alongside an empty ModalSurfaces means nobody has checked yet —
	// which TestEveryVerbHasASurfaceVerdict refuses, so that state cannot
	// survive a commit. It was one free sentence, and 27 rows carried the same
	// one, which said that no screen existed and not why.
	NoModalSurface []NoScreen

	// LineCommand marks a command of the command line itself (quit, help,
	// refresh, …): it acts on the line or the program hosting it, so there is
	// no capability to put on a screen. It is the only exception to "typable
	// on a UI's command line ⇒ a ModalSurfaces row for that UI"
	// (TestTypableOnAUIMeansAScreenThere); NoModalSurface answers only for
	// verbs typable on no UI's command line, where that rule does not apply.
	LineCommand bool

	// MCP, when non-nil, is this verb's tool declaration. Every verb with a CLI
	// surface carries either MCP or MCPNotATool, and
	// TestEveryCLIVerbHasAnMCPVerdict refuses one with neither or both. It is a
	// pointer so "declared" can be told from "forgotten".
	//
	// The generator carries this field into no generated code: the parse it
	// already emits is what an MCP tool call reuses. Declaring it here is what
	// keeps the tool surface a property of the table rather than a list in the
	// MCP server.
	MCP *MCPTool

	// MCPNotATool is the other answer, for the reason NoModalSurface exists:
	// "we looked, and it cannot be one" is a result worth keeping. Non-empty
	// means the verb is NOT a tool and says why. The admissible reasons are
	// structural -- it streams or serves until interrupted, it owns this
	// process's terminal or stdin, or it is the MCP server -- never policy. A
	// verb that waits and then answers once IS a tool: calls overlap and can
	// be cancelled.
	MCPNotATool string

	// Sends lists the TaskControl kinds this verb's body may send, whatever its
	// flags; empty for a verb that sends none. It is the one edge between a
	// verb and the server's capability knowledge that the table owns: which
	// bits each kind needs is authority's. The command-line dispatch and each
	// MCP call put it on the body's context (cli.WithExpectedKinds), and a body
	// that sends a kind not listed is refused before the request leaves.
	Sends []protocol.TaskControlKind

	Args     []Arg
	Flags    []Flag
	Trailing *Trailing

	// PathspecField is the Action field the trailing `-- <path>` lands in.
	PathspecField string

	// Pathspec means the verb accepts a trailing `-- <path>...`, peeled BEFORE
	// flags are read because Go's flag package consumes a bare "--" as its
	// end-of-flags marker and the path would silently vanish. The result
	// arrives in Bound.Pathspec, so a Build that accepts the path either way
	// (git file) can see both and refuse the ambiguous case.
	Pathspec bool

	// Action names the type this verb builds. The generator emits the struct
	// and the assignment; a verb whose fields are shared with another (session
	// snapshot and session await-idle both build SessionAction) names the same
	// type and the generator unions their fields.
	Action string

	// ExtraFields are Action fields the PARSE does not fill: each surface sets
	// them after Build. `git diff <task-id>` is the case -- the id sits between
	// the family word and the sub-verb, so every surface peels it before the
	// shared parse and writes it back afterwards. Declared here so the
	// generated struct has somewhere for it to go.
	ExtraFields map[string]string // field name -> Go type

	// Const carries values that are fixed per verb rather than parsed --
	// SessionAction.Sub is "snapshot" for one path and "await-idle" for
	// another. Generated as literal assignments.
	Const map[string]string

	// Modes is a group of bool flags naming ONE choice out of several --
	// `forward tap --hex|--text|--raw|--json` is the case. Declared rather
	// than written as four bool fields plus a hand-rolled count, because the
	// consumer wants the chosen name and every hand-rolled version of this
	// spelled the exclusivity check again.
	Modes *Modes

	// Derived are Action fields computed from the WHOLE Bound rather than
	// from one flag. `grid`'s scope mode is the case: it falls out of --under,
	// --descendants and the positionals together, and no per-flag hook sees
	// all three.
	Derived []Derived

	// Validate is the residue: rules no attribute expresses. It runs on Bound
	// AFTER the declarative checks and BEFORE the Action is built, which is
	// what keeps this file free of the generated types -- and therefore able
	// to compile when the generated file is absent, so the generator can run.
	Validate func(Bound) error

	// Exclusive lists flag groups where naming more than one is refused.
	Exclusive []Rule
	// ExactlyOne lists groups where naming exactly one is required.
	ExactlyOne []Rule
	// AtLeastOne lists groups where naming none is refused.
	AtLeastOne []Rule
	// Requires lists flags that cannot be used without another one.
	Requires []Requirement

	// MinArgs refuses a verb whose variadic positional came back empty:
	// `exec kill` and `forward kill` with no id are mistyped lines, not
	// requests to kill nothing.
	MinArgs int

	// Notes is the prose a synopsis cannot carry: what the verb is FOR, what
	// it is not to be confused with, what its flags mean together. One line
	// per entry, printed under the generated usage line.
	//
	// It lives here rather than in a surface's help text because that is
	// where it drifted: harness-cli's usage() described `--caps ... default
	// all` for a year after the declaration flipped the default to none, and
	// the completeness test could not see it -- a test that checks every verb
	// is MENTIONED cannot check what the mention says.
	//
	// The synopsis itself is never written here. Usage() derives it from
	// Flags and Args, so a flag added to the table appears in the help
	// without anyone editing prose.
	Notes []string

	// SurfaceNotes are notes for ONE surface: what this verb does when typed
	// there, when that differs. `file pull` writes a local path on the CLI and
	// opens a browser download in the WebUI; `forward kill` has to say, in the
	// WebUI only, that STARTING a socket-bound forward is CLI/TUI-only.
	//
	// It exists so that prose does not have to leave the table to be
	// surface-specific. It did leave: the TUI kept a tuiVerbHelp map of exactly
	// these sentences, and the WebUI kept the whole command list by hand in two
	// files — where `--via <cid>` outlived the flag taking a runner identity.
	// Both then needed a completeness test to check the restatement still
	// covered every verb, and a test that checks agreement between a
	// declaration and a copy of it is the tell that there is a copy.
	//
	// Mirrors how Flag and Arg already carry CmdlineSurfaces: For(s) merges the
	// matching entries into Notes, so every surface's help generator sees one
	// list and cannot pick the wrong one.
	SurfaceNotes map[Surface][]string

	// WebUIDispatch says how the WebUI's command input reaches this verb.
	//
	// The CLI and TUI dispatch through generated Go interfaces, so their wiring
	// cannot drift from the declaration. The WebUI's runs through JS, and it
	// held this as a hand-written RUNCMD_DISPATCH map kept honest by three
	// assertions plus a page-local exception list that had to be edited in two
	// places — a tax paid during the change that moved the help here, by
	// updating the test's copy of that list and not the page's.
	WebUIDispatch WebUIDispatch

	Examples []string

	// narrowedFor records which surface For() produced this spec for, so
	// BuildFunc can pick the matching generated build. Unexported: it is
	// bookkeeping, not part of the declaration.
	narrowedFor string
}

// BuildFunc returns the generated build for this verb.
//
// There is no hand-written alternative any more. A Build field existed while
// the migration ran, and it was the last place where the Action's shape and
// the code filling it could disagree -- so it is gone rather than kept as an
// escape hatch: a hatch is where the next divergence would live. What does
// not generate is DECLARED instead -- Convert for a flag whose value carries
// a grammar, Derived for a field computed from the whole line, Validate for a
// rule about values -- and none of those name a generated type, which is what
// lets this package compile when the generated file is absent and therefore
// lets the generator run.
func (v VerbSpec) BuildFunc() func(Bound) (Action, error) {
	// Keyed by (path, surface): a positional the declaration narrows away
	// shifts every index after it, so `file push` writes b.Args[2] into
	// RemoteDst on the CLI and b.Args[1] on the WebUI, which has no local path.
	// The narrowed spec remembers which surface it came from.
	if b, ok := generatedBuilds[v.FlagSetName()+"\x00"+v.narrowedFor]; ok {
		return b
	}
	// A spec that was never narrowed -- a test, or a caller that skipped For --
	// gets the build for the first surface this verb declares, in CLI, TUI,
	// WebUI order. Defaulting to CLI alone left `workspace apply` (TUI-only)
	// with no build at all, which reads as a verb nobody wired.
	for _, sf := range []struct {
		s    Surface
		name string
	}{{CLI, "cli"}, {TUI, "tui"}, {WebUI, "webui"}} {
		if !v.CmdlineSurfaces.Has(sf.s) {
			continue
		}
		if b, ok := generatedBuilds[v.FlagSetName()+"\x00"+sf.name]; ok {
			return b
		}
	}
	return nil
}

// Bound is a parsed command before Build: the neutral form the wasm bridge
// hands to JS, so no per-action marshaller is needed.
type Bound struct {
	Path  []string
	Args  []string
	Flags map[string]any
	Set   map[string]bool // flags the caller actually supplied
	Trail string

	// Pathspec is whatever followed `--`, joined with spaces. Empty when the
	// verb does not take one or none was given.
	Pathspec string

	// TrailArgs is the trailing tail as separate words; Trail is the same
	// words joined. A verb that hands an argv onward reads TrailArgs.
	TrailArgs []string

	// Custom holds the parsed values of Custom flags, by canonical name.
	Custom map[string]any
}

// Str returns a string flag's value.
func (b Bound) Str(name string) string {
	v, _ := b.Flags[name].(string)
	return v
}

// Bool returns a bool flag's value.
func (b Bound) Bool(name string) bool {
	v, _ := b.Flags[name].(bool)
	return v
}

// FlagSetName is the name a verb's FlagSet carries, and the key the alias
// guard matches a legacy FlagSet by.
func (v VerbSpec) FlagSetName() string {
	out := ""
	for i, p := range v.Path {
		if i > 0 {
			out += " "
		}
		out += p
	}
	return out
}

// ErrorHandling is re-exported so callers need not import flag for the one
// argument NewFlagSet takes: the CLI wants ExitOnError, the TUI
// ContinueOnError with a discarded writer.
type ErrorHandling = flag.ErrorHandling

// WebUIDispatch is how one verb reaches its implementation from the WebUI's
// command input. Exactly one of Fn or (Cache, Stale) is set.
type WebUIDispatch struct {
	// Fn is the name of the function the page calls: a harness bridge export
	// by default, or one the PAGE itself owns when Local is set.
	Fn string

	// Local marks an Fn the page implements rather than the wasm bridge —
	// `preview` opens a panel, `refresh` re-polls, `session stream attach`
	// opens the chat. Declared rather than listed on the JS side, because the
	// list of exceptions lived in two files and they disagreed.
	Local bool

	// Cache and Stale describe a verb answered from the last snapshot poll
	// instead of a call: Cache names the page field, Stale is what the operator
	// is told the data's age is. `forward ls` and `forward tap` read the
	// forwards the snapshot already carries.
	Cache string
	Stale string
}

// IsZero reports whether this verb declares no WebUI dispatch at all, which is
// correct for a verb the WebUI cannot type and a declaration gap for one it can.
func (d WebUIDispatch) IsZero() bool {
	return d.Fn == "" && d.Cache == "" && d.Stale == ""
}
