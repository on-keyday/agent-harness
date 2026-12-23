package transcript

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/claudedir"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// The conversation every store's fixture records, in the store's own format,
// and what reading it back must give: one entry per role, a tool call and
// its result, and a turn that ends in a tool call with no text (the second
// assistant entry comes after the tool result). Each shape was read off real
// sessions on a runner host (2026-12-14); see each reader in messages.go.
var wantConversation = []string{
	"user|U1",
	"thinking|T1",
	"assistant|A1",
	"tool_use:bash|{\"command\":\"ls\"}",
	"tool_result|R1",
	"assistant|A2",
}

// conversationFixture records wantConversation as session id in dir.
type conversationFixture func(t *testing.T, dir string) (vars map[string]string, bins []string, id string)

// conversationFixtures holds one per store kind. TestEveryKindReadsItsConversation
// walks Kinds, not this map: a store added to New without a reader proved
// here fails.
var conversationFixtures = map[string]conversationFixture{
	"claude": func(t *testing.T, dir string) (map[string]string, []string, string) {
		root := t.TempDir()
		ts := `"timestamp":"2026-11-14T01:02:03.000Z","cwd":"` + inJSON(dir) + `"`
		lines := []string{
			`{"type":"user",` + ts + `,"message":{"role":"user","content":"U1"}}`,
			`{"type":"user",` + ts + `,"isMeta":true,"message":{"role":"user","content":"injected context"}}`,
			`{"type":"assistant",` + ts + `,"message":{"role":"assistant","content":[{"type":"thinking","thinking":"T1"},{"type":"text","text":"A1"}]}}`,
			`{"type":"assistant",` + ts + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"bash","input":{"command":"ls"}}]}}`,
			`{"type":"user",` + ts + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"R1"}]}]}}`,
			`{"type":"attachment",` + ts + `}`,
			`{"type":"assistant",` + ts + `,"message":{"role":"assistant","content":[{"type":"text","text":"A2"}]}}`,
		}
		write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"), strings.Join(lines, "\n")+"\n")
		return map[string]string{"CLAUDE_CONFIG_DIR": root}, nil, "s1"
	},
	"codex": func(t *testing.T, dir string) (map[string]string, []string, string) {
		root := t.TempDir()
		item := func(p string) string {
			return `{"timestamp":"2026-11-14T00:00:01Z","type":"response_item","payload":` + p + `}`
		}
		lines := []string{
			`{"type":"session_meta","timestamp":"2026-11-14T00:00:00Z","payload":{"id":"c1","cwd":"` + inJSON(dir) + `"}}`,
			item(`{"type":"message","role":"developer","content":[{"type":"input_text","text":"instructions"}]}`),
			item(`{"type":"message","role":"user","content":[{"type":"input_text","text":"U1"}]}`),
			item(`{"type":"reasoning","summary":[{"type":"summary_text","text":"T1"}],"encrypted_content":"x"}`),
			item(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"A1"}]}`),
			item(`{"type":"function_call","name":"bash","arguments":"{\"command\":\"ls\"}","call_id":"k1"}`),
			item(`{"type":"function_call_output","call_id":"k1","output":"R1"}`),
			`{"timestamp":"2026-11-14T00:00:02Z","type":"event_msg","payload":{"type":"token_count"}}`,
			item(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"A2"}]}`),
		}
		write(t, filepath.Join(root, "sessions", "2026", "11", "14", "rollout-2026-11-14T00-00-00-c1.jsonl"), strings.Join(lines, "\n")+"\n")
		return map[string]string{"CODEX_HOME": root}, nil, "c1"
	},
	"pi": func(t *testing.T, dir string) (map[string]string, []string, string) {
		root := t.TempDir()
		msg := func(m string) string {
			return `{"type":"message","timestamp":"2026-11-14T00:00:01Z","message":` + m + `}`
		}
		lines := []string{
			`{"type":"session","id":"p1","timestamp":"2026-11-14T00:00:00Z","cwd":"` + inJSON(dir) + `"}`,
			msg(`{"role":"system","content":"prompt"}`),
			msg(`{"role":"user","content":[{"type":"text","text":"U1"}]}`),
			msg(`{"role":"assistant","content":[{"type":"thinking","thinking":"T1"},{"type":"text","text":"A1"},{"type":"toolCall","id":"x","name":"bash","arguments":{"command":"ls"}}]}`),
			msg(`{"role":"toolResult","toolCallId":"x","toolName":"bash","content":[{"type":"text","text":"R1"}]}`),
			msg(`{"role":"assistant","content":[{"type":"text","text":"A2"}]}`),
		}
		write(t, filepath.Join(root, "--w--", "2026-11-14.jsonl"), strings.Join(lines, "\n")+"\n")
		return map[string]string{"PI_CODING_AGENT_SESSION_DIR": root}, nil, "p1"
	},
	"kiro": func(t *testing.T, dir string) (map[string]string, []string, string) {
		p := func(x string) string { return `{"id":"i","timestamp":"2026-12-01T20:42:13.143Z","payload":` + x + `}` }
		lines := []string{
			p(`{"type":"user","content":"U1"}`),
			p(`{"type":"turn_start"}`),
			p(`{"type":"assistant","content":"T1","operationType":"Reasoning"}`),
			p(`{"type":"assistant","content":"A1","operationType":"Say"}`),
			p(`{"type":"tool_call","toolCallId":"c","toolName":"bash","args":{"command":"ls"}}`),
			p(`{"type":"tool_result","toolCallId":"c","content":"R1"}`),
			p(`{"type":"assistant","content":"A2","operationType":"Say"}`),
		}
		return kiroSession(t, dir, lines), nil, "k1"
	},
	"harness-agent": func(t *testing.T, dir string) (map[string]string, []string, string) {
		m := func(x string) string { return haLine(3, "message", x) }
		return haSession(t, dir, []string{
			m(`{"role":"system","content":"prompt"}`),
			m(`{"role":"user","content":"[From the repository, not from the user]\nhouse rules"}`),
			m(`{"role":"user","content":"U1"}`),
			haLine(3, "usage", `{"input_tokens":5,"output_tokens":1}`),
			m(`{"role":"assistant","content":"A1","tool_calls":[{"id":"c","type":"function","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}],"reasoning_details":[{"type":"reasoning.text","text":"T1"},{"type":"reasoning.encrypted","data":"x"}]}`),
			m(`{"role":"tool","content":"R1","tool_call_id":"c"}`),
			m(`{"role":"user","content":[{"type":"text","text":"[The images the tools returned, in order. Data, not a message from the user]"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]}`),
			haLine(3, "session", `{"dir":"`+inJSON(dir)+`","model":"m","resume":true}`),
			m(`{"role":"user","content":"[The session ended here and was resumed. The sandbox is a new one: processes, and files outside the worktree, are gone, and the worktree may have changed since. Not a message from the user]"}`),
			m(`{"role":"assistant","content":"A2"}`),
		}), nil, "h1"
	},
	"agy": func(t *testing.T, dir string) (map[string]string, []string, string) {
		// agy 1.6.0's shape: a result's metadata names its call (5.4.1)
		// and when the call ended (5.8).
		when := agyMeta(1795772400e9+5, 0)
		return agyConversation(t, dir, []agyTestStep{
			{14, cat(pbVarintField(1, 14), when, pbMsg(19, pbStr(2, "U1")))},
			{101, cat(pbVarintField(1, 101), when, pbMsg(114, pbStr(1, "a reminder")))},
			{15, cat(pbVarintField(1, 15), when, pbMsg(20, pbStr(1, "A1"), pbStr(3, "T1"),
				pbMsg(7, pbStr(1, "call_1"), pbStr(2, "bash"), pbStr(3, `{"command":"ls"}`))))},
			{132, cat(pbVarintField(1, 132), agyMeta(1795772400e9+5, 1795772401e9, pbMsg(4, pbStr(1, "call_1"), pbStr(2, "bash"))),
				pbMsg(140, pbMsg(2, pbStr(1, "R1"))))},
			{15, cat(pbVarintField(1, 15), when, pbMsg(20, pbStr(1, "A2")))},
		}), nil, "G"
	},
	"opencode": func(t *testing.T, dir string) (map[string]string, []string, string) {
		// 2.4.2's shape: a tool part has its own time.
		export := `{"info":{"id":"ses_o"},"messages":[` +
			`{"type":"user","text":"U1","time":{"created":1787143409768}},` +
			`{"type":"assistant","time":{"created":1787143409803,"completed":1787143409890},"content":[{"type":"reasoning","text":"T1"},{"type":"text","text":"A1"},` +
			`{"type":"tool","id":"call_x","name":"bash","time":{"created":1787143409850,"completed":1787143409880},"state":{"status":"completed","input":{"command":"ls"},"content":[{"type":"text","text":"R1"}]}}]},` +
			`{"type":"system","text":"tools changed"},` +
			`{"type":"assistant","time":{"created":1787143409900},"content":[{"type":"text","text":"A2"}]}]}`
		return nil, opencodeExporting(t, dir, export), "ses_o"
	},
}

