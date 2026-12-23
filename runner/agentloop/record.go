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

	"github.com/on-keyday/agent-harness/runner/agentrecord"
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
	Kind    string         `json:"kind"` // session (again at each resume), message, usage, error, turn_end, images_dropped
	Session *recordSession `json:"session,omitempty"`
	Message *chatMessage   `json:"message,omitempty"`
	Usage   *recordUsage   `json:"usage,omitempty"`
	Text    string         `json:"text,omitempty"`
}

// kindImagesDropped says that the images recorded so far left the conversation.
const kindImagesDropped = "images_dropped"

type recordSession struct {
	TaskID string `json:"task_id,omitempty"`
	Dir    string `json:"dir"`
	Model  string `json:"model"`
	Resume bool   `json:"resume,omitempty"`
}

type recordUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	// CachedTokens and CacheWriteTokens are the parts of InputTokens read from
	// the provider's cache and written to it.
	CachedTokens     int64    `json:"cached_tokens,omitempty"`
	CacheWriteTokens int64    `json:"cache_write_tokens,omitempty"`
	CostUSD          *float64 `json:"cost_usd,omitempty"` // absent = not reported
	// UncostedTokens is the part of the tokens with no reported cost.
	UncostedTokens int64 `json:"uncosted_tokens,omitempty"`
}

// newRecorder creates the session's file under <state>/harness/harness-agent/.
func newRecorder(taskID string, warn func(error)) (*recorder, error) {
	dir, err := agentrecord.Dir(os.Getenv)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	name := "session"
	if usableTaskID(taskID) {
		name = taskID
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%s-%d.jsonl", name, time.Now().UTC().Format("20060102T150405Z"), os.Getpid()))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockRecord(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &recorder{f: f, warn: warn}, nil
}

func usableTaskID(id string) bool { return id != "" && !strings.ContainsAny(id, "/\x00") }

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
