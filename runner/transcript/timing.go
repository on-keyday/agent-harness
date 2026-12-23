package transcript

import (
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/agentrecord"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// Where a session's time went (issue 8e590833,
// docs/superpowers/specs/2026-12-19-transcript-timing-design.md): read from
// the time the store keeps on every conversation entry, so nothing new is
// recorded while an agent runs.

// timingKinds are the stores timing measures: each one's reader pairs a call
// with its result (Message.ID), and its times were read against real
// sessions on a runner host. claude's, kiro's, opencode's and agy's were
// checked against a command of known length (a 7 s sleep, call entry to
// result: claude 7.25 s; kiro 7.14 s, its records' timestamp; opencode
// 7.18 s, a tool part's time.created to time.completed; agy 7.12 s, its
// steps' metadata 5.8), so a result's time is when the call ended. Which of
// a store's times each entry takes is in its reader (messages.go,
// agy_messages.go). codex's and pi's were read for the same shape (a time on
// every entry, the result written after the call) without such a check.
var timingKinds = map[string]bool{"claude": true, "codex": true, "pi": true, "kiro": true, "opencode": true, "agy": true, agentrecord.Agent: true}

// timingNow is the read time; a test pins it.
var timingNow = time.Now

type span struct{ from, to int64 }

type timedCall struct {
	name, group, args string
	argsSize          int
	from, to          int64
	open              bool
}

// measureTiming reads session id of st in dir and sums its time (Timing's
// doc says how), listing the top longest calls.
func measureTiming(st Store, dir, id string, top int) (*transcriptproto.Timing, error) {
	t := &transcriptproto.Timing{ReadNs: timingNow().UnixNano()}
	if !timingKinds[st.Agent()] {
		t.Unsupported = true
		return t, nil
	}
	var (
		calls  []*timedCall
		byID   = map[string]*timedCall{}
		models []span
		// userAt is the last user turn or tool result since the model last
		// wrote: what its next entry answers. -1 when there is none.
		userAt int64 = -1
		// inModel: the model's entries since userAt are one answer, the last
		// of models.
		inModel bool
		seen    bool
	)
	err := st.EachMessage(dir, id, func(m Message) {
		if m.Time.IsZero() {
			return
		}
		ns := m.Time.UnixNano()
		if !seen || ns < t.FirstNs {
			t.FirstNs = ns
		}
		if !seen || ns > t.LastNs {
			t.LastNs = ns
		}
		seen = true
		switch m.Role {
		case RoleUser, RoleToolResult:
			if c := byID[m.ID]; m.Role == RoleToolResult && m.ID != "" && c != nil && c.open {
				c.to, c.open = ns, false
			}
			if m.Role == RoleUser {
				// A user turn means no call is still running: one that has
				// no result was cut off (an interrupt, the run ended and was
				// resumed later). It stops here, still marked open, so a
				// cut call does not swallow the runs after it.
				for _, c := range calls {
					if c.open && c.to == 0 {
						c.to = ns
					}
				}
			}
			inModel, userAt = false, ns
			return
		case RoleToolUse:
			// A call without an id cannot be paired with its result: it is
			// the model's entry, never a running call.
			if _, dup := byID[m.ID]; m.ID != "" && !dup {
				group, args := callGroup(m.Name, m.Text)
				c := &timedCall{name: m.Name, group: group, args: cutUTF8(args, transcriptproto.TimingArgsMaxBytes), argsSize: len(args), from: ns, open: true}
				calls = append(calls, c)
				byID[m.ID] = c
			}
		}
		switch {
		case inModel:
			models[len(models)-1].to = max(models[len(models)-1].to, ns)
		case userAt >= 0:
			models = append(models, span{userAt, ns})
			inModel, userAt = true, -1
		}
	})
	if err != nil {
		return nil, err
	}

	toolSpans := make([]span, 0, len(calls))
	groups := map[string]*transcriptproto.TimingTool{}
	for _, c := range calls {
		if c.open {
			if c.to == 0 {
				c.to = t.LastNs
			}
			t.OpenCalls++
		}
		c.to = max(c.to, c.from)
		toolSpans = append(toolSpans, span{c.from, c.to})
		g := groups[c.group]
		if g == nil {
			g = &transcriptproto.TimingTool{Name: c.group}
			groups[c.group] = g
		}
		g.Count++
		g.TotalNs += c.to - c.from
	}
	t.Calls = len(calls)
	tools := mergeSpans(toolSpans)
	model := mergeSpans(models)
	t.ToolNs = spanSum(tools)
	t.ModelNs = spanSum(model) - spanOverlap(model, tools)
	t.GapNs = max(t.LastNs-t.FirstNs-t.ToolNs-t.ModelNs, 0)

	for _, g := range groups {
		t.Tools = append(t.Tools, *g)
	}
	sort.Slice(t.Tools, func(i, j int) bool {
		if t.Tools[i].TotalNs != t.Tools[j].TotalNs {
			return t.Tools[i].TotalNs > t.Tools[j].TotalNs
		}
		return t.Tools[i].Name < t.Tools[j].Name
	})
	if len(t.Tools) > transcriptproto.TimingMaxTools {
		t.ToolsOmitted = len(t.Tools) - transcriptproto.TimingMaxTools
		t.Tools = t.Tools[:transcriptproto.TimingMaxTools]
	}

	sort.SliceStable(calls, func(i, j int) bool {
		return calls[i].to-calls[i].from > calls[j].to-calls[j].from
	})
	for _, c := range calls[:min(max(top, 0), len(calls))] {
		t.Top = append(t.Top, transcriptproto.TimingCall{
			Name: c.name, StartNs: c.from, DurationNs: c.to - c.from, Open: c.open,
			Args: c.args, ArgsSize: c.argsSize,
		})
	}
	return t, nil
}

// mergeSpans is spans as a sorted list of disjoint spans covering the same
// instants. A span whose end is before its start (entries written out of
// order) covers nothing.
func mergeSpans(spans []span) []span {
	var in []span
	for _, s := range spans {
		if s.to > s.from {
			in = append(in, s)
		}
	}
	sort.Slice(in, func(i, j int) bool { return in[i].from < in[j].from })
	var out []span
	for _, s := range in {
		if n := len(out); n > 0 && s.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, s.to)
			continue
		}
		out = append(out, s)
	}
	return out
}

