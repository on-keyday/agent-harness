package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// harnessHookPrefix marks any hook command the runner has ever injected.
// The runner is the only producer of hook commands starting with
// "harness-cli " — single-user dogfood deployment, no other source ever
// writes such hooks. pruneStaleHarnessHooks uses this prefix to identify
// hooks the runner once injected so it can drop the ones no longer in
// harnessHookEntries (e.g. a Stop hook that an older runner installed but
// the current code has retired).
const harnessHookPrefix = "harness-cli "

// hookSpec describes one item under settings.json's
// `hooks.<event>[].hooks[]`. The wider config can carry additional fields
// the harness does not control; merge logic preserves those by working
// against `map[string]any` rather than this typed view.
type hookSpec struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// harnessHookEntries enumerates the hooks the runner injects. The merge
// logic uses (event, command) as the de-duplication key — running
// WriteAgentSettings repeatedly on the same dir adds nothing new after
// the first call.
//
// Matcher, when set, is written as the group's `matcher` (a tool name for tool
// events, a source for SessionStart). Async hooks run in the background and
// never delay the agent; their stdout is not injected, so only the inbox hook,
// whose stdout IS the injected context, stays synchronous.
type harnessHookEntry struct {
	Event   string
	Matcher string
	Command string
	Async   bool
	Timeout int
}

var harnessHookEntries = []harnessHookEntry{
	{Event: "UserPromptSubmit", Command: "harness-cli agent inbox --json --user-prompt-submit-hook"},
	// Lifecycle reporters (docs/superpowers/specs/2026-10-27-task-lifecycle-design.md
	// D9, D21, D22). SessionStart is limited to these sources: it also fires
	// with source=compact mid-turn, which would read as idle while the model
	// keeps working. AskUserQuestion is its own entry because in auto mode an
	// explicit question is the main way a task waits on the human, and
	// PermissionRequest is not guaranteed for it.
	{Event: "SessionStart", Matcher: "startup|resume|clear", Command: "harness-cli lifecycle --hook claude idle", Async: true},
	{Event: "UserPromptSubmit", Command: "harness-cli lifecycle --hook claude working", Async: true},
	{Event: "PreToolUse", Matcher: "AskUserQuestion", Command: "harness-cli lifecycle --hook claude waiting", Async: true},
	{Event: "PostToolUse", Command: "harness-cli lifecycle --hook claude working", Async: true},
	{Event: "PermissionRequest", Command: "harness-cli lifecycle --hook claude waiting", Async: true},
	{Event: "Elicitation", Command: "harness-cli lifecycle --hook claude waiting", Async: true},
	{Event: "Stop", Command: "harness-cli lifecycle --hook claude idle", Async: true},
	{Event: "StopFailure", Command: "harness-cli lifecycle --hook claude error", Async: true},
	// A failed tool still means the turn goes on; its is_interrupt marks an
	// Esc, which ends the turn with no Stop hook.
	{Event: "PostToolUseFailure", Command: "harness-cli lifecycle --hook claude working", Async: true},
	// claude ends the parent's turn right after launching a subagent, which
	// then works on its own: `harness-cli lifecycle` reads these from stdin
	// and keeps the task working while any subagent is live.
	{Event: "SubagentStart", Command: "harness-cli lifecycle --hook claude working", Async: true},
	{Event: "SubagentStop", Command: "harness-cli lifecycle --hook claude idle", Async: true},
}

