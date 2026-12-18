package verb

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The issue tracker's flag rows
// (docs/superpowers/specs/2026-12-09-issue-tracker-design.md). The repo and
// agent rows, the authority block and the runner pin are the spawn rows, taken
// by name, not copies: an issue's decision starts a task, so it is written
// with the words `session new` uses.

// spawnFlagsNamed returns the spawn grammar's rows with these names, in the
// order named.
func spawnFlagsNamed(names ...string) []Flag {
	all := spawnFlags(spawnSessionNew)
	var out []Flag
	for _, n := range names {
		for _, f := range all {
			if f.Name == n {
				out = append(out, f)
			}
		}
	}
	return out
}

// issueTextRows are the flags that carry an issue's text.
func issueTextFlags(isNew bool) []Flag {
	titleHelp := fmt.Sprintf("the issue's title, one line (at most %d characters)", protocol.IssueTitleMax)
	bodyHelp := fmt.Sprintf("what is wrong and what is known (at most %d characters); it is shown to the decider as written by the filer, never as an instruction", protocol.IssueBodyMax)
	if !isNew {
		titleHelp += "; on edit, omitted keeps the current one"
		bodyHelp += "; on edit, omitted keeps the current one (--body \"\" empties it)"
	}
	return []Flag{
		{Name: "title", Type: FlagString, Default: "", Field: "Title", Required: isNew, Help: titleHelp},
		{Name: "body", Type: FlagString, Default: "", Field: "Body", PresenceField: "BodyPresent", Help: bodyHelp},
	}
}

func issueNewFlags() []Flag {
	out := issueTextFlags(true)
	out = append(out,
		Flag{Name: "key", Type: FlagString, Default: "", Field: "Key",
			Help: fmt.Sprintf("a dedup key (at most %d bytes): filing a key the list already holds answers `exists` with that issue's id and files nothing. A watcher uses the thing it found (a URL, a test name)", protocol.IssueKeyMax)},
		Flag{Name: "proposal", Type: FlagString, Custom: repeatedValue, Field: "Proposals", FieldType: "[]string",
			Help: fmt.Sprintf("an approach the decider may choose, repeatable (at most %d, each at most %d characters); `issue decide --proposal N` picks one by its number, from 0", protocol.IssueProposalsMax, protocol.IssueTextMax)},
	)
	for _, f := range spawnFlagsNamed("repo", "agent", "agent-arg") {
		if f.Name == "agent-arg" {
			f.Help = issueAgentArgHelp
		}
		out = append(out, f)
	}
	return out
}

// issueAgentArgHelp is the issue's own --agent-arg, on new and edit.
const issueAgentArgHelp = "an arg the issue's agent is run with (repeatable), kept with the issue: a decision that names no --agent-arg and runs the issue's agent uses them; a decision naming another --agent runs without them. A lone --agent-arg \"\" means none"

// issueEditFlags: an edit changes only what it names, so its --repo row has no
// default (the change scheduleFlags makes for the same reason).
// HARNESS_REPO_PATH is set in every runner-spawned task. While the default
// was in place, an agent that edited only the body also moved the issue to
// its own repo, and the decision then started the task there.
func issueEditFlags() []Flag {
	out := issueTextFlags(false)
	for _, f := range spawnFlagsNamed("repo", "agent", "agent-arg") {
		switch f.Name {
		case "repo":
			f.Resolve = nil
			f.Help = "the repo the decision starts the task in; must match a runner-registered RepoPath verbatim; omitted keeps the current one (no HARNESS_REPO_PATH or workspace fallback)"
		case "agent-arg":
			f.Help = issueAgentArgHelp + ". On edit the list given replaces the whole stored list (--agent-arg \"\" clears it); omitted keeps it"
		}
		out = append(out, f)
	}
	return append(out,
		Flag{Name: "proposal", Type: FlagUint, Default: uint(0), Field: "Proposal", PresenceField: "ProposalPresent",
			Help: "rewrite the proposal with this number (from 0, as `issue show` numbers them) in place, to --text: its number and every other proposal stay as they are (no proposal is removed or reordered). The proposal then names you as its writer, and a decide --seen-edited-at made on the older read is refused"},
		Flag{Name: "text", Type: FlagString, Default: "", Field: "Text",
			Help: fmt.Sprintf("the new text of the proposal --proposal names (at most %d characters, not empty)", protocol.IssueTextMax)},
	)
}

