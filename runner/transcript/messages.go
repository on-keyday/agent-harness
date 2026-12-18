package transcript

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// The roles a conversation entry takes, in every store. They are the helper
// protocol's words (transcriptproto) and the wire's (TranscriptRole): the
// stores map their own record kinds onto these, and nothing past the helper
// knows a store's names for them.
const (
	RoleAssistant  = "assistant"   // text the agent wrote to the user
	RoleUser       = "user"        // a user turn (the prompt, a typed message)
	RoleToolUse    = "tool_use"    // a tool call: Name is the tool, Text its input
	RoleToolResult = "tool_result" // a tool's output: Name is the tool when the store says
	RoleThinking   = "thinking"    // the agent's reasoning, where the store keeps it as text
)

// Roles lists every role, in the wire enum's order.
var Roles = []string{RoleAssistant, RoleUser, RoleToolUse, RoleToolResult, RoleThinking}

// Message is one entry of a session's conversation.
//
// A turn the agent ended with tool calls and no text of its own (claude,
// codex, pi and agy write such turns; kiro and opencode too) has no
// assistant entry: it is its tool_use entries, and the last assistant entry
// is the last text the agent wrote before them.
type Message struct {
	Role string
	Name string // tool name for tool_use / tool_result; "" when the store has none
	Text string
	Time time.Time // zero when the store keeps none for the entry
	// ID pairs a call with its result: on tool_use the call's own id, on
	// tool_result the id of the call it answers. "" where the reader does not
	// pair them (only the stores timing.go measures do).
	ID string
}

// messageRing keeps the last n messages whose role keep admits.
type messageRing struct {
	keep func(role string) bool
	n    int
	buf  []Message
}

func (r *messageRing) emit(m Message) {
	if (m.Text == "" && m.Role != RoleToolUse) || !r.keep(m.Role) {
		return
	}
	if len(r.buf) == r.n {
		copy(r.buf, r.buf[1:])
		r.buf = r.buf[:r.n-1]
	}
	r.buf = append(r.buf, m)
}

// LastMessages returns the last n entries of session id in dir whose role is
// in roles (every role when roles is empty), oldest first. Only n are ever
// held, so a long session is read through, never kept.
func LastMessages(st Store, dir, id string, roles []string, n int) ([]Message, error) {
	keep := func(string) bool { return true }
	if len(roles) > 0 {
		set := map[string]bool{}
		for _, r := range roles {
			set[r] = true
		}
		keep = func(r string) bool { return set[r] }
	}
	ring := &messageRing{keep: keep, n: max(n, 1)}
	if err := st.EachMessage(dir, id, ring.emit); err != nil {
		return nil, err
	}
	return ring.buf, nil
}