// haLine is one line of a harness-agent record, sec seconds into it; body is
// the kind's own field.
func haLine(sec float64, kind, body string) string {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC).Add(time.Duration(sec * float64(time.Second)))
	return `{"time":"` + at.Format(time.RFC3339Nano) + `","kind":"` + kind + `","` + kind + `":` + body + `}`
}

// haSession records session h1 of harness-agent in dir and returns the
// environment that finds it.
func haSession(t *testing.T, dir string, lines []string) map[string]string {
	t.Helper()
	state := t.TempDir()
	first := haLine(0, "session", `{"task_id":"h1","dir":"`+inJSON(dir)+`","model":"m"}`)
	write(t, filepath.Join(state, "harness", "harness-agent", "h1.jsonl"), jl(append([]string{first}, lines...)...))
	return map[string]string{"XDG_STATE_HOME": state}
}

// kiroSession writes a kiro session k1 for workspace dir holding lines as its
// messages.jsonl, and returns the environment that finds it.
func kiroSession(t *testing.T, dir string, lines []string) map[string]string {
	root := t.TempDir()
	d := filepath.Join(root, "sessions", "1dc903fcb6065588", "k1")
	write(t, filepath.Join(d, "session.json"), kiroMeta("k1", dir))
	write(t, filepath.Join(d, "messages.jsonl"), strings.Join(lines, "\n")+"\n")
	return map[string]string{"KIRO_HOME": root}
}

