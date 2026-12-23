//go:build linux

package agentloop

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The request. These structs are all that is ever sent (design §5): nothing
// here is a map or a raw message, so text from the sandbox can only become a
// string value.

type chatRequest struct {
	Model     string        `json:"model"`
	Messages  []chatMessage `json:"messages"`
	Tools     []toolDef     `json:"tools"`
	MaxTokens int           `json:"max_tokens"`
	Stream    bool          `json:"stream"`
	Plugins   []plugin      `json:"plugins,omitempty"`

	StreamOptions *streamOptions `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type plugin struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// fixedPlugins is the same in every request. An account's defaults apply to a
// request that does not name a plugin: web would search on the provider's side,
// context-compression would drop part of the conversation without saying so.
var fixedPlugins = []plugin{{ID: "web"}, {ID: "context-compression"}}

type chatMessage struct {
	Role       string      `json:"role"`
	Content    chatContent `json:"content"`
	ToolCalls  []toolCall  `json:"tool_calls,omitempty"`
	ToolCallID string      `json:"tool_call_id,omitempty"`
	// ReasoningDetails goes back as it came: some models refuse a tool result
	// whose call has lost the reasoning (and its signature) before it.
	ReasoningDetails []reasoningDetail `json:"reasoning_details,omitempty"`
	// ReasoningContent is the same from a server that sends plain text.
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

// chatContent is a string, or for a user message with images, a list of parts.
type chatContent struct {
	Text   string
	Images []chatImage
}

type chatImage struct {
	Type string // one of imageTypes
	Data []byte
}

type contentPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *imageURLPart `json:"image_url,omitempty"`
}

type imageURLPart struct {
	URL string `json:"url"`
}

func (c chatContent) MarshalJSON() ([]byte, error) {
	if len(c.Images) == 0 {
		return json.Marshal(c.Text)
	}
	parts := []contentPart{{Type: "text", Text: c.Text}}
	for _, im := range c.Images {
		parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURLPart{
			URL: "data:" + im.Type + ";base64," + base64.StdEncoding.EncodeToString(im.Data)}})
	}
	return json.Marshal(parts)
}

type toolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function functionCall `json:"function"`
}

type functionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type reasoningDetail struct {
	Type      string `json:"type"`
	ID        string `json:"id,omitempty"`
	Format    string `json:"format,omitempty"`
	Index     *int   `json:"index,omitempty"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Data      string `json:"data,omitempty"`
}

type toolDef struct {
	Type     string      `json:"type"` // always "function"
	Function functionDef `json:"function"`
}

type functionDef struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Parameters  objectSpec `json:"parameters"`
}

type objectSpec struct {
	Type       string              `json:"type"`
	Properties map[string]propSpec `json:"properties"` // literals of tools.go only
	Required   []string            `json:"required"`
}

type propSpec struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

// The answer.

type completion struct {
	Text             string
	Reasoning        string
	ReasoningDetails []reasoningDetail
	ReasoningContent string
	ToolCalls        []toolCall
	FinishReason     string
	Usage            usage
}

type usage struct {
	InputTokens  int64 // cached ones included
	OutputTokens int64
	// The parts of InputTokens read from the provider's cache, and written to it.
	CachedTokens, CacheWriteTokens int64
	// CostUSD is meaningful only with CostReported: 0 is a price too.
	CostUSD      float64
	CostReported bool
	// Uncosted is the tokens, in and out, of the attempts with no reported cost.
	Uncosted int64
}

type wireUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	PromptDetails    struct {
		Cached     int64 `json:"cached_tokens"`
		CacheWrite int64 `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	Cost        *float64 `json:"cost"`
	IsBYOK      bool     `json:"is_byok"`
	CostDetails *struct {
		Upstream *float64 `json:"upstream_inference_cost"`
	} `json:"cost_details"`
}

type wireError struct {
	Code     json.RawMessage `json:"code"` // a number, or from some hosts a string
	Message  string          `json:"message"`
	Metadata struct {
		ErrorType string `json:"error_type"`
	} `json:"metadata"`
}

type wireChunk struct {
	Error   *wireError `json:"error"`
	Usage   *wireUsage `json:"usage"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Content          string            `json:"content"`
			Reasoning        string            `json:"reasoning"`
			ReasoningContent string            `json:"reasoning_content"`
			ReasoningDetails []reasoningDetail `json:"reasoning_details"`
			ToolCalls        []struct {
				Index    int          `json:"index"`
				ID       string       `json:"id"`
				Function functionCall `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

// providerError is a request the provider answered with an error, or did not
// answer.
type providerError struct {
	status     int // 0 = no HTTP answer
	kind       string
	message    string
	retryAfter time.Duration
	retry      bool
}

func (e *providerError) Error() string {
	var b strings.Builder
	b.WriteString("provider")
	if e.status != 0 {
		fmt.Fprintf(&b, " answered %d", e.status)
	}
	if e.kind != "" {
		fmt.Fprintf(&b, " (%s)", e.kind)
	}
	b.WriteString(": " + e.message)
	return b.String()
}

const (
	maxAttempts      = 5
	maxRetryWait     = time.Minute
	maxErrorBody     = 64 << 10
	maxAnswerBytes   = 32 << 20 // one streamed answer, whole
	streamIdleLimit  = 5 * time.Minute
	maxToolCallIndex = 128
)

type provider struct {
	url    string
	key    string
	client *http.Client
	// backoff is the wait before retry n (from 1); a test shortens it.
	backoff func(n int) time.Duration
	idle    time.Duration
}

func newProvider(cfg Config, key string) *provider {
	return &provider{
		url: strings.TrimRight(cfg.BaseURL, "/") + "/chat/completions",
		key: key,
		client: &http.Client{
			// Not followed: the answer to a redirect is the redirect, which
			// is then not a 200 and so an error.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		backoff: func(n int) time.Duration { return time.Second << (n - 1) },
		idle:    streamIdleLimit,
	}
}

// streamHooks are told what arrives while a call runs.
type streamHooks struct {
	// delta reports n more characters of phase ("thinking", "text",
	// "tool_input"), tool naming the call being written.
	delta func(phase, tool string, n int)
	retry func(err error, wait time.Duration)
}

// complete makes one model call, retrying what may pass (429, 5xx, a broken
// connection) up to maxAttempts times. On error the completion holds what had
// arrived of the last attempt, and the usage of all of them: one that broke half
// way may have been paid for.
func (p *provider) complete(ctx context.Context, req chatRequest, h streamHooks) (completion, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return completion{}, err
	}
	var spent usage
	for n := 1; ; n++ {
		c, err := p.attempt(ctx, body, h)
		u := c.used(req)
		spent.InputTokens += u.InputTokens
		spent.OutputTokens += u.OutputTokens
		spent.CachedTokens += u.CachedTokens
		spent.CacheWriteTokens += u.CacheWriteTokens
		spent.CostUSD += u.CostUSD
		if u.CostReported {
			spent.CostReported = true
		} else {
			spent.Uncosted += u.InputTokens + u.OutputTokens
		}
		c.Usage = spent
		var pe *providerError
		if err == nil || ctx.Err() != nil || !errors.As(err, &pe) || !pe.retry || n == maxAttempts {
			if err != nil && ctx.Err() != nil {
				err = ctx.Err()
			}
			return c, err
		}
		wait := max(p.backoff(n), pe.retryAfter)
		if wait > maxRetryWait {
			return c, err
		}
		h.retry(err, wait)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return c, ctx.Err()
		}
	}
}

// imageTokens stands for an image in an estimate.
const imageTokens = 1500

// used is what one attempt cost. The provider reports it in a stream's last
// chunk, so for one cut short it is an estimate, four bytes a token.
func (c completion) used(req chatRequest) usage {
	u := c.Usage
	if u.InputTokens != 0 || u.OutputTokens != 0 || u.CostReported {
		return u
	}
	if c.Text == "" && c.Reasoning == "" && len(c.ToolCalls) == 0 {
		return u // nothing came back: a refused or failed request
	}
	size := func(text string, calls []toolCall) int64 {
		n := len(text)
		for _, t := range calls {
			n += len(t.Function.Arguments)
		}
		return int64(n / 4)
	}
	u.OutputTokens = size(c.Text+c.Reasoning, c.ToolCalls)
	for _, m := range req.Messages {
		u.InputTokens += size(m.Content.Text, m.ToolCalls) + imageTokens*int64(len(m.Content.Images))
	}
	return u
}

func (p *provider) attempt(ctx context.Context, body []byte, h streamHooks) (completion, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var silent atomic.Bool
	idle := time.AfterFunc(p.idle, func() { silent.Store(true); cancel() })
	defer idle.Stop()
	broke := func(err error) *providerError {
		if silent.Load() {
			return &providerError{message: fmt.Sprintf("nothing arrived for %s", p.idle), retry: true}
		}
		return &providerError{message: p.redact(err.Error()), retry: true}
	}

	var c completion
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(body))
	if err != nil {
		return c, err
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := p.client.Do(req)
	if err != nil {
		return c, broke(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c, p.httpError(resp)
	}
	err = readStream(&progressReader{r: resp.Body, tick: func() { idle.Reset(p.idle) }}, &c, h)
	if err != nil {
		var pe *providerError
		if silent.Load() || !errors.As(err, &pe) {
			return c, broke(err)
		}
		pe.message = p.redact(pe.message)
	}
	return c, err
}

type progressReader struct {
	r    io.Reader
	tick func()
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.tick()
	}
	return n, err
}

// redact takes the key out of text that is shown and recorded.
func (p *provider) redact(s string) string { return strings.ReplaceAll(s, p.key, "[key]") }

func retryStatus(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500
}

func (p *provider) httpError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	e := &providerError{status: resp.StatusCode, retry: retryStatus(resp.StatusCode)}
	var body struct {
		Error *wireError `json:"error"`
	}
	if json.Unmarshal(b, &body) == nil && body.Error != nil && body.Error.Message != "" {
		e.message, e.kind = body.Error.Message, body.Error.Metadata.ErrorType
	} else if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		e.message = "a redirect, which is not followed"
	} else {
		e.message = clip(strings.TrimSpace(string(b)), 500)
	}
	e.message = p.redact(e.message)
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		e.retryAfter = time.Duration(s) * time.Second
	}
	return e
}

// readStream folds the event stream into c.
func readStream(r io.Reader, c *completion, h streamHooks) error {
	sc := bufio.NewScanner(io.LimitReader(r, maxAnswerBytes))
	sc.Buffer(make([]byte, 0, 64<<10), maxAnswerBytes)
	done := false
	for !done && sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue // a comment, an event name, a blank line
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			done = true
			break
		}
		var ch wireChunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return &providerError{message: "a chunk that does not parse: " + err.Error(), retry: true}
		}
		if u := ch.Usage; u != nil {
			c.Usage = usage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens,
				CachedTokens: u.PromptDetails.Cached, CacheWriteTokens: u.PromptDetails.CacheWrite}
			if u.Cost != nil {
				c.Usage.CostUSD, c.Usage.CostReported = *u.Cost, true
				// With the account's own upstream key, cost is the
				// provider's fee alone.
				if u.IsBYOK && u.CostDetails != nil && u.CostDetails.Upstream != nil {
					c.Usage.CostUSD += *u.CostDetails.Upstream
				}
			}
		}
		if e := ch.Error; e != nil {
			code, _ := strconv.Atoi(strings.Trim(string(e.Code), `"`))
			return &providerError{status: code, kind: e.Metadata.ErrorType, message: e.Message, retry: retryStatus(code)}
		}
		if len(ch.Choices) == 0 {
			continue
		}
		choice := ch.Choices[0]
		if choice.FinishReason != "" {
			c.FinishReason = choice.FinishReason
		}
		d := choice.Delta
		c.ReasoningContent += d.ReasoningContent
		// One text under two names, where a server sends both.
		if r := cmp.Or(d.Reasoning, d.ReasoningContent); r != "" {
			c.Reasoning += r
			h.delta("thinking", "", len([]rune(r)))
		}
		for _, rd := range d.ReasoningDetails {
			c.addReasoning(rd)
		}
		if d.Content != "" {
			c.Text += d.Content
			h.delta("text", "", len([]rune(d.Content)))
		}
		for _, t := range d.ToolCalls {
			if t.Index < 0 || t.Index >= maxToolCallIndex {
				return &providerError{message: fmt.Sprintf("a tool call with index %d", t.Index)}
			}
			for len(c.ToolCalls) <= t.Index {
				c.ToolCalls = append(c.ToolCalls, toolCall{Type: "function"})
			}
			tc := &c.ToolCalls[t.Index]
			if t.ID != "" {
				tc.ID = t.ID
			}
			if t.Function.Name != "" {
				tc.Function.Name = t.Function.Name
			}
			tc.Function.Arguments += t.Function.Arguments
			h.delta("tool_input", tc.Function.Name, len([]rune(t.Function.Arguments)))
		}
	}
	if err := sc.Err(); err != nil {
		return &providerError{message: "the answer broke off: " + err.Error(), retry: true}
	}
	if c.FinishReason == "error" {
		return &providerError{message: "the answer ended in an error the provider did not describe", retry: true}
	}
	if !done && c.FinishReason == "" {
		return &providerError{message: "the answer ended before it was complete", retry: true}
	}
	return nil
}

// addReasoning joins the pieces of one block: a stream sends its text in many
// chunks and its signature in the last.
func (c *completion) addReasoning(d reasoningDetail) {
	if n := len(c.ReasoningDetails); n > 0 && d.Type != "reasoning.encrypted" {
		last := &c.ReasoningDetails[n-1]
		if last.Type == d.Type && sameIndex(last.Index, d.Index) {
			last.Text += d.Text
			last.Summary += d.Summary
			if d.Signature != "" {
				last.Signature = d.Signature
			}
			if d.ID != "" {
				last.ID = d.ID
			}
			if d.Format != "" {
				last.Format = d.Format
			}
			return
		}
	}
	c.ReasoningDetails = append(c.ReasoningDetails, d)
}

func sameIndex(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