// eachJSONLine hands every line of r that parses as a JSON object to visit.
// A line longer than jsonLineMax is skipped unread — a store's single record
// can hold a whole file a tool read, but not past this — and a line that does
// not parse is skipped, as the replay of a resumed stream task does: one bad
// line must not cost the rest.
func eachJSONLine(r io.Reader, visit func(map[string]json.RawMessage)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, skip, err := readLineBounded(br, jsonLineMax)
		if len(line) > 0 && !skip {
			var obj map[string]json.RawMessage
			if json.Unmarshal(line, &obj) == nil {
				visit(obj)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

const jsonLineMax = 64 << 20

// readLineBounded reads one line; past max bytes the rest of it is read and
// dropped, and skip reports that.
func readLineBounded(br *bufio.Reader, max int) (line []byte, skip bool, err error) {
	for {
		chunk, isPrefix, e := br.ReadLine()
		if !skip {
			line = append(line, chunk...)
			if len(line) > max {
				line, skip = nil, true
			}
		}
		if e != nil {
			return line, skip, e
		}
		if !isPrefix {
			return line, skip, nil
		}
	}
}

// jsonText is a JSON value as message text: a string as itself, anything
// else (an object of tool arguments, say) as its JSON.
func jsonText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// textParts joins the text of a content value that is either a string or a
// list of parts ({"type":"text"|"input_text"|"output_text","text":...}):
// how claude, codex, pi and opencode all carry a block of text.
func textParts(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text    *string         `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return jsonText(raw)
	}
	var out []string
	for _, p := range parts {
		switch {
		case p.Text != nil:
			out = append(out, *p.Text)
		case len(p.Content) > 0:
			out = append(out, textParts(p.Content))
		}
	}
	return strings.Join(out, "\n")
}

// --- claude -----------------------------------------------------------------

// claudeMessages reads a claude session file: user and assistant records,
// each a message whose content is a string or a list of blocks (text,
// tool_use, tool_result, thinking). Meta records (injected context) and
// sidechain records (a subagent's, kept in its own file since 2.x) are not
// the conversation and are skipped. Entries come in file order: a rewind
// leaves the abandoned branch in the file, and it is listed too.
func claudeMessages(r io.Reader, emit func(Message)) error {
	return eachJSONLine(r, func(o map[string]json.RawMessage) {
		typ := jsonString(o["type"])
		if typ != "user" && typ != "assistant" {
			return
		}
		var meta, side bool
		_ = json.Unmarshal(o["isMeta"], &meta)
		_ = json.Unmarshal(o["isSidechain"], &side)
		if meta || side {
			return
		}
		var msg struct {
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(o["message"], &msg) != nil {
			return
		}
		at := jsonTime(o["timestamp"])
		var s string
		if json.Unmarshal(msg.Content, &s) == nil {
			emit(Message{Role: typ, Text: s, Time: at})
			return
		}
		var blocks []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			Name     string          `json:"name"`
			ID       string          `json:"id"`
			Input    json.RawMessage `json:"input"`
			UseID    string          `json:"tool_use_id"`
			Content  json.RawMessage `json:"content"`
		}
		if json.Unmarshal(msg.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				emit(Message{Role: typ, Text: b.Text, Time: at})
			case "thinking":
				emit(Message{Role: RoleThinking, Text: b.Thinking, Time: at})
			case "tool_use":
				emit(Message{Role: RoleToolUse, Name: b.Name, Text: jsonText(b.Input), Time: at, ID: b.ID})
			case "tool_result":
				emit(Message{Role: RoleToolResult, Text: textParts(b.Content), Time: at, ID: b.UseID})
			}
		}
	})
}

// --- codex ------------------------------------------------------------------

// codexMessages reads a codex rollout: its response_item records are the
// conversation the model saw. message (user / assistant; developer and system
// messages are instructions, not turns), reasoning (its summary, when codex
// kept one in clear: most are encrypted and give nothing), the tool calls
// (function_call, custom_tool_call, local_shell_call, web_search_call) and
// their outputs, named after the call they answer.
func codexMessages(r io.Reader, emit func(Message)) error {
	names := map[string]string{}
	return eachJSONLine(r, func(o map[string]json.RawMessage) {
		if jsonString(o["type"]) != "response_item" {
			return
		}
		var p struct {
			Type      string          `json:"type"`
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			Summary   json.RawMessage `json:"summary"`
			Name      string          `json:"name"`
			CallID    string          `json:"call_id"`
			Arguments json.RawMessage `json:"arguments"`
			Input     json.RawMessage `json:"input"`
			Action    json.RawMessage `json:"action"`
			Output    json.RawMessage `json:"output"`
		}
		if json.Unmarshal(o["payload"], &p) != nil {
			return
		}
		at := jsonTime(o["timestamp"])
		switch p.Type {
		case "message":
			if p.Role == RoleUser || p.Role == RoleAssistant {
				emit(Message{Role: p.Role, Text: textParts(p.Content), Time: at})
			}
		case "reasoning":
			text := textParts(p.Summary)
			if text == "" {
				text = textParts(p.Content)
			}
			emit(Message{Role: RoleThinking, Text: text, Time: at})
		case "function_call", "custom_tool_call":
			names[p.CallID] = p.Name
			in := p.Arguments
			if len(in) == 0 {
				in = p.Input
			}
			emit(Message{Role: RoleToolUse, Name: p.Name, Text: jsonText(in), Time: at, ID: p.CallID})
		case "local_shell_call":
			names[p.CallID] = "shell"
			emit(Message{Role: RoleToolUse, Name: "shell", Text: jsonText(p.Action), Time: at, ID: p.CallID})
		case "web_search_call":
			emit(Message{Role: RoleToolUse, Name: "web_search", Text: jsonText(p.Action), Time: at})
		case "function_call_output", "custom_tool_call_output", "local_shell_call_output":
			emit(Message{Role: RoleToolResult, Name: names[p.CallID], Text: codexOutput(p.Output), Time: at, ID: p.CallID})
		}
	})
}

// codexOutput is a tool output: a string, a list of parts, or an object
// holding either as its content (or output).
func codexOutput(raw json.RawMessage) string {
	var obj struct {
		Content json.RawMessage `json:"content"`
		Output  json.RawMessage `json:"output"`
	}
	if len(raw) > 0 && raw[0] == '{' && json.Unmarshal(raw, &obj) == nil {
		if len(obj.Content) > 0 {
			return textParts(obj.Content)
		}
		if len(obj.Output) > 0 {
			return textParts(obj.Output)
		}
	}
	return textParts(raw)
}

// --- pi ---------------------------------------------------------------------

// piMessages reads a pi session: message records whose message is a user
// turn, an assistant turn (blocks: text, thinking, toolCall) or a toolResult.
// System messages are the prompt pi sends, not a turn.
func piMessages(r io.Reader, emit func(Message)) error {
	return eachJSONLine(r, func(o map[string]json.RawMessage) {
		if jsonString(o["type"]) != "message" {
			return
		}
		var m struct {
			Role       string          `json:"role"`
			Content    json.RawMessage `json:"content"`
			ToolName   string          `json:"toolName"`
			ToolCallID string          `json:"toolCallId"`
		}
		if json.Unmarshal(o["message"], &m) != nil {
			return
		}
		at := jsonTime(o["timestamp"])
		switch m.Role {
		case "user":
			emit(Message{Role: RoleUser, Text: textParts(m.Content), Time: at})
		case "toolResult":
			emit(Message{Role: RoleToolResult, Name: m.ToolName, Text: textParts(m.Content), Time: at, ID: m.ToolCallID})
		case "assistant":
			var blocks []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Thinking  string          `json:"thinking"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(m.Content, &blocks) != nil {
				emit(Message{Role: RoleAssistant, Text: textParts(m.Content), Time: at})
				return
			}
			for _, b := range blocks {
				switch b.Type {
				case "text":
					emit(Message{Role: RoleAssistant, Text: b.Text, Time: at})
				case "thinking":
					emit(Message{Role: RoleThinking, Text: b.Thinking, Time: at})
				case "toolCall":
					emit(Message{Role: RoleToolUse, Name: b.Name, Text: jsonText(b.Arguments), Time: at, ID: b.ID})
				}
			}
		}
	})
}