// Codex uses the same command-hook envelope for inbox delivery, but has its
// own event set. Do not copy Claude-only events or its permissions.allow.
// Project and hook trust remain under Codex's normal /hooks review flow.
var codexHookEntries = []harnessHookEntry{
	{Event: "UserPromptSubmit", Command: "harness-cli agent inbox --json --user-prompt-submit-hook"},
	{Event: "SessionStart", Matcher: "startup|resume|clear", Command: "harness-cli lifecycle --hook codex idle", Async: true},
	{Event: "UserPromptSubmit", Command: "harness-cli lifecycle --hook codex working", Async: true},
	{Event: "PreToolUse", Matcher: "^request_user_input$", Command: "harness-cli lifecycle --hook codex waiting", Async: true},
	{Event: "PermissionRequest", Command: "harness-cli lifecycle --hook codex waiting", Async: true},
	{Event: "PostToolUse", Command: "harness-cli lifecycle --hook codex working", Async: true},
	{Event: "Stop", Command: "harness-cli lifecycle --hook codex idle", Async: true},
	{Event: "Interrupt", Command: "harness-cli lifecycle --hook codex idle", Async: true, Timeout: 3},
	// Codex always runs SessionEnd synchronously, even with async=true.
	{Event: "SessionEnd", Command: "harness-cli lifecycle --hook codex idle", Timeout: 3},
	{Event: "SubagentStart", Command: "harness-cli lifecycle --hook codex working", Async: true},
	{Event: "SubagentStop", Command: "harness-cli lifecycle --hook codex idle", Async: true},
}

// agyHookEntries enumerates the lifecycle hooks for Antigravity (agy).
// agy uses .agents/hooks.json where top-level keys are hook names (we use "harness").
// Flat events (SessionStart, PreInvocation, Stop) store a list of handler objects directly.
// Grouped events (PreToolUse, PostToolUse) store groups with matcher and hooks list.
var agyHookEntries = []harnessHookEntry{
	{Event: "SessionStart", Command: "harness-cli lifecycle --hook agy idle"},
	{Event: "PreInvocation", Command: "harness-cli lifecycle --hook agy working"},
	{Event: "PreToolUse", Matcher: "ask_question", Command: "harness-cli lifecycle --hook agy waiting"},
	{Event: "PostToolUse", Matcher: "*", Command: "harness-cli lifecycle --hook agy working"},
	{Event: "Stop", Command: "harness-cli lifecycle --hook agy idle"},
}

// kiroHookEntries are Kiro CLI's hooks (kiro-cli 3.8.0, V3 engine). Its hook
// stdin is Claude's shape and so are these event names, each seen firing on
// that version (2026-12-02) except PermissionRequest and SessionEnd, which its
// docs name. Kiro has no question tool to match, so no PreToolUse entry.
//
// The inbox entry passes --hook kiro: kiro puts a UserPromptSubmit hook's
// whole stdout into the prompt and reads no envelope. Every other entry must
// print nothing on stdout: on the headless path a SessionStart hook's stdout
// replaced the model's answer outright (measured once, 2026-12-02), and
// `harness-cli lifecycle` writes only to stderr for every agent but agy.
var kiroHookEntries = []harnessHookEntry{
	{Event: "UserPromptSubmit", Command: "harness-cli agent inbox --json --user-prompt-submit-hook --hook kiro"},
	{Event: "SessionStart", Command: "harness-cli lifecycle --hook kiro idle"},
	{Event: "UserPromptSubmit", Command: "harness-cli lifecycle --hook kiro working"},
	{Event: "PermissionRequest", Command: "harness-cli lifecycle --hook kiro waiting"},
	{Event: "PostToolUse", Command: "harness-cli lifecycle --hook kiro working"},
	{Event: "Stop", Command: "harness-cli lifecycle --hook kiro idle"},
	{Event: "SessionEnd", Command: "harness-cli lifecycle --hook kiro idle"},
}

// kiroHooksFile is the worktree-relative file the runner writes Kiro's hooks
// to. Kiro loads every `.kiro/hooks/*.json` at session start, each file one
// hook set, so this one is the harness's alone (protocol.HarnessInjectedPaths).
var kiroHooksFile = filepath.Join(".kiro", "hooks", "harness.json")