func spanSum(spans []span) int64 {
	var n int64
	for _, s := range spans {
		n += s.to - s.from
	}
	return n
}

// spanOverlap is how long a and b, each sorted and disjoint, cover together.
func spanOverlap(a, b []span) int64 {
	var n int64
	for i, j := 0, 0; i < len(a) && j < len(b); {
		from, to := max(a[i].from, b[j].from), min(a[i].to, b[j].to)
		if to > from {
			n += to - from
		}
		if a[i].to < b[j].to {
			i++
		} else {
			j++
		}
	}
	return n
}

// callGroup is the row a call is summed in, and the text that shows what it
// was given. A call whose arguments carry a shell command (claude's, pi's,
// kiro's and opencode's {"command": "..."}, codex's {"cmd": ...} or
// {"command": [argv]}, agy's {"CommandLine": "..."}) is the tool's name and
// the command's first word, and shows the command; any other is its tool's
// name and shows its arguments.
func callGroup(name, input string) (group, args string) {
	defer func() { group = timingName(group) }()
	cmd := shellCommand(input)
	if cmd == "" {
		return name, input
	}
	if w := commandWord(cmd); w != "" {
		return name + " " + w, cmd
	}
	return name, cmd
}

// timingName bounds a row's name: one line, at most timingNameMax bytes.
// A quoted program name can hold spaces and newlines, and a row is one line
// of a table.
func timingName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return cutUTF8(s, timingNameMax)
}

const timingNameMax = 128

func shellCommand(input string) string {
	var o map[string]json.RawMessage
	if json.Unmarshal([]byte(input), &o) != nil {
		return ""
	}
	for _, k := range []string{"command", "cmd", "CommandLine"} {
		raw, ok := o[k]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		var argv []string
		if json.Unmarshal(raw, &argv) == nil && len(argv) > 0 {
			// ["bash", "-lc", "<script>"]: the script is the command.
			if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
				return argv[2]
			}
			return strings.Join(argv, " ")
		}
	}
	return ""
}