// --- kiro -------------------------------------------------------------------

// kiroMessages reads a kiro V3 messages.jsonl: each record's payload is a
// user turn, an assistant entry — operationType Say is text to the user,
// Reasoning its reasoning — a tool_call or a tool_result (named after its
// call). The rest (hooks, notes, usage, turn bounds) is bookkeeping.
//
// Every record has a timestamp (RFC 3339, ms); a call and its result carry
// the same toolCallId. A result is written when the call ended (3.8.2,
// 2026-12-19: `sleep 7` read 7.14 s call to result; a call a human was asked
// to approve ends when they answered).
func kiroMessages(r io.Reader, emit func(Message)) error {
	names := map[string]string{}
	return eachJSONLine(r, func(o map[string]json.RawMessage) {
		var p struct {
			Type          string          `json:"type"`
			Content       json.RawMessage `json:"content"`
			OperationType string          `json:"operationType"`
			ToolCallID    string          `json:"toolCallId"`
			ToolName      string          `json:"toolName"`
			Args          json.RawMessage `json:"args"`
		}
		if json.Unmarshal(o["payload"], &p) != nil {
			return
		}
		at := jsonTime(o["timestamp"])
		switch p.Type {
		case "user":
			emit(Message{Role: RoleUser, Text: textParts(p.Content), Time: at})
		case "assistant":
			role := RoleAssistant
			if p.OperationType == "Reasoning" {
				role = RoleThinking
			}
			emit(Message{Role: role, Text: textParts(p.Content), Time: at})
		case "tool_call":
			names[p.ToolCallID] = p.ToolName
			emit(Message{Role: RoleToolUse, Name: p.ToolName, Text: jsonText(p.Args), Time: at, ID: p.ToolCallID})
		case "tool_result":
			emit(Message{Role: RoleToolResult, Name: names[p.ToolCallID], Text: textParts(p.Content), Time: at, ID: p.ToolCallID})
		}
	})
}

// --- opencode ---------------------------------------------------------------