// kiroAgentName is the Kiro custom agent every kiro preset template selects
// (`--agent harness`), and kiroAgentFile where the runner writes it.
//
// It exists for one rule: harness-cli runs without an approval prompt. Kiro
// reads no allow rule from a worktree file except a custom agent's own: its
// user rules are global to the host and its workspace rules live under
// ~/.kiro/workspace-roots/<hash>/, outside any repo by design. An agent's
// rule applies only while that agent runs, so this reaches the harness's
// tasks and nothing else on the host. Kiro splits a compound command and
// checks each part, so `harness-cli x && rm y` still asks for the rm.
//
// What a custom agent does NOT inherit from kiro_default is listed here,
// measured with kiro-cli 3.8.0 (2026-12-02), headless, a marker in each source:
// AGENTS.md and .kiro/steering reached the custom agent with no resources
// listed; a skill under .agents/skills did not, and did once listed as a
// skill:// resource. So the skill directories kiro_default reads are listed.
// MCP servers come from mcp.json only with includeMcpJson, as they do for
// kiro_default (docs; not measured). The file is written whole: it is the
// harness's (protocol.HarnessInjectedPaths), and a repo's own agent of that name loses
// to it, which is the point.
const kiroAgentName = "harness"

var kiroAgentFile = filepath.Join(".kiro", "agents", kiroAgentName+".json")