// commandWord is the program a shell command line runs first: the line cut
// into commands at && || ; | & and newlines outside quotes; leading NAME=value
// words, a leading time, env with its options, and the keywords that open
// a command (if, then, do, ...) dropped; a loop's header (for, case, select)
// and a command that only changes directory (cd) passed over; and the
// program's base name (scripts/x.sh is x.sh). "cd" when nothing else runs.
func commandWord(cmd string) string {
	sawCd := false
	for _, words := range shellCommands(cmd) {
		for len(words) > 0 {
			switch w := words[0]; {
			case isAssignment(w) || leadKeywords[w]:
				words = words[1:]
				// time -p, nice -n 5: the prefix's own options.
				for len(words) > 0 && strings.HasPrefix(words[0], "-") && w != "!" {
					words = words[1:]
				}
				continue
			case w == "timeout" || w == "nice":
				// Their options and a number (a duration, a niceness).
				words = words[1:]
				for len(words) > 0 && (strings.HasPrefix(words[0], "-") || isNumber(strings.TrimRight(words[0], "smhd"))) {
					words = words[1:]
				}
				continue
			case w == "env":
				words = words[1:]
				for len(words) > 0 && strings.HasPrefix(words[0], "-") {
					if words[0] == "-u" && len(words) > 1 {
						words = words[1:]
					}
					words = words[1:]
				}
				continue
			}
			break
		}
		if len(words) == 0 || headerKeywords[words[0]] || strings.HasPrefix(words[0], "#") {
			continue
		}
		if words[0] == "cd" {
			sawCd = true
			continue
		}
		return path.Base(words[0])
	}
	if sawCd {
		return "cd"
	}
	return ""
}

// shellCommands splits a command line into commands of words. Quotes group
// (and are dropped); a backslash keeps the next character; a separator
// inside quotes is text. Enough to find a program's name, not a shell.
func shellCommands(line string) [][]string {
	var (
		out   [][]string
		words []string
		word  strings.Builder
		inW   bool
		quote rune
		esc   bool
	)
	endWord := func() {
		if inW {
			words = append(words, word.String())
		}
		word.Reset()
		inW = false
	}
	endCmd := func() {
		endWord()
		if len(words) > 0 {
			out = append(out, words)
		}
		words = nil
	}
	for _, r := range line {
		switch {
		case esc:
			word.WriteRune(r)
			inW, esc = true, false
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' {
				esc = true
			} else {
				word.WriteRune(r)
			}
		case r == '\\':
			esc = true
		case r == '\'' || r == '"':
			quote, inW = r, true
		case r == '&' || r == '|' || r == ';' || r == '\n':
			endCmd()
		case r == ' ' || r == '\t' || r == '(' || r == ')':
			endWord()
		default:
			word.WriteRune(r)
			inW = true
		}
	}
	endCmd()
	return out
}

// leadKeywords open a command that follows them; headerKeywords open a
// clause whose own words are not a command.
var (
	leadKeywords   = map[string]bool{"time": true, "if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true, "!": true, "{": true, "exec": true, "nohup": true, "sudo": true}
	headerKeywords = map[string]bool{"for": true, "case": true, "select": true, "done": true, "fi": true, "esac": true, "}": true}
)

func isNumber(w string) bool {
	if w == "" {
		return false
	}
	for _, r := range w {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

func isAssignment(w string) bool {
	i := strings.IndexByte(w, '=')
	if i <= 0 {
		return false
	}
	for k, r := range w[:i] {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || k > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// timingAnswer is the timing answer for session id held by st.
func timingAnswer(st Store, dir, id string, req transcriptproto.Request) transcriptproto.Response {
	t, err := measureTiming(st, dir, id, min(max(req.Top, 0), transcriptproto.TimingMaxTop))
	if errors.Is(err, ErrNoSession) {
		return fail(transcriptproto.StatusNoSuchSession, "no session "+id+" in this task's directory")
	}
	if err != nil {
		return fail(transcriptproto.StatusStoreError, st.Agent()+": "+err.Error())
	}
	return transcriptproto.Response{Status: transcriptproto.StatusOK, Agent: st.Agent(), Session: id, Timing: t}
}
