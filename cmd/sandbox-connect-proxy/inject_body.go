package main

// The injector's check of a request BODY. The method and path rules (inject.go)
// let POST /v1/messages through, but the body of such a request can name things
// the PROVIDER then contacts: a web fetch it runs, an MCP server it connects to,
// an image it downloads. That traffic leaves from the provider, so the
// sandbox's allowlist never sees it, and a hijacked agent writes its own HTTP,
// so switching the tools off in the agent's settings stops nothing. The only
// place that reads the body with the credential still outside the container is
// here.
//
// What is refused, wherever in the body it stands (a tool can also be defined
// in the middle of the messages, and an image can sit in a tool result):
//
//   - a tool whose type is not known to run in the client or to stay inside the
//     provider (toolTypes*: an allowlist, so a type nobody has looked at is refused)
//   - mcp_servers; plugins other than web search; preset, stored prompts, and the
//     model names that switch such things on without naming them
//   - an image, document, audio or video given by URL instead of inline
//   - a body that does not read one way only: compressed, not UTF-8 JSON, a key
//     given twice, over maxInspectBody, or for an endpoint with no rules here
//
// Web search passes unless the run says no (--no-web-search): Claude Code's
// WebSearch is the provider's web_search. Its query can still carry data out.
//
// The rules follow the providers' published request schemas and the bodies both
// agents sent on 2026-12-24 (claude 2.1.357: WebSearch, WebFetch, an image, a
// PDF, a stdio MCP tool, /compact; pi 1.4.0: tools); neither compressed a body.
// See docs/sandbox-security.md for what this does not stop.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	// maxInspectBody bounds what one request may hold in memory. The Messages
	// API refuses a request over 32 MB itself.
	maxInspectBody = 64 << 20
	// maxHeldBodies bounds what all requests in flight hold together: the relay
	// runs on the host, outside the container's memory limit.
	maxHeldBodies = 4 * maxInspectBody
	// maxBodyDepth bounds the nesting (and so the recursion) of a body, and
	// maxBodyValues the values in it, each of which costs many times its bytes
	// once decoded.
	maxBodyDepth  = 512
	maxBodyValues = 1 << 18
	// bodyReadTimeout bounds how long a body may take to arrive, holding its
	// share of maxHeldBodies.
	bodyReadTimeout = 5 * time.Minute
)

// bodyRules is what the body check lets through beyond its fixed rules. A nil
// *bodyRules is no check: the container's half of claude's path, whose relay on
// the host makes it.
type bodyRules struct {
	webSearch bool
	held      atomic.Int64 // bytes of maxHeldBodies taken
	parsing   sync.Mutex   // one decoded body at a time: it is many times its bytes
}

// parseWebSearch reads the relay's --web-search and SANDBOX_INJECT_WEB_SEARCH.
func parseWebSearch(s string) (*bodyRules, error) {
	switch s {
	case "on":
		return &bodyRules{webSearch: true}, nil
	case "off":
		return &bodyRules{}, nil
	}
	return nil, fmt.Errorf("web search is %q; want on or off", s)
}

func (b *bodyRules) String() string {
	switch {
	case b == nil:
		return "unchecked"
	case b.webSearch:
		return "checked,web-search=on"
	}
	return "checked,web-search=off"
}

// bodyShape is the API a body is written for, which decides the tool types.
type bodyShape int

const (
	shapeUnknown  bodyShape = iota
	shapeMessages           // Anthropic's Messages API (and its count_tokens)
	shapeOpenAI             // chat/completions and responses
	shapeBatches            // many Messages bodies in one: never forwarded
)

// shapeOf reads the shape off the path's end, so that it holds under whatever
// base path a provider has.
func shapeOf(path string) bodyShape {
	path = strings.TrimSuffix(path, "/")
	switch {
	case strings.HasSuffix(path, "/messages"), strings.HasSuffix(path, "/messages/count_tokens"):
		return shapeMessages
	case strings.HasSuffix(path, "/chat/completions"), strings.HasSuffix(path, "/responses"):
		return shapeOpenAI
	case strings.HasSuffix(path, "/messages/batches"):
		return shapeBatches
	}
	return shapeUnknown
}