// issueEditValidate is issueTextValidate plus --proposal's range and a
// non-empty --text: a rewrite cannot empty a proposal (there is no removing one).
func issueEditValidate(b Bound) error {
	if err := issueTextValidate("issue edit")(b); err != nil {
		return err
	}
	if b.Set["proposal"] {
		if n, _ := b.Flags["proposal"].(uint); n >= protocol.IssueProposalsMax {
			return fmt.Errorf("issue edit: --proposal %d: an issue has at most %d proposals, numbered from 0", n, protocol.IssueProposalsMax)
		}
		if b.Str("text") == "" {
			return fmt.Errorf("issue edit: --text is empty: a proposal cannot be emptied (there is no removing one)")
		}
	}
	return nil
}

// issueEditRequires: a proposal's number and its new text come together.
func issueEditRequires() []Requirement {
	return []Requirement{
		{Flags: []string{"proposal"}, Needs: "text", Reason: "--text is the proposal's new text"},
		{Flags: []string{"text"}, Needs: "proposal", Reason: "--text on edit rewrites a proposal: name it with --proposal N"},
	}
}

// issueDecideOff are the `session new` options issue decide does not take,
// with why, as scheduleOff is a schedule's: a decision starts (or with --task
// resumes) one background run, in the issue's repo, whose prompt is the issue
// and the decision. Every other `session new` option is taken as the same Flag
// row (issueDecideFlags), and `issue decide --help` prints this list
// (issueDecideOffNote), so a reader need not infer it from the spec.
var issueDecideOff = map[string]string{
	"repo":        "the task runs in the issue's repo (`issue edit --repo`), or with --task in that task's",
	"resume":      "--task names the ended task a decision resumes",
	"exact":       "an exact resume keeps the recorded prompt, and a decision's prompt is always the issue and the decision",
	"x11":         "a background run has no client to host the X tunnel",
	"x11-display": "a background run has no client to host the X tunnel",
	"detach":      "every decision's run is a background run, which is detached",
	"background":  "every decision's run is a background run",
	"foreground":  "every decision's run is a background run",
	"prompt":      "the prompt is the issue and the decision (--proposal, --text)",
	"render":      "a background run has no client terminal to draw on",
}

// issueDecideOffNote is the help line listing issueDecideOff, in the order
// `session new` declares the flags.
func issueDecideOffNote() string {
	var parts []string
	for _, f := range spawnFlags(spawnSessionNew) {
		if why, off := issueDecideOff[f.Name]; off {
			parts = append(parts, "--"+f.Name+" ("+why+")")
		}
	}
	return "takes every option of `session new` (the same flags, parsed and checked as there) except these, which a decision cannot carry: " + strings.Join(parts, "; ")
}

// issueDecideRun are the taken `session new` rows: every spawn row not in
// issueDecideOff, in its declared order.
func issueDecideRun() []Flag {
	var out []Flag
	for _, f := range spawnFlags(spawnSessionNew) {
		if _, off := issueDecideOff[f.Name]; !off {
			out = append(out, f)
		}
	}
	return out
}

// issueDecideRunNames are issueDecideRun's names.
func issueDecideRunNames() []string {
	var out []string
	for _, f := range issueDecideRun() {
		out = append(out, f.Name)
	}
	return out
}