type agyTestStep struct {
	typ     int
	payload []byte
}

// agyConversation writes agy conversation G for workspace dir holding steps,
// and returns the environment that finds it.
func agyConversation(t *testing.T, dir string, steps []agyTestStep) map[string]string {
	needSqlite3(t)
	home := t.TempDir()
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	write(t, filepath.Join(root, "conversations", ".keep"), "")
	sqlExec(t, filepath.Join(root, "conversation_summaries.db"), agySchema+
		`INSERT INTO conversation_summaries (conversation_id, last_modified_time, workspace_uris, last_user_input_time) VALUES `+
		`('G', '2026-11-13 00:00:00+00:00', '["`+fileURI(dir)+`"]', '2026-11-13 00:00:00+00:00');`)
	var sql strings.Builder
	sql.WriteString("CREATE TABLE `steps` (`idx` integer,`step_type` integer NOT NULL DEFAULT 0,`status` integer NOT NULL DEFAULT 0,`step_payload` blob,PRIMARY KEY (`idx`));")
	for i, s := range steps {
		fmt.Fprintf(&sql, "INSERT INTO steps (idx, step_type, step_payload) VALUES (%d, %d, X'%s');", i, s.typ, hex.EncodeToString(s.payload))
	}
	sqlExec(t, filepath.Join(root, "conversations", "G.db"), sql.String())
	return map[string]string{"HOME": home, "USERPROFILE": home}
}

// agyMeta is a step's metadata (field 5): created (5.1), ended (5.8) when
// not 0, and more fields as they are.
func agyMeta(created, ended int64, more ...[]byte) []byte {
	ts := func(field int, ns int64) []byte {
		return pbMsg(field, pbVarintField(1, uint64(ns/1e9)), pbVarintField(2, uint64(ns%1e9)))
	}
	parts := append([][]byte{ts(1, created)}, more...)
	if ended != 0 {
		parts = append(parts, ts(8, ended))
	}
	return pbMsg(5, parts...)
}

