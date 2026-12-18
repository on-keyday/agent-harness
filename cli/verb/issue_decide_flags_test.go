package verb

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestIssueDecideFlagsAreSessionNewFlags: issue decide takes `session new`'s
// options as the SAME Flag rows, minus a stated list of what a decision cannot
// carry (issueDecideOff), as a schedule does (TestScheduleFlagsAreSpawnFlags).
// Both lists live here too, so a new exclusion or a new difference has to be
// argued for in this file (issue tracker spec, Amendment 14).
func TestIssueDecideFlagsAreSessionNewFlags(t *testing.T) {
	spawn := flagsByName(verbByPath(t, "session", "new"))
	got := flagsByName(verbByPath(t, "issue", "decide"))

	removed := map[string]string{
		"repo":        "the issue's repo, or the resumed task's",
		"resume":      "--task names the task",
		"exact":       "the prompt is always new",
		"x11":         "background: no client",
		"x11-display": "background: no client",
		"detach":      "background",
		"background":  "background",
		"foreground":  "background",
		"prompt":      "the issue and the decision",
		"render":      "background: no client terminal to draw",
	}
	differs := map[string]string{
		"agent":               "help: replaces the issue's agent for this decision",
		"agent-arg":           "help: replaces the issue's own list",
		"resume-conversation": "help: names --task, not --resume",
		"deadline":            "help: default 1h, not required",
		"queue-timeout":       "PresenceField and help: a decision's default is 1h, so 0 (none) is an answer",
		"oneshot":             "help: the prompt is the decision's, no --prompt",
	}
	if !reflect.DeepEqual(keys(removed), keys(issueDecideOff)) {
		t.Errorf("issueDecideOff = %v, the list this test holds = %v: argue a change in both", keys(issueDecideOff), keys(removed))
	}
	norm := func(f Flag) Flag {
		f.Help, f.PresenceField = "", ""
		return f
	}
	for name, sf := range spawn {
		if _, off := removed[name]; off {
			if _, has := got[name]; has {
				t.Errorf("issue decide takes --%s, which a decision cannot carry", name)
			}
			continue
		}
		g, has := got[name]
		if !has {
			t.Errorf("issue decide does not take --%s, an option of session new, and issueDecideOff does not say why", name)
			continue
		}
		if !reflect.DeepEqual(norm(sf), norm(g)) {
			t.Errorf("--%s is not session new's row:\n session new %+v\n decide      %+v", name, norm(sf), norm(g))
		}
		if !reflect.DeepEqual(sf, g) {
			if _, ok := differs[name]; !ok {
				t.Errorf("--%s differs from session new's row in Help/PresenceField and is not in the allowed list", name)
			}
		}
	}
	for name := range differs {
		if reflect.DeepEqual(spawn[name], got[name]) {
			t.Errorf("--%s is listed as different but is identical: drop it from the list", name)
		}
	}
	// The decision's own flags, and nothing else.
	own := []string{"proposal", "text", "drop", "seen-edited-at", "task", "deliver"}
	var extra []string
	for name := range got {
		if _, ok := spawn[name]; !ok && !contains(own, name) {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	if len(extra) > 0 {
		t.Errorf("issue decide has flags beyond session new's and its own: %v", extra)
	}
}

// The help says which `session new` options a decision does not take, and why,
// so a reader need not infer it from the spec.
func TestIssueDecideHelpNamesTheExclusions(t *testing.T) {
	v := verbByPath(t, "issue", "decide")
	var note string
	for _, n := range v.Notes {
		if strings.Contains(n, "except these") {
			note = n
		}
	}
	if note == "" {
		t.Fatalf("no note lists the session new options issue decide does not take: %q", v.Notes)
	}
	for name, why := range issueDecideOff {
		if !strings.Contains(note, "--"+name+" ("+why+")") {
			t.Errorf("the note does not name --%s with its reason %q:\n%s", name, why, note)
		}
	}
}

// session new's own pair rules reach issue decide for the flags it takes, and a
// drop refuses every option that shapes the run.
func TestIssueDecideFollowsSessionNewRules(t *testing.T) {
	id := strings.Repeat("a", 32)
	for _, args := range [][]string{
		{"--text", "x", "--record", "--no-record"},
		{"--text", "x", "--oneshot", "--stream"},
		{"--text", "x", "--pty", "--stream"},
		{"--text", "x", "--worktree", "--no-worktree"},
		{"--text", "x", "--turn-end", "sometimes"},
		{"--text", "why", "--drop", "--turn-end", "off"},
		{"--text", "why", "--drop", "--quiet", "1m"},
		{"--text", "why", "--drop", "--no-record"},
		{"--text", "x", "--prompt", "p"},
		{"--text", "x", "--background"},
		{"--text", "x", "--repo", "/r"},
	} {
		if _, err := ParseCmdIssueDecide(CLI, append(args, id), nil); err == nil {
			t.Errorf("issue decide accepted %v", args)
		}
	}
	for _, args := range [][]string{
		{"--text", "x", "--turn-end", "off", "--deadline", "3h"},
		{"--text", "x", "--stream", "--turn-end", "lifecycle", "--queue-timeout", "0"},
		{"--text", "x", "--oneshot", "--no-pty", "--no-record", "--worktree", "--no-inject", "--rows", "50", "--cols", "200"},
		{"--text", "why", "--drop"},
	} {
		if _, err := ParseCmdIssueDecide(CLI, append(args, id), nil); err != nil {
			t.Errorf("issue decide refused %v: %v", args, err)
		}
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