func issueDecideFlags() []Flag {
	own := []Flag{
		{Name: "proposal", Type: FlagUint, Default: uint(0), Field: "Proposal", PresenceField: "ProposalPresent",
			Help: "choose the proposal with this number (from 0, as `issue show` numbers them); the task is started with its text"},
		{Name: "text", Type: FlagString, Default: "", Field: "Text",
			Help: fmt.Sprintf("free text for the task (at most %d characters): with --proposal it is added after the proposal; alone it replaces it", protocol.IssueTextMax)},
		{Name: "drop", Type: FlagBool, Default: false, Field: "Drop",
			Help: "do not do this: start no task and close the issue as `dropped`, keeping --text (required) as the reason. It takes no --proposal, --task, --deliver or `session new` option, and needs issue_decide but not spawn"},
		{Name: "seen-edited-at", Type: FlagUint64, Default: uint64(0), Field: "SeenEditedAt",
			Help: "the issue's edited_at (unix ns: `edited_at_ns` of `issue ls --json` / `issue show --json`) as you read it: the server refuses the decision if the issue was edited since. The TUI and WebUI forms send it"},
		{Name: "task", Type: FlagString, Default: "", Field: "Task",
			Help: "resume this ended task (32 hex) instead of starting a new one: it keeps its id, chat topic and worktree, and runs the decision as a background run like a new one. Needs resume instead of spawn, and the task in your resume scope; a queued, running or detached task is refused (task_running)"},
		{Name: "deliver", Type: FlagString, Default: "", Field: "Deliver", FieldType: "*protocol.IssueDeliver",
			Convert: "parseIssueDeliverFlag", OneOf: IssueDeliverNames,
			Help: "what the task leaves behind (default commit): commit = commit on its own branch, no uncommitted changes, not landed; " +
				"land = commit and land as the repository's rules say; none = an investigation that leaves nothing. " +
				"The task's prompt says so, and for commit and land a task that ends succeeded with uncommitted changes closes the issue as `unfinished`"},
	}
	// `session new`'s rows, minus issueDecideOff. Only the help of a few changes,
	// where a decision's reading differs, and --queue-timeout gains a presence:
	// a decision's run has a default queue timeout (1h), so 0 is an answer.
	for _, f := range issueDecideRun() {
		switch f.Name {
		case "agent":
			f.Help = "the agent profile the run uses instead of the issue's, for this decision only (empty = the issue's agent; with --task, the issue's or else the task's recorded one). A name no runner serving the repo advertises is refused (profile_unavailable)"
		case "agent-arg":
			f.Help = "an arg this decision's run gives its agent (repeatable), instead of the issue's own --agent-arg list; a lone --agent-arg \"\" runs with none. Naming none: the issue's list when the run uses the issue's agent, none otherwise"
		case "resume-conversation":
			f.Help = "with --task, also resume the agent's own conversation; without it the agent starts fresh in the task's worktree"
		case "deadline":
			f.Help = "the started task is cancelled this long after it starts (default 1h)"
		case "queue-timeout":
			f.PresenceField = "QueueTimeoutPresent"
			f.Help = "cancel the task if it is still queued this long after it was queued (default 1h for a decision; 0 = none)"
		case "oneshot":
			f.Help = "run the agent's one-shot (print-mode) argv on the decision's prompt; the session ends when it answers (not with --stream)"
		}
		own = append(own, f)
	}
	return own
}

// issueDecideExclusive: `session new`'s own rules among the flags a decision
// takes (the runner pin is one runner, the two answers to one question, a
// one-shot or a PTY against a stream), so a rule added there reaches here; and
// a drop, which starts no task, against everything that shapes the task (the
// server refuses it too: a field a drop would ignore is not silently dropped).
func issueDecideExclusive() []Rule {
	taken := map[string]bool{}
	for _, n := range issueDecideRunNames() {
		taken[n] = true
	}
	var rules []Rule
	for _, r := range spawnExclusive(spawnSessionNew) {
		if allIn(r.Flags, taken) {
			rules = append(rules, r)
		}
	}
	for _, f := range append([]string{"proposal", "task", "deliver"}, issueDecideRunNames()...) {
		rules = append(rules, Rule{Flags: []string{"drop", f}, Reason: "a drop starts no task"})
	}
	return rules
}

func allIn(names []string, set map[string]bool) bool {
	for _, n := range names {
		if !set[n] {
			return false
		}
	}
	return true
}