var (
	// The Messages API's tools that the client runs, and those the provider
	// runs without contacting anyone else: tool search looks through the
	// request's own tools, the advisor is another of the provider's models, and
	// wait ends a turn. A tool with no type is a client tool.
	toolTypesMessages = regexp.MustCompile(`^(custom|tool_search_tool_(regex|bm25)|(bash|text_editor|memory|computer|computer_toolset|browser_toolset|tool_search_tool_regex|tool_search_tool_bm25|advisor|wait)_[0-9]{8})$`)
	toolTypesOpenAI   = regexp.MustCompile(`^(function|custom)$`)
	toolTypesSearch   = regexp.MustCompile(`^(openrouter:web_search|web_search(_preview)?(_[0-9]{8}|_[0-9]{4}_[0-9]{2}_[0-9]{2})?)$`)
)

// errBody is a refusal; its text goes to the log and to the agent.
type errBody string

func (e errBody) Error() string { return string(e) }

// errBusy is a refusal the client may try again.
type errBusy string

func (e errBusy) Error() string { return string(e) }

func refusef(format string, a ...any) error { return errBody(fmt.Sprintf(format, a...)) }

// quoted shows a string the agent chose: escaped, so that it cannot write a log
// line of its own, and short.
func quoted(s string) string {
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "..."
	}
	return fmt.Sprintf("%q", s)
}

// inspect reads r's body and returns why it may not be sent on, or nil with
// the same bytes put back as r's body. exact says that a rule names this very
// path, which is how an operator lets an endpoint without rules here through
// unread (HARNESS_SANDBOX_INJECT_ALLOW_<AGENT>). held is the caller's to give
// back to b.held once the request is over, whatever err says.
func (b *bodyRules) inspect(r *http.Request, exact bool) (held int64, err error) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if r.ContentLength != 0 {
			return 0, refusef("a %s with a body", r.Method)
		}
		return 0, nil
	}
	shape := shapeOf(r.URL.Path)
	switch {
	case shape == shapeBatches:
		return 0, refusef("a batch holds many requests; none of them is read here")
	case shape == shapeUnknown && exact:
		return 0, nil
	case shape == shapeUnknown:
		return 0, refusef("no body rules for this endpoint")
	}
	for _, e := range r.Header.Values("Content-Encoding") {
		if !strings.EqualFold(strings.TrimSpace(e), "identity") {
			return 0, refusef("the body has Content-Encoding %s", quoted(e))
		}
	}
	cts := r.Header.Values("Content-Type")
	if len(cts) > 1 {
		return 0, refusef("more than one Content-Type")
	}
	if len(cts) == 1 {
		ct := cts[0]
		_, params, err := mime.ParseMediaType(ct)
		if err != nil {
			return 0, refusef("unreadable Content-Type %s", quoted(ct))
		}
		if cs, ok := params["charset"]; ok && !strings.EqualFold(cs, "utf-8") && !strings.EqualFold(cs, "utf8") {
			return 0, refusef("the body has charset %s", quoted(cs))
		}
	}
	if r.ContentLength > maxInspectBody {
		return 0, refusef("the body is over %d MiB", maxInspectBody>>20)
	}
	held = r.ContentLength
	if held < 0 {
		held = maxInspectBody // chunked: it may grow to this
	}
	if b.held.Add(held) > maxHeldBodies {
		return held, errBusy("too many large requests at once")
	}
	body, err := readBody(r)
	b.held.Add(int64(len(body)) - held) // what it really holds, from here on
	held = int64(len(body))
	if err == nil {
		err = b.check(body, shape)
	}
	if err != nil {
		return held, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.TransferEncoding = nil
	return held, nil
}

func readBody(r *http.Request) ([]byte, error) {
	var buf bytes.Buffer
	if r.ContentLength > 0 {
		buf.Grow(int(r.ContentLength) + bytes.MinRead)
	}
	if _, err := io.Copy(&buf, io.LimitReader(r.Body, maxInspectBody+1)); err != nil {
		return nil, refusef("the body could not be read: %v", err)
	}
	if buf.Len() > maxInspectBody {
		return nil, refusef("the body is over %d MiB", maxInspectBody>>20)
	}
	return buf.Bytes(), nil
}

func (b *bodyRules) check(body []byte, shape bodyShape) error {
	b.parsing.Lock()
	defer b.parsing.Unlock()
	v, err := parseBody(body)
	if err != nil {
		return err
	}
	root, ok := v.(map[string]any)
	if !ok {
		return refusef("the body is not a JSON object")
	}
	return (&bodyWalk{rules: b, shape: shape}).object(root)
}