// opencodeMessages reads `opencode session export`. 2.x writes each message
// as {type: user, text} or {type: assistant, content: [parts]}; 1.x as
// {info: {role}, parts: [...]}. A part is text, reasoning or a tool (name or
// tool, and a state holding its input and output). System messages (opencode
// telling the model its tools changed) are not turns.
//
// Times, in ms (2.4.2, read off real exports on a runner host 2026-12-19): a
// message has time.created (a user turn: when sent; an answer: when the
// request started), and an answer time.completed and, in newer sessions,
// time.streamed (the model's output ended; completed comes after the answer's
// tool calls ran). A reasoning or tool part has its own time.created and
// time.completed; a tool's are when the call was made and when it ended
// (`sleep 7` read 7.18 s), so its call is stamped created and its result
// completed. Text parts have no time: text is stamped when the answer's
// next timed part was created (the text was written before it), else when
// the answer's output ended (streamed, else completed). A tool part whose
// call has not ended has no completed time; its result then has no time and
// is not paired, so the call counts as open.
func opencodeMessages(r io.Reader, emit func(Message)) error {
	var exp struct {
		Messages []struct {
			Type    string         `json:"type"`
			Text    string         `json:"text"`
			Time    opencodeTime   `json:"time"`
			Content []opencodePart `json:"content"`
			Info    *struct {
				Role string       `json:"role"`
				Time opencodeTime `json:"time"`
			} `json:"info"`
			Parts []opencodePart `json:"parts"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r).Decode(&exp); err != nil {
		return err
	}
	for i, m := range exp.Messages {
		role, mt, parts := m.Type, m.Time, m.Content
		if m.Info != nil {
			role, mt, parts = m.Info.Role, m.Info.Time, m.Parts
		}
		at := opencodeAt(mt.Created)
		said := opencodeAt(mt.Streamed, mt.Completed, mt.Created)
		switch role {
		case "user":
			if m.Text != "" {
				emit(Message{Role: RoleUser, Text: m.Text, Time: at})
			}
			for _, p := range parts {
				if p.Type == "text" {
					emit(Message{Role: RoleUser, Text: p.Text, Time: at})
				}
			}
		case "assistant":
			// next[j]: the first part after j with a time of its own.
			next := make([]time.Time, len(parts))
			for j, after := len(parts)-1, said; j >= 0; j-- {
				next[j] = after
				if t := opencodeAt(parts[j].Time.Created); !t.IsZero() {
					after = t
				}
			}
			for j, p := range parts {
				switch p.Type {
				case "text":
					emit(Message{Role: RoleAssistant, Text: p.Text, Time: next[j]})
				case "reasoning":
					emit(Message{Role: RoleThinking, Text: p.Text, Time: opencodeAt(p.Time.Completed, mt.Streamed, mt.Completed, mt.Created)})
				case "tool":
					name := p.Name
					if name == "" {
						name = p.Tool
					}
					// The call and its result are one part, so the part's
					// place pairs them; its id is the provider's call id,
					// which nothing says is unique in a session.
					id := fmt.Sprintf("%d.%d", i, j)
					emit(Message{Role: RoleToolUse, Name: name, Text: jsonText(p.State.Input), Time: opencodeAt(p.Time.Created, mt.Created), ID: id})
					out := textParts(p.State.Content)
					if out == "" {
						out = jsonText(p.State.Output)
					}
					if out == "" {
						out = jsonText(p.State.Error)
					}
					res := Message{Role: RoleToolResult, Name: name, Text: out, Time: opencodeAt(p.Time.Completed)}
					if !res.Time.IsZero() {
						res.ID = id
					}
					emit(res)
				}
			}
		}
	}
	return nil
}

type opencodeTime struct {
	Created   int64 `json:"created"`
	Completed int64 `json:"completed"`
	Streamed  int64 `json:"streamed"`
}

// opencodeAt is the first of ms that is set, as a time; zero when none is.
func opencodeAt(ms ...int64) time.Time {
	for _, v := range ms {
		if v > 0 {
			return time.UnixMilli(v)
		}
	}
	return time.Time{}
}

type opencodePart struct {
	Type  string       `json:"type"`
	Text  string       `json:"text"`
	Name  string       `json:"name"`
	Tool  string       `json:"tool"`
	Time  opencodeTime `json:"time"`
	State struct {
		Input   json.RawMessage `json:"input"`
		Output  json.RawMessage `json:"output"`
		Content json.RawMessage `json:"content"`
		// A string in one export and an object ({name, message, ...}) in
		// another; a typed string field failed the WHOLE conversation on the
		// first tool call that had failed the second way.
		Error json.RawMessage `json:"error"`
	} `json:"state"`
}
