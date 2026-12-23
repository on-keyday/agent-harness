package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/agentrecord"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// newHarnessAgent reads harness-agent's records: one JSON-lines file a
// conversation, whose first line, and one more at each resume, is a session
// line naming the directory and the model. A session's id is its file's name.
func newHarnessAgent(getenv func(string) string) (Store, error) {
	dir, err := agentrecord.Dir(getenv)
	if err != nil {
		return nil, err
	}
	return &usageLineStore{usage: harnessAgentUsage, lineStore: &lineStore{
		agent:    agentrecord.Agent,
		messages: harnessAgentMessages,
		candidates: func(string) ([]string, error) {
			entries, err := os.ReadDir(dir)
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			var out []string
			for _, e := range entries {
				if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".jsonl") {
					out = append(out, filepath.Join(dir, e.Name()))
				}
			}
			return out, nil
		},
		header: func(path string) (header, bool) {
			h := header{id: strings.TrimSuffix(filepath.Base(path), ".jsonl")}
			headerLines(path, 1, func(o map[string]json.RawMessage) bool {
				var s struct {
					Dir string `json:"dir"`
				}
				if jsonString(o["kind"]) == "session" && json.Unmarshal(o["session"], &s) == nil {
					h.cwd, h.created = s.Dir, jsonTime(o["time"])
				}
				return true
			})
			return h, h.cwd != ""
		},
		companions: func(main, _ string) (string, []string) {
			return filepath.Dir(main), []string{filepath.Base(main)}
		},
	}}, nil
}

// harnessAgentMessages reads the message lines. The loop runs an answer's
// calls one after another and writes each result as its call ends, so a call
// after the first began when the result before it was written; it is handed on
// there, with that time. A call that has no result was cut off by a kill.
func harnessAgentMessages(r io.Reader, emit func(Message)) error {
	names := map[string]string{}
	var waiting []Message // the answer's calls not begun yet
	begin := func(at time.Time) {
		if len(waiting) > 0 {
			waiting[0].Time = at
			emit(waiting[0])
			waiting = waiting[1:]
		}
	}
	flush := func() {
		for len(waiting) > 0 {
			begin(waiting[0].Time)
		}
	}
	err := eachJSONLine(r, func(o map[string]json.RawMessage) {
		if jsonString(o["kind"]) != "message" {
			return
		}
		var m struct {
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			CallID    string          `json:"tool_call_id"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
			Reasoning []struct {
				Text    string `json:"text"`
				Summary string `json:"summary"`
			} `json:"reasoning_details"`
			Thinking string `json:"reasoning_content"`
		}
		if json.Unmarshal(o["message"], &m) != nil {
			return
		}
		at := jsonTime(o["time"])
		if m.Role == "tool" {
			emit(Message{Role: RoleToolResult, Name: names[m.CallID], Text: textParts(m.Content), Time: at, ID: m.CallID})
			begin(at)
			return
		}
		flush()
		switch m.Role {
		case "user":
			if text := textParts(m.Content); !agentrecord.IsNote(text) {
				emit(Message{Role: RoleUser, Text: text, Time: at})
			}
		case "assistant":
			for _, d := range m.Reasoning {
				emit(Message{Role: RoleThinking, Text: d.Text + d.Summary, Time: at})
			}
			if len(m.Reasoning) == 0 {
				emit(Message{Role: RoleThinking, Text: m.Thinking, Time: at})
			}
			emit(Message{Role: RoleAssistant, Text: textParts(m.Content), Time: at})
			for _, c := range m.ToolCalls {
				names[c.ID] = c.Function.Name
				waiting = append(waiting, Message{Role: RoleToolUse, Name: c.Function.Name, Text: c.Function.Arguments, Time: at, ID: c.ID})
			}
			begin(at)
		}
	})
	flush()
	return err
}

// harnessAgentUsage counts the usage lines, one a model call, under the model
// of the session line before it. input_tokens has the cached ones in it.
func harnessAgentUsage(r *usageLines, line []byte) {
	if !bytes.Contains(line, []byte(`"usage"`)) && !bytes.Contains(line, []byte(`"session"`)) {
		return
	}
	var l struct {
		Kind    string `json:"kind"`
		Session struct {
			Model string `json:"model"`
		} `json:"session"`
		Usage *struct {
			Input      uint64   `json:"input_tokens"`
			Output     uint64   `json:"output_tokens"`
			Cached     uint64   `json:"cached_tokens"`
			CacheWrite uint64   `json:"cache_write_tokens"`
			CostUSD    *float64 `json:"cost_usd"`
			Uncosted   uint64   `json:"uncosted_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(line, &l); err != nil {
		r.bad(err, l.Kind == "usage")
		return
	}
	switch {
	case l.Kind == "session":
		r.fs.Model = l.Session.Model
	case l.Kind == "usage" && l.Usage != nil:
		u := l.Usage
		read := min(u.Input, u.Cached)
		written := min(u.Input-read, u.CacheWrite)
		r.count("", r.fs.Model, false, transcriptproto.UsageTokens{
			Input: u.Input - read - written, Output: u.Output, CacheRead: read, CacheCreation: written})
		c := &r.ss.Cost
		if u.CostUSD != nil {
			c.Seen, c.USD = true, min(c.USD+*u.CostUSD, usageCostMax)
		}
		c.Unknown = c.Unknown || u.CostUSD == nil || u.Uncosted > 0
	}
}