// writeKiroAgent writes the harness's Kiro custom agent whole.
func writeKiroAgent(worktreeDir string) error {
	path := filepath.Join(worktreeDir, kiroAgentFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	agent := map[string]any{
		"name":           kiroAgentName,
		"description":    "A task the agent harness started: kiro_default plus harness-cli without an approval prompt",
		"tools":          []string{"*"},
		"includeMcpJson": true,
		"resources": []string{
			"skill://.kiro/skills/*/SKILL.md",
			"skill://.agents/skills/*/SKILL.md",
			"skill://~/.kiro/skills/*/SKILL.md",
			"skill://~/.agents/skills/*/SKILL.md",
		},
		"permissions": map[string]any{
			"rules": []map[string]any{{
				"capability": "shell",
				"match":      []string{"harness-cli *"},
				"effect":     "allow",
			}},
		},
	}
	out, err := json.MarshalIndent(agent, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

// harnessAllowEntry is the single permissions.allow entry the runner
// injects so the agent can call harness-cli freely.
const harnessAllowEntry = "Bash(harness-cli *)"

// WriteAgentSettings merges the runner's hooks into .claude/settings.json,
// .codex/hooks.json and .agents/hooks.json, and writes .kiro/hooks/harness.json
// and .kiro/agents/harness.json. Claude's settings and Kiro's agent are the
// two that carry a harness-cli allow rule.
//
// Hooks injected:
//
//   - UserPromptSubmit: injects pending agentboard messages on each user
//     prompt submission. This covers both normal user turns and the
//     synthetic wake prompt written by Session.WakeStdin when the runner
//     detects new agentboard messages while the agent is idle.
//
//   - The lifecycle reporters (harnessHookEntries): async `harness-cli
//     lifecycle <state>` on the events that change what the task is doing.
//
// There is deliberately no SessionStart hook that SUBSCRIBES. The server seeds every task's
// id-directed inbound topic (`chat.<first-8-hex-of-task-id>`) when it issues
// the agentboard auth ticket for a runner assignment. That path is
// agent-runtime-neutral, covers no-worktree and non-Claude agents, and
// re-applies on resume or runner reassignment where the `(runner, task)` broker
// key changes. That id-directed topic is the WHOLE seeded set: the opt-in
// discovery topic this line used to name (`harness.hello`) was removed
// 2026-08-18, so there is nothing else a SessionStart hook would subscribe.
//
// The Stop hook only REPORTS and exits 0; there is deliberately no Stop hook
// that re-enters the turn. (Wakes now arrive as ordinary user turns, so a
// report-and-exit Stop hook does not touch them.) A Stop-hook-based re-entry blocks
// Claude Code's stdin while the agent continues its current turn, which
// prevents the WakeStdin stdin injection (the "<harness:agentboard-wake>"
// marker) from being delivered as a clean new turn. The two mechanisms
// conflict: Stop hook rejection wins, the wake prompt is deferred until
// the agent finally exits, and the agent ends up processing messages in
// an awkward autonomous chain rather than in the context of a user turn.
// WakeStdin alone is sufficient.
//
// Merge semantics: existing top-level keys (e.g. user-defined hooks under
// other events, custom permissions, anything outside `hooks` and
// `permissions`) are preserved. Hooks whose command starts with
// `harness-cli ` but is not in the current harnessHookEntries list are
// pruned (see pruneStaleHarnessHooks) so retired hooks from older runner
// versions don't linger forever. The runner's hookSpec is then appended
// to `hooks.<event>` only if no entry with the same command is already
// present, and `permissions.allow` is treated the same way. Calling this
// twice is a no-op the second time.
//
// On a malformed existing file, the call returns an error rather than
// silently clobbering — the worktree is then resumable once the user fixes
// the file by hand. Resume idempotency in WorktreeManager.Create means a
// retry just picks up where this failure left off.
//
// What stops the same seq from being delivered twice lives on the SERVER,
// per (task, topic), on the agentboard topic. --user-prompt-submit-hook is the
// only caller that moves it: it asks for what has not been injected and the
// server marks it injected in the same operation. A manual
// `harness-cli agent inbox` is a plain read of the subscribed topics' rings and
// moves nothing, so an agent can re-read as often as it likes. See
// agentboard.Board.InboxAdvance.
//
// It used to be a client-side cursor file at ~/.cache/harness/agent-cursor-<task>
// driven by a --since-last/--commit pair. That file was one board-global seq
// watermark covering every subscribed topic, written unlocked by whichever
// process ran last, and it outlived the in-memory rings it indexed.
func WriteAgentSettings(worktreeDir string) error {
	// One runtime's malformed configuration must not prevent the other
	// runtime's hooks from being installed.
	return errors.Join(writeClaudeSettings(worktreeDir), writeCodexHooks(worktreeDir), writeAgyHooks(worktreeDir), writeKiroHooks(worktreeDir), writeKiroAgent(worktreeDir))
}

// writeKiroHooks writes the harness's Kiro hook file whole. Unlike the other
// runtimes' files there is nothing to merge: Kiro reads one hook set per file
// under .kiro/hooks/, and this file holds the harness's set and nothing else,
// so rewriting it is what keeps a retired entry from lingering.
func writeKiroHooks(worktreeDir string) error {
	path := filepath.Join(worktreeDir, kiroHooksFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	type action struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type hook struct {
		Name    string `json:"name"`
		Trigger string `json:"trigger"`
		Action  action `json:"action"`
	}
	hooks := make([]hook, 0, len(kiroHookEntries))
	for i, e := range kiroHookEntries {
		hooks = append(hooks, hook{
			Name:    fmt.Sprintf("harness-%d", i),
			Trigger: e.Event,
			Action:  action{Type: "command", Command: e.Command},
		})
	}
	out, err := json.MarshalIndent(map[string]any{"version": "v1", "hooks": hooks}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func writeClaudeSettings(worktreeDir string) error {
	sub := filepath.Join(worktreeDir, ".claude")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		return err
	}
	path := filepath.Join(sub, "settings.json")

	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if len(data) > 0 {
			if err := json.Unmarshal(data, &root); err != nil {
				return fmt.Errorf("settings.json malformed: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	pruneStaleHarnessHooks(root)
	mergeHarnessHooks(root)
	mergeHarnessAllow(root)

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// writeCodexHooks merges into the dedicated hooks file, leaving config.toml
// (including inline user hooks) and persisted trust untouched.
func writeCodexHooks(worktreeDir string) error {
	sub := filepath.Join(worktreeDir, ".codex")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		return err
	}
	path := filepath.Join(sub, "hooks.json")
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &root); err != nil || root == nil {
			return fmt.Errorf("%s: malformed hook configuration", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Reject invalid containers rather than replacing user configuration that
	// the merge helpers would otherwise treat as absent.
	if raw, exists := root["hooks"]; exists {
		hooks, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: hooks must be an object", path)
		}
		for event, raw := range hooks {
			groups, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("%s: hooks.%s must be an array", path, event)
			}
			for _, raw := range groups {
				group, ok := raw.(map[string]any)
				if !ok {
					return fmt.Errorf("%s: hooks.%s group must be an object", path, event)
				}
				if _, ok := group["hooks"].([]any); !ok {
					return fmt.Errorf("%s: hooks.%s handlers must be an array", path, event)
				}
			}
		}
	}
	pruneHarnessHookEntries(root, codexHookEntries)
	mergeHarnessHookEntries(root, codexHookEntries)
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// writeAgyHooks merges the runner's lifecycle hooks into .agents/hooks.json under
// the "harness" top-level hook name. Other hook names and non-harness commands are preserved.
func writeAgyHooks(worktreeDir string) error {
	sub := filepath.Join(worktreeDir, ".agents")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		return err
	}
	path := filepath.Join(sub, "hooks.json")
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &root); err != nil || root == nil {
			return fmt.Errorf("%s: malformed hook configuration", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	harnessRaw, exists := root["harness"]
	var harnessObj map[string]any
	if exists {
		var ok bool
		harnessObj, ok = harnessRaw.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: harness hook must be an object", path)
		}
	} else {
		harnessObj = map[string]any{}
	}

	pruneAgyHookEntries(harnessObj, agyHookEntries)
	mergeAgyHookEntries(harnessObj, agyHookEntries)

	if len(harnessObj) == 0 {
		delete(root, "harness")
	} else {
		root["harness"] = harnessObj
	}

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

func isAgyGroupedEvent(event string) bool {
	return event == "PreToolUse" || event == "PostToolUse"
}

func pruneAgyHookEntries(harnessObj map[string]any, entries []harnessHookEntry) {
	current := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		current[e.Command] = struct{}{}
	}
	for event, raw := range harnessObj {
		if isAgyGroupedEvent(event) {
			groups, _ := raw.([]any)
			var keptGroups []any
			for _, g := range groups {
				group, _ := g.(map[string]any)
				hs, _ := group["hooks"].([]any)
				var keptHooks []any
				for _, h := range hs {
					hook, _ := h.(map[string]any)
					cmd, _ := hook["command"].(string)
					if strings.HasPrefix(cmd, harnessHookPrefix) {
						if _, ok := current[cmd]; !ok {
							continue
						}
					}
					keptHooks = append(keptHooks, h)
				}
				if len(keptHooks) == 0 {
					continue
				}
				group["hooks"] = keptHooks
				keptGroups = append(keptGroups, group)
			}
			if len(keptGroups) == 0 {
				delete(harnessObj, event)
			} else {
				harnessObj[event] = keptGroups
			}
		} else {
			handlers, _ := raw.([]any)
			var keptHandlers []any
			for _, h := range handlers {
				hook, _ := h.(map[string]any)
				cmd, _ := hook["command"].(string)
				if strings.HasPrefix(cmd, harnessHookPrefix) {
					if _, ok := current[cmd]; !ok {
						continue
					}
				}
				keptHandlers = append(keptHandlers, h)
			}
			if len(keptHandlers) == 0 {
				delete(harnessObj, event)
			} else {
				harnessObj[event] = keptHandlers
			}
		}
	}
}

func mergeAgyHookEntries(harnessObj map[string]any, entries []harnessHookEntry) {
	for _, entry := range entries {
		if isAgyGroupedEvent(entry.Event) {
			groups, _ := harnessObj[entry.Event].([]any)
			if hookCommandPresent(groups, entry.Command) {
				continue
			}
			hook := map[string]any{
				"type":    "command",
				"command": entry.Command,
			}
			group := map[string]any{
				"matcher": entry.Matcher,
				"hooks":   []any{hook},
			}
			groups = append(groups, group)
			harnessObj[entry.Event] = groups
		} else {
			handlers, _ := harnessObj[entry.Event].([]any)
			present := false
			for _, h := range handlers {
				hook, _ := h.(map[string]any)
				if cmd, _ := hook["command"].(string); cmd == entry.Command {
					present = true
					break
				}
			}
			if present {
				continue
			}
			hook := map[string]any{
				"type":    "command",
				"command": entry.Command,
			}
			handlers = append(handlers, hook)
			harnessObj[entry.Event] = handlers
		}
	}
}

// pruneStaleHarnessHooks removes hooks whose command starts with
// harnessHookPrefix but is no longer listed in harnessHookEntries. This
// covers the case where an older runner installed a hook (e.g. a Stop
// hook) that the current code has retired: mergeHarnessHooks alone only
// adds, so without prune the legacy entry would persist for the lifetime
// of the worktree and keep firing. Empty hook groups and empty event
// arrays are deleted as a side effect so the resulting settings.json
// stays clean.
//
// Match policy: prefix-only (`harness-cli ...`). False positives (a user
// adding a `harness-cli` hook by hand for some reason) are tolerated
// because the runner is the only documented producer of such hooks in
// this single-user dogfood deployment; if that ever changes, switch to
// an explicit allow-list of retired commands and key on exact match.
func pruneStaleHarnessHooks(root map[string]any) {
	pruneHarnessHookEntries(root, harnessHookEntries)
}

func pruneHarnessHookEntries(root map[string]any, entries []harnessHookEntry) {
	current := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		current[e.Command] = struct{}{}
	}
	hooks, _ := root["hooks"].(map[string]any)
	if hooks == nil {
		return
	}
	for event, raw := range hooks {
		groups, _ := raw.([]any)
		var keptGroups []any
		for _, g := range groups {
			group, _ := g.(map[string]any)
			hs, _ := group["hooks"].([]any)
			var keptHooks []any
			for _, h := range hs {
				hook, _ := h.(map[string]any)
				cmd, _ := hook["command"].(string)
				if strings.HasPrefix(cmd, harnessHookPrefix) {
					if _, ok := current[cmd]; !ok {
						continue // drop: harness-managed but no longer current
					}
				}
				keptHooks = append(keptHooks, h)
			}
			if len(keptHooks) == 0 {
				continue
			}
			group["hooks"] = keptHooks
			keptGroups = append(keptGroups, group)
		}
		if len(keptGroups) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = keptGroups
		}
	}
	if len(hooks) == 0 {
		delete(root, "hooks")
	}
}

// mergeHarnessHooks adds each harnessHookEntries item under root["hooks"],
// creating intermediate maps/slices on the fly. An entry whose command
// already appears anywhere under hooks.<event>[].hooks[] is treated as
// already-installed and skipped, regardless of which group it lives in.
// This makes repeated WriteAgentSettings calls idempotent and tolerates
// users who hand-merged the runner's hook into their own group.
func mergeHarnessHooks(root map[string]any) {
	mergeHarnessHookEntries(root, harnessHookEntries)
}

func mergeHarnessHookEntries(root map[string]any, entries []harnessHookEntry) {
	hooks, _ := root["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, entry := range entries {
		groups, _ := hooks[entry.Event].([]any)
		if hookCommandPresent(groups, entry.Command) {
			hooks[entry.Event] = groups
			continue
		}
		hook := map[string]any{
			"type":    "command",
			"command": entry.Command,
		}
		if entry.Async {
			hook["async"] = true
		}
		if entry.Timeout > 0 {
			hook["timeout"] = entry.Timeout
		}
		group := map[string]any{"hooks": []any{hook}}
		if entry.Matcher != "" {
			group["matcher"] = entry.Matcher
		}
		groups = append(groups, group)
		hooks[entry.Event] = groups
	}
	root["hooks"] = hooks
}

// hookCommandPresent reports whether any hookSpec inside the given
// settings.json hook-group list carries the given command string.
func hookCommandPresent(groups []any, command string) bool {
	for _, g := range groups {
		group, _ := g.(map[string]any)
		hs, _ := group["hooks"].([]any)
		for _, h := range hs {
			hook, _ := h.(map[string]any)
			if cmd, _ := hook["command"].(string); cmd == command {
				return true
			}
		}
	}
	return false
}

// mergeHarnessAllow appends harnessAllowEntry to permissions.allow if not
// already present. Other permission keys (deny, defaultMode, …) and other
// allow-entries are preserved.
func mergeHarnessAllow(root map[string]any) {
	perms, _ := root["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	allow, _ := perms["allow"].([]any)
	for _, v := range allow {
		if s, _ := v.(string); s == harnessAllowEntry {
			perms["allow"] = allow
			root["permissions"] = perms
			return
		}
	}
	perms["allow"] = append(allow, harnessAllowEntry)
	root["permissions"] = perms
}