// parseBody decodes body and refuses what two readers could read differently:
// a key given twice (one parser keeps the first, another the last), bytes that
// are not UTF-8, or anything after the value.
func parseBody(body []byte) (any, error) {
	if !utf8.Valid(body) {
		return nil, refusef("the body is not UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	left := maxBodyValues
	v, err := parseValue(d, 0, &left)
	if err != nil {
		var e errBody
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, refusef("the body is not JSON")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, refusef("the body has data after its JSON value")
	}
	return v, nil
}

func parseValue(d *json.Decoder, depth int, left *int) (any, error) {
	if *left--; *left < 0 {
		return nil, refusef("the body holds more than %d values", maxBodyValues)
	}
	if depth > maxBodyDepth {
		return nil, refusef("the body nests deeper than %d", maxBodyDepth)
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		m := map[string]any{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return nil, err
			}
			key, ok := k.(string)
			if !ok {
				return nil, errors.New("an object key that is not a string")
			}
			if _, dup := m[key]; dup {
				return nil, refusef("the body gives the key %s twice in one object", quoted(key))
			}
			if m[key], err = parseValue(d, depth+1, left); err != nil {
				return nil, err
			}
		}
		_, err := d.Token()
		return m, err
	case json.Delim('['):
		a := []any{}
		for d.More() {
			v, err := parseValue(d, depth+1, left)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		_, err := d.Token()
		return a, err
	}
	return t, nil
}

// bodyWalk visits every object of a body and applies the rules by key, not by
// position: where a provider reads a definition from is the provider's to
// extend, and the same key means the same thing wherever it does.
type bodyWalk struct {
	rules *bodyRules
	shape bodyShape
}

func (w *bodyWalk) value(v any) error {
	switch x := v.(type) {
	case map[string]any:
		return w.object(x)
	case []any:
		for _, e := range x {
			if err := w.value(e); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *bodyWalk) object(o map[string]any) error {
	typ, _ := o["type"].(string)
	if typ == "url" {
		return refusef("a source of type url: the provider would fetch it")
	}
	if typ == "tool_addition" || typ == "tool_definition" {
		if err := w.addedTool(typ, o); err != nil {
			return err
		}
	}
	for k, v := range o {
		if err := w.member(typ, k, v); err != nil {
			return err
		}
	}
	return nil
}

// member applies the rule of one key, then looks inside its value.
func (w *bodyWalk) member(typ, k string, v any) error {
	switch k {
	case "input_schema", "parameters", "schema", "input_examples":
		// A tool's JSON Schema and sample inputs, whose names are its author's.
		return nil
	case "action":
		// History: what an earlier web search did, with the URLs it found.
		if typ == "web_search_call" {
			return nil
		}
	case "input":
		// What the model called a tool with: data of any form, never acted on.
		// Messages only: in a responses body input is the conversation, and a
		// "type" beside it must not hide it.
		if w.shape == shapeMessages && (typ == "tool_use" || typ == "server_tool_use" || typ == "mcp_tool_use") {
			return nil
		}
	case "tools":
		if err := w.tools(v); err != nil {
			return err
		}
	case "mcp_servers":
		if !empty(v) {
			return refusef("mcp_servers: the provider would connect to them")
		}
	case "search_parameters":
		if !empty(v) {
			return refusef("search_parameters: it can name URLs for the provider to read")
		}
	case "plugins":
		if err := w.plugins(v); err != nil {
			return err
		}
	case "preset":
		if !empty(v) {
			return refusef("preset: it can switch on tools the request does not name")
		}
	case "prompt":
		if p, ok := v.(map[string]any); ok && p["id"] != nil {
			return refusef("a stored prompt: it can switch on tools the request does not name")
		}
	case "web_search_options":
		if v != nil && !w.rules.webSearch {
			return refusef("web_search_options: web search is off for this run")
		}
	case "model":
		if err := w.model(v); err != nil {
			return err
		}
	case "models":
		if a, ok := v.([]any); ok {
			for _, m := range a {
				if err := w.model(m); err != nil {
					return err
				}
			}
		}
	}
	if err := media(k, v); err != nil {
		return err
	}
	return w.value(v)
}

func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	case string:
		return x == ""
	}
	return false
}

func (w *bodyWalk) tools(v any) error {
	if v == nil {
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		return refusef("tools is not a list")
	}
	for _, t := range a {
		if err := w.tool(t); err != nil {
			return err
		}
	}
	return nil
}

func (w *bodyWalk) tool(v any) error {
	t, ok := v.(map[string]any)
	if !ok {
		return refusef("a tool that is not an object")
	}
	typ, isString := t["type"].(string)
	if t["type"] == nil && w.shape == shapeMessages {
		return nil // a client tool: the Messages API's default type
	}
	if !isString {
		return refusef("a tool without a type")
	}
	if toolTypesSearch.MatchString(typ) {
		if w.rules.webSearch {
			return nil
		}
		return refusef("tool type %s: web search is off for this run", quoted(typ))
	}
	known := toolTypesOpenAI
	if w.shape == shapeMessages {
		known = toolTypesMessages
	}
	if !known.MatchString(typ) {
		return refusef("tool type %s is not one known to run in the client", quoted(typ))
	}
	return nil
}

// addedTool checks a tool that a message adds in mid-conversation. By
// reference it names one of tools, checked there; by value it is a definition.
func (w *bodyWalk) addedTool(typ string, o map[string]any) error {
	if typ == "tool_definition" {
		return w.tool(o["definition"])
	}
	t, ok := o["tool"].(map[string]any)
	if !ok {
		return refusef("a tool_addition without a tool")
	}
	if t["type"] == "tool_reference" || t["type"] == "tool_definition" {
		return nil // the walk reaches the definition itself
	}
	return w.tool(t)
}

func (w *bodyWalk) plugins(v any) error {
	if v == nil {
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		return refusef("plugins is not a list")
	}
	for _, e := range a {
		p, _ := e.(map[string]any)
		id, _ := p["id"].(string)
		if id != "web" {
			return refusef("plugin %s", quoted(id))
		}
		if !w.rules.webSearch {
			return refusef("plugin \"web\": web search is off for this run")
		}
	}
	return nil
}

// model refuses the names that switch a server-side feature on. Models that
// search by themselves are known by name only, so a new one passes until it is
// added (docs/sandbox-security.md).
func (w *bodyWalk) model(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	m := strings.ToLower(s)
	switch {
	case strings.Contains(m, "@preset/"):
		return refusef("model %s: a preset can switch on tools the request does not name", quoted(s))
	case strings.Contains(m, "openrouter/fusion"):
		return refusef("model %s runs web tools of its own", quoted(s))
	case strings.Contains(m, "deep-research"):
		return refusef("model %s opens web pages by itself", quoted(s))
	case !w.rules.webSearch && (strings.Contains(m, ":online") || strings.Contains(m, "perplexity/") || strings.Contains(m, "-search-")):
		return refusef("model %s: web search is off for this run", quoted(s))
	}
	return nil
}

// media refuses content given by URL. The keys are compared without case and
// underscores. file_data is base64 or a data: URL, and base64 has no colon.
func media(k string, v any) error {
	k = strings.ReplaceAll(strings.ToLower(k), "_", "")
	switch k {
	case "imageurl", "fileurl", "documenturl", "audiourl", "videourl", "filedata", "inputaudio", "inputvideo":
	case "source":
		// Messages: an object is a content source, whose url is fetched
		// whatever its type says. A string is a search result's label.
		if _, ok := v.(map[string]any); !ok {
			return nil
		}
	default:
		return nil
	}
	remote := func(s string) bool {
		if s == "" || strings.HasPrefix(s, "data:") {
			return false
		}
		return k != "filedata" || strings.Contains(s, ":")
	}
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if err := media(k, e); err != nil {
				return err
			}
		}
	case string:
		if remote(x) {
			return refusef("%s holds a URL: the provider would fetch it", k)
		}
	case map[string]any:
		if u, ok := x["url"].(string); ok && u != "" && !strings.HasPrefix(u, "data:") {
			return refusef("%s holds a URL: the provider would fetch it", k)
		}
		if d, ok := x["data"].(string); ok && k == "inputaudio" && strings.Contains(d, "://") {
			return refusef("%s holds a URL: the provider would fetch it", k)
		}
	}
	return nil
}

// exactRule reports whether a rule names r's method and path themselves, not a
// path above it.
func exactRule(rules []injectRule, r *http.Request) bool {
	p := strings.TrimSuffix(r.URL.Path, "/")
	for _, x := range rules {
		if x.method == r.Method && strings.TrimSuffix(x.prefix, "/") == p {
			return true
		}
	}
	return false
}

// writeBodyRefusal answers in the error form both APIs' clients show the user.
func writeBodyRefusal(w http.ResponseWriter, why error) {
	msg := "sandbox: request refused: " + why.Error()
	status, kind := http.StatusForbidden, "permission_error"
	var busy errBusy
	if errors.As(why, &busy) {
		status, kind = http.StatusServiceUnavailable, "overloaded_error" // clients try these again
	}
	b, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]any{"type": kind, "message": msg},
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