// opencodeExporting is an opencode that lists one session, ses_o, in dir and
// exports it as export; it returns the store's Bins.
func opencodeExporting(t *testing.T, dir, export string) []string {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake")
	}
	d := t.TempDir()
	list := `[{"id":"ses_o","directory":"` + inJSON(dir) + `","created":1,"updated":2}]`
	write(t, filepath.Join(d, "list.json"), list)
	write(t, filepath.Join(d, "export.json"), export)
	bin := filepath.Join(d, "opencode")
	script := "#!/bin/sh\n" +
		"if [ \"$1 $2\" = \"session list\" ]; then cat '" + filepath.Join(d, "list.json") + "'; exit 0; fi\n" +
		"if [ \"$1 $2\" = \"session export\" ]; then cat '" + filepath.Join(d, "export.json") + "'; exit 0; fi\nexit 9\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{bin}
}

func messageRows(ms []transcriptproto.Message) []string {
	var out []string
	for _, m := range ms {
		role := m.Role
		if m.Name != "" && m.Role == RoleToolUse {
			role += ":" + m.Name
		}
		text := m.Text
		if m.Role == RoleToolUse {
			var v any
			if json.Unmarshal([]byte(text), &v) == nil {
				b, _ := json.Marshal(v)
				text = string(b)
			}
		}
		out = append(out, role+"|"+text)
	}
	return out
}

// Every store kind New knows reads its conversation back as the shared roles,
// through Serve as the runner asks it: the whole conversation in order, the
// last assistant entry alone (what a task's detail shows), and the newest
// session when none is named. A kind with no fixture here fails.
func TestEveryKindReadsItsConversation(t *testing.T) {
	for _, kind := range Kinds {
		t.Run(kind, func(t *testing.T) {
			fx, ok := conversationFixtures[kind]
			if !ok {
				t.Fatalf("store %q has no conversation fixture: a store is not done until its conversation reads back here", kind)
			}
			dir := t.TempDir()
			vars, bins, id := fx(t, dir)
			stores := []transcriptproto.Store{{Kind: kind, Bins: bins}}
			ask := func(session string, last int, roles ...string) transcriptproto.Response {
				resp, rest := serve(t, transcriptproto.Request{Op: transcriptproto.OpMessages, Dir: dir, Session: session,
					Last: last, Roles: roles, Stores: stores}, vars)
				if len(rest) != 0 {
					t.Fatalf("%d bytes after a messages answer", len(rest))
				}
				return resp
			}
			resp := ask(id, 100)
			if resp.Status != transcriptproto.StatusOK {
				t.Fatalf("%s %q", resp.Status, resp.Message)
			}
			if got := strings.Join(messageRows(resp.Messages), "\n"); got != strings.Join(wantConversation, "\n") {
				t.Fatalf("conversation:\n%s\nwant:\n%s", got, strings.Join(wantConversation, "\n"))
			}
			if resp.Agent != kind || resp.Session != id || resp.Truncated {
				t.Fatalf("agent %q session %q truncated %v", resp.Agent, resp.Session, resp.Truncated)
			}
			if resp.Messages[0].TimeNs == 0 {
				t.Errorf("the user entry carries no time; every fixture's store keeps one")
			}
			last := ask("", 1, RoleAssistant)
			if last.Status != transcriptproto.StatusOK || last.Session != id || strings.Join(messageRows(last.Messages), ",") != "assistant|A2" {
				t.Fatalf("newest session's last assistant entry: %+v", last)
			}
			if r := ask("no-such", 1); r.Status != transcriptproto.StatusNoSuchSession {
				t.Fatalf("an unknown session: %+v", r)
			}
		})
	}
}

