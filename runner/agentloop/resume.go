//go:build linux

package agentloop

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/on-keyday/agent-harness/runner/agentrecord"
	"github.com/on-keyday/agent-harness/runner/streamagent"
)

const (
	// recordWait is how long a resume waits for the process before it to leave
	// the conversation. When a runner stops or loses its connection the server
	// ends its tasks at once, and another runner on the machine, or the same one
	// reconnected, can start the resume while the runner still gives the old
	// process its 2s between SIGTERM and SIGKILL. The rest is margin, for one
	// whose runner died and which ends by itself.
	recordWait = 10 * time.Second
	recordPoll = 50 * time.Millisecond
)

var errRecordInUse = errors.New("another process is still in this conversation")

const noResultNote = "no result: the session ended before this was answered; it may have run, in whole or in part"

// history is what a session's record holds for the one that goes on with it.
type history struct {
	messages       []chatMessage // without the system message, which each run writes anew
	cost           float64
	uncostedTokens int64
	unreadable     int // lines
}

// resumeRecorder opens the newest record of this task that holds a conversation
// and goes on writing to it, so one file is one conversation. lock takes the
// record's lock.
func resumeRecorder(taskID, model string, warn func(error), lock func(*os.File) error) (*recorder, *history, error) {
	if !usableTaskID(taskID) {
		return nil, nil, errors.New("no task id, so no conversation to resume")
	}
	dir, err := agentrecord.Dir(os.Getenv)
	if err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(dir) // sorted; the name carries the time of the start
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	for _, e := range slices.Backward(entries) {
		if !strings.HasPrefix(e.Name(), taskID+"-") || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, err := os.OpenFile(filepath.Join(dir, e.Name()), os.O_RDWR|os.O_APPEND, 0)
		if err != nil {
			return nil, nil, err
		}
		h, torn, err := readHistory(f, model, lock)
		if err != nil || h == nil {
			_ = f.Close()
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", f.Name(), err)
			}
			continue // it ended before anything was said
		}
		if torn {
			if _, err := f.Write([]byte("\n")); err != nil {
				_ = f.Close()
				return nil, nil, err
			}
		}
		return &recorder{f: f, warn: warn}, h, nil
	}
	return nil, nil, errors.New("no conversation of this task is recorded on this host; start it without resuming the conversation")
}

// readHistory locks f and reads the conversation in it; nil when there is none.
// torn says that its last line was cut off.
func readHistory(f *os.File, model string, lock func(*os.File) error) (h *history, torn bool, err error) {
	if err := lock(f); err != nil {
		return nil, false, err
	}
	h = &history{}
	said, recorded := false, ""
	r := bufio.NewReader(f)
	for {
		line, rerr := r.ReadBytes('\n')
		if rerr != nil && rerr != io.EOF {
			return nil, false, rerr
		}
		if len(line) > 0 {
			torn = rerr == io.EOF
			var l recordLine
			if json.Unmarshal(line, &l) != nil {
				if strings.TrimSpace(string(line)) != "" {
					h.unreadable++
				}
			} else {
				switch {
				case l.Kind == "session" && l.Session != nil:
					recorded = l.Session.Model
				case l.Kind == "message" && l.Message != nil && l.Message.Role != "system":
					m := *l.Message
					if recorded != model {
						// One model's reasoning, and its signature, is no other's.
						m.ReasoningDetails, m.ReasoningContent = nil, ""
					}
					said = said || m.Role == "user" && !agentrecord.IsNote(m.Content.Text)
					h.messages = append(h.messages, m)
				case l.Kind == "usage" && l.Usage != nil:
					h.uncostedTokens += l.Usage.UncostedTokens
					if l.Usage.CostUSD != nil {
						h.cost += *l.Usage.CostUSD
					} else if l.Usage.UncostedTokens == 0 { // a record from before that field
						h.uncostedTokens += l.Usage.InputTokens + l.Usage.OutputTokens
					}
				case l.Kind == kindImagesDropped:
					dropImages(h.messages)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
	}
	if !said {
		return nil, torn, nil
	}
	h.messages = answered(h.messages)
	return h, torn, nil
}

func lockRecord(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errRecordInUse
	}
	return err
}

// waitLockRecord is lockRecord that gives the process holding f up to wait to
// leave.
func waitLockRecord(ctx context.Context, f *os.File, wait time.Duration, say io.Writer) error {
	err := lockRecord(f)
	if !errors.Is(err, errRecordInUse) {
		return err
	}
	fmt.Fprintf(say, "harness-agent: another process is still in this conversation; waiting up to %v for it to leave\n", wait)
	for over := time.Now().Add(wait); errors.Is(err, errRecordInUse) && time.Now().Before(over); err = lockRecord(f) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(recordPoll):
		}
	}
	return err
}

// answered gives every tool call its answer: a session that was killed leaves
// calls without one, and a provider refuses a request that holds such a call,
// or an answer to none.
func answered(in []chatMessage) []chatMessage {
	var out []chatMessage
	var open []string
	settle := func() {
		for _, id := range open {
			out = append(out, chatMessage{Role: "tool", ToolCallID: id, Content: chatContent{Text: noResultNote}})
		}
		open = nil
	}
	for _, m := range in {
		if m.Role == "tool" {
			if i := slices.Index(open, m.ToolCallID); i >= 0 {
				open = slices.Delete(open, i, i+1)
				out = append(out, m)
			}
			continue
		}
		settle()
		out = append(out, m)
		for _, c := range m.ToolCalls {
			open = append(open, c.ID)
		}
	}
	settle()
	return out
}

// events is the conversation as the chats show it.
func (h *history) events() []streamagent.Event {
	var evs []streamagent.Event
	names := map[string]string{} // of the calls being answered
	for _, m := range h.messages {
		switch m.Role {
		case "user":
			// What the loop put in itself is not shown as the operator's words.
			if !agentrecord.IsNote(m.Content.Text) {
				evs = append(evs, streamagent.Event{Kind: streamagent.EventUserText, Text: m.Content.Text})
			}
		case "assistant":
			if m.Content.Text != "" {
				evs = append(evs, streamagent.Event{Kind: streamagent.EventText, Text: m.Content.Text})
			}
			for _, c := range m.ToolCalls {
				names[c.ID] = c.Function.Name
				evs = append(evs, streamagent.Event{Kind: streamagent.EventToolStart, Tool: c.Function.Name, Args: c.Function.Arguments})
			}
		case "tool":
			evs = append(evs, streamagent.Event{Kind: streamagent.EventToolEnd, Tool: names[m.ToolCallID], Result: m.Content.Text})
		}
	}
	return evs
}

// UnmarshalJSON reads what MarshalJSON writes, and nothing else.
func (c *chatContent) UnmarshalJSON(b []byte) error {
	*c = chatContent{}
	if len(b) == 0 || b[0] != '[' {
		return json.Unmarshal(b, &c.Text)
	}
	var parts []contentPart
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}
	for _, p := range parts {
		switch {
		case p.Type == "text":
			c.Text += p.Text
		case p.Type == "image_url" && p.ImageURL != nil:
			typ, data, ok := strings.Cut(strings.TrimPrefix(p.ImageURL.URL, "data:"), ";base64,")
			if !ok || !slices.Contains(imageTypes, typ) {
				return errors.New("an image that is not embedded")
			}
			raw, err := base64.StdEncoding.DecodeString(data)
			if err != nil {
				return err
			}
			c.Images = append(c.Images, chatImage{Type: typ, Data: raw})
		default:
			return fmt.Errorf("a content part of type %q", p.Type)
		}
	}
	return nil
}
