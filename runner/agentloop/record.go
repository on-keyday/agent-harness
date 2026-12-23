//go:build linux

package agentloop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/harnessdirs"
)

// recorder appends the session to a file of its own, one JSON object a line:
// every message of the conversation as it is added, and what ended each turn.
type recorder struct {
	mu   sync.Mutex
	f    *os.File
	warn func(error) // called once, on the first write that fails
}

type recordLine struct {
	Time    time.Time      `json:"time"`
	Kind    string         `json:"kind"` // session, message, usage, error, turn_end
	Session *recordSession `json:"session,omitempty"`
	Message *chatMessage   `json:"message,omitempty"`
	Usage   *recordUsage   `json:"usage,omitempty"`
	Text    string         `json:"text,omitempty"`
}

type recordSession struct {
	TaskID string `json:"task_id,omitempty"`
	Dir    string `json:"dir"`
	Model  string `json:"model"`
}

type recordUsage struct {
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	CostUSD      *float64 `json:"cost_usd,omitempty"` // absent = not reported
}

// newRecorder creates the session's file under <state>/harness/harness-agent/.
func newRecorder(taskID string, warn func(error)) (*recorder, error) {
	state, err := harnessdirs.State()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(state, "harness-agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	name := "session"
	if taskID != "" && !strings.ContainsAny(taskID, "/\x00") {
		name = taskID
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%s-%d.jsonl", name, time.Now().UTC().Format("20060102T150405Z"), os.Getpid()))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &recorder{f: f, warn: warn}, nil
}

func (r *recorder) add(l recordLine) {
	l.Time = time.Now().UTC()
	b, err := json.Marshal(l)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		_, err = r.f.Write(append(b, '\n'))
	}
	if err != nil && r.warn != nil {
		r.warn(fmt.Errorf("session record %s: %w", r.f.Name(), err))
		r.warn = nil
	}
}

func (r *recorder) close() { _ = r.f.Close() }