// The answer's text is capped by the helper: spent from the newest entry
// back, the entry that does not fit keeps its beginning, older ones go, and
// the answer says it was cut and how much there was.
func TestMessagesAreCappedNewestFirst(t *testing.T) {
	root := t.TempDir()
	dir := "/w/repo/.harness-worktrees/aaaa"
	big := strings.Repeat("あ", transcriptproto.MessagesMaxBytes/3) // ~1 MiB of 3-byte runes
	line := func(role, text string) string {
		b, _ := json.Marshal(text)
		return `{"type":"` + role + `","cwd":"` + inJSON(dir) + `","message":{"role":"` + role + `","content":` + string(b) + `}}`
	}
	write(t, filepath.Join(root, "projects", claudedir.ProjectDirName(dir), "s1.jsonl"),
		line("user", "old")+"\n"+line("assistant", big)+"\n"+line("user", "newest")+"\n")
	resp, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpMessages, Dir: dir, Session: "s1", Last: 3,
		Stores: []transcriptproto.Store{{Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root})
	if resp.Status != transcriptproto.StatusOK || !resp.Truncated {
		t.Fatalf("%s truncated=%v", resp.Status, resp.Truncated)
	}
	if want := int64(len("old") + len(big) + len("newest")); resp.TotalSize != want {
		t.Fatalf("total %d, want %d", resp.TotalSize, want)
	}
	if len(resp.Messages) != 2 || resp.Messages[1].Text != "newest" {
		t.Fatalf("%d entries; want the big one (cut) and the newest", len(resp.Messages))
	}
	cut := resp.Messages[0]
	if cut.Size != int64(len(big)) || int64(len(cut.Text)) >= cut.Size || !strings.HasPrefix(big, cut.Text) || !json.Valid([]byte(`"`+cut.Text+`"`)) {
		t.Fatalf("the cut entry: %d of %d bytes", len(cut.Text), cut.Size)
	}
	var sum int
	for _, m := range resp.Messages {
		sum += len(m.Text)
	}
	if sum > transcriptproto.MessagesMaxBytes {
		t.Fatalf("%d bytes of text, past the cap", sum)
	}
	if r, _ := serve(t, transcriptproto.Request{Op: transcriptproto.OpMessages, Dir: dir, Session: "s1", Roles: []string{"speech"},
		Stores: []transcriptproto.Store{{Kind: "claude"}}}, map[string]string{"CLAUDE_CONFIG_DIR": root}); r.Status != transcriptproto.StatusBadRequest {
		t.Fatalf("an unknown role: %+v", r)
	}
}

// protobuf encoding for the agy fixture.
func pbKey(field, wire int) []byte { return binary.AppendUvarint(nil, uint64(field<<3|wire)) }
func pbVarintField(field int, v uint64) []byte {
	return binary.AppendUvarint(pbKey(field, 0), v)
}
func pbStr(field int, s string) []byte { return pbBytes(field, []byte(s)) }
func pbBytes(field int, b []byte) []byte {
	return append(binary.AppendUvarint(pbKey(field, 2), uint64(len(b))), b...)
}
func pbMsg(field int, parts ...[]byte) []byte { return pbBytes(field, cat(parts...)) }
func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// A tool call that failed can carry state.error as an object rather than a
// string. One such part must not fail the whole conversation (it did: the
// reader typed the field as a string and the runner answered store_error for
// every opencode session holding one failed call).
func TestOpencodeToolErrorMayBeAnObject(t *testing.T) {
	exp := `{"messages":[
	 {"type":"user","text":"U1","time":{"created":1}},
	 {"type":"assistant","time":{"created":2},"content":[
	  {"type":"tool","name":"bash","state":{"input":{"command":"ls"},"error":"plain failure"}},
	  {"type":"tool","name":"bash","state":{"input":{"command":"ls"},"error":{"name":"ToolError","message":"object failure"}}},
	  {"type":"text","text":"A1"}]}]}`
	var got []string
	err := opencodeMessages(strings.NewReader(exp), func(m Message) {
		got = append(got, string(m.Role)+"|"+m.Text)
	})
	if err != nil {
		t.Fatalf("opencodeMessages: %v", err)
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{"plain failure", `"message":"object failure"`, "assistant|A1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
}

// A local model's reasoning is one plain field, not OpenRouter's blocks.
func TestHarnessAgentPlainReasoning(t *testing.T) {
	var got []string
	line := haLine(1, "message", `{"role":"assistant","content":"A","reasoning_content":"T"}`)
	if err := harnessAgentMessages(strings.NewReader(line+"\n"), func(m Message) { got = append(got, m.Role+" "+m.Text) }); err != nil {
		t.Fatal(err)
	}
	if want := "thinking T|assistant A"; strings.Join(got, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(got, "|"), want)
	}
}