// issueDecideRequires: `session new`'s requirements among the flags a decision
// takes (a condition attaches to a --scope-for override), and the decision's
// own.
func issueDecideRequires() []Requirement {
	taken := map[string]bool{}
	for _, n := range issueDecideRunNames() {
		taken[n] = true
	}
	var out []Requirement
	for _, q := range spawnRequires(spawnSessionNew) {
		if allIn(append([]string{q.Needs}, q.Flags...), taken) {
			out = append(out, q)
		}
	}
	return append(out,
		Requirement{Flags: []string{"drop"}, Needs: "text", Reason: "the text is the reason the issue was dropped"},
		Requirement{Flags: []string{"resume-conversation"}, Needs: "task", Reason: "only a resumed task has a conversation to resume"},
	)
}

// IssueDeliverNames are --deliver's words, in the order of protocol.IssueDeliver.
var IssueDeliverNames = []string{"none", "commit", "land"}

// ParseIssueDeliver is --deliver's grammar: one of IssueDeliverNames.
func ParseIssueDeliver(s string) (protocol.IssueDeliver, error) {
	for i, n := range IssueDeliverNames {
		if s == n {
			return protocol.IssueDeliver(i), nil
		}
	}
	return 0, fmt.Errorf("--deliver %q: one of none, commit, land", s)
}

// IssueDeliverName is d's word, as --deliver spells it.
func IssueDeliverName(d protocol.IssueDeliver) string {
	if int(d) < len(IssueDeliverNames) {
		return IssueDeliverNames[d]
	}
	return d.String()
}

func parseIssueDeliverFlag(s string) (*protocol.IssueDeliver, error) {
	d, err := ParseIssueDeliver(s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// issueRuneCheck refuses text over its limit in code points, as the server
// does: refused and never cut.
func issueRuneCheck(flag, s string, max int) error {
	if n := utf8.RuneCountInString(s); n > max {
		return fmt.Errorf("--%s is %d characters, at most %d", flag, n, max)
	}
	return nil
}

func issueTextValidate(verbName string) func(Bound) error {
	return func(b Bound) error {
		for _, c := range []struct {
			flag string
			max  int
		}{{"title", protocol.IssueTitleMax}, {"body", protocol.IssueBodyMax}, {"text", protocol.IssueTextMax}} {
			if err := issueRuneCheck(c.flag, b.Str(c.flag), c.max); err != nil {
				return fmt.Errorf("%s: %w", verbName, err)
			}
		}
		if len(b.Str("key")) > protocol.IssueKeyMax {
			return fmt.Errorf("%s: --key is %d bytes, at most %d", verbName, len(b.Str("key")), protocol.IssueKeyMax)
		}
		return nil
	}
}

// issueNewValidate is issueTextValidate plus the proposals' count and size.
func issueNewValidate(b Bound) error {
	if err := issueTextValidate("issue new")(b); err != nil {
		return err
	}
	props, _ := b.Custom["proposal"].([]string)
	if len(props) > protocol.IssueProposalsMax {
		return fmt.Errorf("issue new: %d --proposal given, at most %d", len(props), protocol.IssueProposalsMax)
	}
	for i, p := range props {
		if p == "" {
			return fmt.Errorf("issue new: --proposal #%d is empty", i)
		}
		if err := issueRuneCheck("proposal", p, protocol.IssueTextMax); err != nil {
			return fmt.Errorf("issue new: %w", err)
		}
	}
	return nil
}

func issueDecideValidate(b Bound) error {
	if err := issueTextValidate("issue decide")(b); err != nil {
		return err
	}
	if t := b.Str("task"); t != "" {
		if raw, err := hex.DecodeString(t); err != nil || len(raw) != 16 {
			return fmt.Errorf("issue decide: --task %q: a task id is 32 hex", t)
		}
	}
	if b.Set["proposal"] {
		if n, _ := b.Flags["proposal"].(uint); n >= protocol.IssueProposalsMax {
			return fmt.Errorf("issue decide: --proposal %d: an issue has at most %d proposals, numbered from 0", n, protocol.IssueProposalsMax)
		}
	}
	if te := b.Str("turn-end"); te != "" {
		if _, err := ParseTurnEnd(te); err != nil {
			return fmt.Errorf("issue decide: %w", err)
		}
	}
	return nil
}
