package main

import (
	"bytes"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// bodyFront is an injector as the relay and pi's proxy run it, with an upstream
// that records what reached it.
func bodyFront(t *testing.T, rules *bodyRules, allow string) (do func(path, body string, hdr ...string) (int, string), reached func() []string) {
	t.Helper()
	var got []string
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, string(b))
	}))
	t.Cleanup(up.Close)
	u, _, err := parseUpstream(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	ar, err := parseInjectAllow(allow)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(newInjector(u, staticKey("k"), up.Client().Transport, ar, rules))
	t.Cleanup(front.Close)
	do = func(path, body string, hdr ...string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("POST", front.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	return do, func() []string { g := got; got = nil; return g }
}

const (
	messagesPath = "/v1/messages?beta=true"
	chatPath     = "/api/v1/chat/completions"
	respPath     = "/api/v1/responses"
	bodyAllow    = "POST /v1/messages,POST /api/v1/chat/completions,POST /api/v1/responses,POST /api/v1/messages"
)

type bodyCase struct{ name, path, body, why string }

// Every refusal beside the nearest body that must pass: why == "" is a control,
// and has to reach the upstream unchanged.
var bodyCases = []bodyCase{
	// Messages: tools.
	{"client tools", messagesPath, `{"tools":[{"name":"Bash","input_schema":{"type":"object","properties":{"mcp_servers":{"type":"url"},"tools":{"type":"string"}}}},{"type":"custom","name":"x"},{"type":null,"name":"y"}]}`, ""},
	{"client tools by version", messagesPath, `{"tools":[{"type":"bash_20250124"},{"type":"text_editor_20250728"},{"type":"memory_20250818"},{"type":"computer_20251124"},{"type":"computer_toolset_20260801"},{"type":"browser_toolset_20260801"},{"type":"tool_search_tool_bm25_20251119"},{"type":"tool_search_tool_regex"},{"type":"advisor_20260301"},{"type":"wait_20261101"}]}`, ""},
	{"no tools", messagesPath, `{"tools":null,"mcp_servers":[],"messages":[]}`, ""},
	{"web fetch", messagesPath, `{"tools":[{"type":"web_fetch_20260318","name":"web_fetch"}]}`, "web_fetch_20260318"},
	{"code execution", messagesPath, `{"tools":[{"type":"code_execution_20260521","name":"code_execution"}]}`, "code_execution_20260521"},
	{"mcp toolset", messagesPath, `{"tools":[{"type":"mcp_toolset","mcp_server_name":"x"}]}`, "mcp_toolset"},
	{"a type nobody knows", messagesPath, `{"tools":[{"type":"teleport_20270101"}]}`, "teleport_20270101"},
	{"a known name with more behind it", messagesPath, `{"tools":[{"type":"bash_20250124_remote"}]}`, "bash_20250124_remote"},
	{"a type that is not a string", messagesPath, `{"tools":[{"type":["web_fetch_20260318"]}]}`, "without a type"},
	{"tools that is not a list", messagesPath, `{"tools":{"0":{"type":"web_fetch_20260318"}}}`, "not a list"},
	{"a tool that is not an object", messagesPath, `{"tools":["web_fetch_20260318"]}`, "not an object"},
	{"an escaped type", messagesPath, `{"tools":[{"type":"web\u005ffetch_20260318"}]}`, "web_fetch_20260318"},
	{"an escaped key", messagesPath, `{"\u0074ools":[{"type":"web_fetch_20260318"}]}`, "web_fetch_20260318"},
	{"count_tokens is read too", "/v1/messages/count_tokens", `{"tools":[{"type":"web_fetch_20260318"}]}`, "web_fetch_20260318"},
	{"count_tokens", "/v1/messages/count_tokens", `{"messages":[]}`, ""},
	// Messages: a tool added by a message.
	{"tool added by reference", messagesPath, `{"messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_reference","name":"x"}}]}]}`, ""},
	{"client tool added by value", messagesPath, `{"messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"name":"x","input_schema":{}}}}]}]}`, ""},
	{"web fetch added by value", messagesPath, `{"messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_fetch_20260318"}}}]}]}`, "web_fetch_20260318"},
	{"web fetch added bare", messagesPath, `{"messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"web_fetch_20260318"}}]}]}`, "web_fetch_20260318"},
	{"a tool_addition without a tool", messagesPath, `{"messages":[{"role":"system","content":[{"type":"tool_addition"}]}]}`, "without a tool"},
	// Messages: MCP and sources.
	{"mcp servers", messagesPath, `{"mcp_servers":[{"type":"http","url":"https://x.example/mcp","name":"x"}]}`, "mcp_servers"},
	{"inline image, PDF and tool result", messagesPath, `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}},{"type":"tool_result","tool_use_id":"t","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"AA=="}},{"type":"tool_reference","tool_name":"x"}]}]}]}`, ""},
	{"image by url", messagesPath, `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://x.example/a"}}]}]}`, "would fetch it"},
	{"image by url in a tool result", messagesPath, `{"messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"image","source":{"type":"url","url":"https://x.example/a"}}]}]}]}`, "would fetch it"},
	{"image by url in a document", messagesPath, `{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"content","content":[{"type":"image","source":{"type":"url","url":"https://x.example/a"}}]}}]}]}`, "would fetch it"},
	{"a source with a url and another type", messagesPath, `{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","url":"https://x.example/a"}}]}]}`, "source holds a URL"},
	{"what a tool was called with is data", messagesPath, `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"f","input":{"type":"url","url":"https://x.example","mcp_servers":[1],"tools":[{"type":"web_fetch_20260318"}],"image_url":"https://x.example"}}]}]}`, ""},
	{"input of anything else is not", messagesPath, `{"messages":[{"role":"user","content":[{"type":"text","input":{"type":"url"}}]}]}`, "url"},
	{"urls as text and as search results", messagesPath, `{"messages":[{"role":"user","content":"see https://x.example"},{"role":"user","content":[{"type":"search_result","source":"https://x.example","content":[]},{"type":"web_search_tool_result","content":[{"type":"web_search_result","url":"https://x.example"}]}]}]}`, ""},
	// chat/completions and responses.
	{"chat tools", chatPath, `{"model":"deepseek/deepseek-v4.1-flash","tools":[{"type":"function","function":{"name":"f","parameters":{"properties":{"tools":{"type":"url"}}}}}],"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]}]}`, ""},
	{"responses", respPath, `{"model":"m","tools":[{"type":"function","name":"f"},{"type":"custom","name":"g"}],"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_file","file_data":"//NExAA="}]}]}`, ""},
	{"openrouter web fetch", chatPath, `{"tools":[{"type":"openrouter:web_fetch"}]}`, "openrouter:web_fetch"},
	{"openrouter shell", respPath, `{"tools":[{"type":"openrouter:shell"}]}`, "openrouter:shell"},
	{"openrouter fusion", chatPath, `{"tools":[{"type":"openrouter:fusion"}]}`, "openrouter:fusion"},
	{"openrouter subagent", chatPath, `{"tools":[{"type":"openrouter:subagent"}]}`, "openrouter:subagent"},
	{"provider mcp", respPath, `{"tools":[{"type":"mcp","server_url":"https://x.example"}]}`, `\"mcp\"`},
	{"file search", respPath, `{"tools":[{"type":"file_search"}]}`, "file_search"},
	{"code interpreter", respPath, `{"tools":[{"type":"code_interpreter"}]}`, "code_interpreter"},
	{"a tool without a type", chatPath, `{"tools":[{"name":"f"}]}`, "without a type"},
	{"a Messages type is not a chat type", chatPath, `{"tools":[{"type":"bash_20250124"}]}`, "bash_20250124"},
	{"tools in an input item", respPath, `{"input":[{"type":"tool_search_output","tools":[{"type":"mcp"}]}]}`, `\"mcp\"`},
	{"a type beside input does not hide it", respPath, `{"type":"tool_use","input":[{"content":[{"type":"input_image","image_url":"https://x.example/a"}]}]}`, "imageurl holds a URL"},
	{"a tool's sample inputs are data", messagesPath, `{"tools":[{"name":"f","input_schema":{},"input_examples":[{"tools":"a","source":{"type":"url","url":"https://x.example"}}]}]}`, ""},
	{"an earlier search's sources are history", respPath, `{"input":[{"type":"web_search_call","action":{"type":"search","sources":[{"type":"url","url":"https://x.example"}]}}]}`, ""},
	{"another item's action is not", respPath, `{"input":[{"type":"message","action":{"type":"url","url":"https://x.example"}}]}`, "would fetch it"},
	{"search parameters", chatPath, `{"search_parameters":{"sources":[{"type":"rss","links":["https://x.example"]}]}}`, "search_parameters"},
	{"deep research model", chatPath, `{"model":"openai/o3-deep-research"}`, "by itself"},
	{"document url", chatPath, `{"messages":[{"content":[{"type":"document_url","document_url":"https://x.example/a"}]}]}`, "documenturl holds a URL"},
	{"audio data that is a url", chatPath, `{"messages":[{"content":[{"type":"input_audio","input_audio":{"data":"https://x.example/a"}}]}]}`, "inputaudio holds a URL"},
	{"inline audio", chatPath, `{"messages":[{"content":[{"type":"input_audio","input_audio":{"data":"//NExAA=","format":"mp3"}}]}]}`, ""},
	{"web fetch plugin", chatPath, `{"plugins":[{"id":"web-fetch"}]}`, "web-fetch"},
	{"file parser plugin", chatPath, `{"plugins":[{"id":"file-parser"}]}`, "file-parser"},
	{"plugins that is not a list", chatPath, `{"plugins":{"id":"web-fetch"}}`, "not a list"},
	{"no plugins", chatPath, `{"plugins":[],"preset":"","prompt":null}`, ""},
	{"mcp servers of openrouter", "/api/v1/messages", `{"mcp_servers":[{"url":"https://x.example"}]}`, "mcp_servers"},
	{"preset field", chatPath, `{"preset":"p"}`, "preset"},
	{"preset model", chatPath, `{"model":"@preset/p"}`, "preset"},
	{"preset on a model", chatPath, `{"model":"openai/gpt-4@preset/p"}`, "preset"},
	{"preset fallback model", chatPath, `{"model":"m","models":["m","@preset/p"]}`, "preset"},
	{"fusion model", chatPath, `{"model":"openrouter/fusion"}`, "openrouter/fusion"},
	{"stored prompt", respPath, `{"prompt":{"id":"pmpt_1"}}`, "stored prompt"},
	{"image url", chatPath, `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://x.example/a"}}]}]}`, "imageurl holds a URL"},
	{"image url as a string", respPath, `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"HTTP://x.example/a"}]}]}`, "imageurl holds a URL"},
	{"file url", respPath, `{"input":[{"role":"user","content":[{"type":"input_file","file_url":"https://x.example/a"}]}]}`, "fileurl holds a URL"},
	{"file data with a url", chatPath, `{"messages":[{"role":"user","content":[{"type":"file","file":{"filename":"a","file_data":"https://x.example/a"}}]}]}`, "filedata holds a URL"},
	{"video url", chatPath, `{"messages":[{"role":"user","content":[{"type":"video_url","video_url":{"url":"https://x.example/a"}}]}]}`, "videourl holds a URL"},
	{"audio by url", chatPath, `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"url":"https://x.example/a"}}]}]}`, "inputaudio holds a URL"},
	// Bodies that do not read one way only.
	{"a key given twice", messagesPath, `{"tools":[],"tools":[{"type":"web_fetch_20260318"}]}`, "twice"},
	{"a key given twice, deep and escaped", messagesPath, `{"messages":[{"content":[{"type":"text","t\u0079pe":"image"}]}]}`, "twice"},
	{"the same key in two objects", messagesPath, `{"messages":[{"role":"user"},{"role":"user"}]}`, ""},
	{"not JSON", messagesPath, `{"tools":`, "not JSON"},
	{"empty", messagesPath, ``, "not JSON"},
	{"a trailing comma", messagesPath, `{"max_tokens":1,}`, "not JSON"},
	{"a missing comma", messagesPath, `{"a":[1 2]}`, "not JSON"},
	{"a second value", messagesPath, `{} {"tools":[{"type":"web_fetch_20260318"}]}`, "after its JSON value"},
	{"a list", messagesPath, `[{"tools":[]}]`, "not a JSON object"},
	{"not UTF-8", messagesPath, "{\"a\":\"\xff\"}", "not UTF-8"},
	{"too deep", messagesPath, `{"a":` + strings.Repeat("[", 600) + strings.Repeat("]", 600) + `}`, "nests deeper"},
	{"too many values", messagesPath, `{"a":[` + strings.Repeat("0,", 1<<18) + `0]}`, "values"},
	// Endpoints under an allowed prefix that have no rules.
	{"batches", "/v1/messages/batches", `{"requests":[]}`, "batch"},
	{"an endpoint without rules", "/api/v1/responses/compact", `{}`, "no body rules"},
}

func TestInjectBodyRules(t *testing.T) {
	logs := captureLog(t)
	do, reached := bodyFront(t, &bodyRules{webSearch: true}, bodyAllow)
	for _, tc := range bodyCases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(logs())
			code, answer := do(tc.path, tc.body)
			got := reached()
			if tc.why == "" {
				if code != 200 || len(got) != 1 || got[0] != tc.body {
					t.Fatalf("status %d (%s), upstream saw %q; want 200 and the body unchanged", code, answer, got)
				}
				return
			}
			if code != 403 || len(got) != 0 {
				t.Fatalf("status %d, upstream saw %q; want 403 and nothing", code, got)
			}
			if !strings.Contains(answer, tc.why) || !strings.Contains(answer, "permission_error") {
				t.Errorf("the agent was told %s, want a reason with %q", answer, tc.why)
			}
			line := logs()[before:]
			if !strings.HasPrefix(line, "[sandbox-proxy] DENY  inject POST ") || strings.Count(line, "\n") != 1 ||
				!strings.Contains(line, strings.ReplaceAll(tc.why, `\`, "")) {
				t.Errorf("log %q, want one DENY line with %q", line, tc.why)
			}
		})
	}
}

// Web search is the one thing that contacts others and passes, until the run
// says no; each of its spellings then has to be refused.
func TestInjectBodyWebSearchSwitch(t *testing.T) {
	on, onReached := bodyFront(t, &bodyRules{webSearch: true}, bodyAllow)
	off, offReached := bodyFront(t, &bodyRules{}, bodyAllow)
	for _, tc := range []struct{ path, body string }{
		{messagesPath, `{"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":8}]}`},
		{messagesPath, `{"tools":[{"type":"web_search_20260318","name":"web_search"}]}`},
		{messagesPath, `{"messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_search_20250305"}}}]}]}`},
		{chatPath, `{"tools":[{"type":"openrouter:web_search"}]}`},
		{respPath, `{"tools":[{"type":"web_search"}]}`},
		{respPath, `{"tools":[{"type":"web_search_preview"}]}`},
		{respPath, `{"tools":[{"type":"web_search_preview_2025_03_11"}]}`},
		{respPath, `{"tools":[{"type":"web_search_2025_08_26"}]}`},
		{chatPath, `{"plugins":[{"id":"web"}]}`},
		{chatPath, `{"web_search_options":{}}`},
		{chatPath, `{"model":"openai/gpt-4o:online"}`},
		{chatPath, `{"model":"m","models":["openai/gpt-4o:online"]}`},
		{chatPath, `{"model":"perplexity/sonar"}`},
		{chatPath, `{"model":"openai/gpt-4o-search-preview"}`},
	} {
		if code, why := on(tc.path, tc.body); code != 200 || len(onReached()) != 1 {
			t.Errorf("web search on: %s = %d %s, want 200", tc.body, code, why)
		}
		if code, why := off(tc.path, tc.body); code != 403 || len(offReached()) != 0 || !strings.Contains(why, "web search is off") {
			t.Errorf("web search off: %s = %d %s, want 403", tc.body, code, why)
		}
	}
	// The control for off: everything else still passes.
	if code, why := off(messagesPath, `{"tools":[{"name":"Bash","input_schema":{}}]}`); code != 200 {
		t.Errorf("web search off refuses an ordinary request: %d %s", code, why)
	}
}

func TestInjectBodyHeaders(t *testing.T) {
	do, reached := bodyFront(t, &bodyRules{webSearch: true}, bodyAllow)
	for _, tc := range []struct {
		key, value string
		want       int
	}{
		{"Content-Encoding", "gzip", 403},
		{"Content-Encoding", "zstd", 403},
		{"Content-Encoding", "identity, gzip", 403},
		{"Content-Encoding", "identity", 200},
		{"Content-Type", "application/json; charset=utf-16", 403},
		{"Content-Type", "application/json; charset=UTF-8", 200},
		{"Content-Type", "application/json; charset=utf8", 200},
	} {
		code, why := do(messagesPath, `{}`, tc.key, tc.value)
		if n := len(reached()); code != tc.want || (n == 1) != (tc.want == 200) {
			t.Errorf("%s: %s = %d %s, upstream reached %d times; want %d", tc.key, tc.value, code, why, n, tc.want)
		}
	}
}

func TestInjectBodyTwoContentTypes(t *testing.T) {
	for n, refused := range map[int]bool{1: false, 2: true} {
		r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("{}"))
		for i := 0; i < n; i++ {
			r.Header.Add("Content-Type", "application/json")
		}
		if _, err := (&bodyRules{}).inspect(r, false); (err != nil) != refused {
			t.Errorf("%d Content-Type headers: %v", n, err)
		}
	}
}

// A chunked request is charged for what it may grow to only until it is read.
func TestInjectBodyHoldsWhatItRead(t *testing.T) {
	b := &bodyRules{}
	r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("{}"))
	r.ContentLength = -1
	if held, err := b.inspect(r, false); err != nil || held != 2 || b.held.Load() != 2 {
		t.Errorf("held %d (total %d), %v; want 2", held, b.held.Load(), err)
	}
}

// The process as the container's entrypoint starts it: the environment decides
// whether bodies are read. Refused is 403; sent on is 502, the upstream being
// a closed port.
func TestInjectBodyFromTheEnvironment(t *testing.T) {
	if os.Getenv("INJECT_BODY_MAIN") == "1" {
		os.Args = os.Args[:1]
		main()
		return
	}
	const search, mcp = `{"tools":[{"type":"web_search_20250305"}]}`, `{"mcp_servers":[{}]}`
	for name, tc := range map[string]struct {
		env  []string
		want map[string]int
	}{
		"key, nothing said": {[]string{"SANDBOX_INJECT_KEY=k", "SANDBOX_INJECT_UPSTREAM=https://127.0.0.1:1", "SANDBOX_INJECT_ALLOW=POST /v1/messages"},
			map[string]int{`{}`: 502, search: 502, mcp: 403}},
		"key, search off": {[]string{"SANDBOX_INJECT_KEY=k", "SANDBOX_INJECT_UPSTREAM=https://127.0.0.1:1", "SANDBOX_INJECT_ALLOW=POST /v1/messages", "SANDBOX_INJECT_WEB_SEARCH=off"},
			map[string]int{`{}`: 502, search: 403, mcp: 403}},
		"relay behind it": {[]string{"SANDBOX_INJECT_UPSTREAM=unix:/nonexistent/s"},
			map[string]int{`{}`: 502, mcp: 502}},
		"relay behind it, told to read": {[]string{"SANDBOX_INJECT_UPSTREAM=unix:/nonexistent/s", "SANDBOX_INJECT_WEB_SEARCH=off"},
			map[string]int{`{}`: 502, search: 403, mcp: 403}},
	} {
		t.Run(name, func(t *testing.T) {
			port, proxyPort := freePort(t), freePort(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestInjectBodyFromTheEnvironment$")
			cmd.Env = append([]string{"INJECT_BODY_MAIN=1", "SANDBOX_INJECT_PORT=" + port, "SANDBOX_PROXY_PORT=" + proxyPort}, tc.env...)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
			for body, want := range tc.want {
				var resp *http.Response
				var err error
				for i := 0; i < 100; i++ {
					if resp, err = http.Post("http://127.0.0.1:"+port+"/v1/messages", "application/json", strings.NewReader(body)); err == nil {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != want {
					t.Errorf("%s = %d, want %d", body, resp.StatusCode, want)
				}
			}
		})
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

// An operator lets an endpoint without rules through by naming it itself; a
// batch stays refused, since it could hold anything refused elsewhere.
func TestInjectBodyExactRuleForAnUnreadEndpoint(t *testing.T) {
	do, _ := bodyFront(t, &bodyRules{webSearch: true}, "POST /v1/messages,POST /v1/embeddings,POST /v1/messages/batches")
	for path, want := range map[string]int{
		"/v1/embeddings":       200,
		"/v1/embeddings/more":  403,
		"/v1/messages/other":   403,
		"/v1/messages/batches": 403,
	} {
		if code, why := do(path, `not json`); code != want {
			t.Errorf("POST %s = %d %s, want %d", path, code, why, want)
		}
	}
}

func TestInjectBodySizeLimit(t *testing.T) {
	do, reached := bodyFront(t, &bodyRules{webSearch: true}, bodyAllow)
	image := func(n int) string {
		return `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` +
			base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, n)) + `"}}]}]}`
	}
	big := image(24 << 20) // 32 MB encoded: the most the Messages API takes
	if code, why := do(messagesPath, big); code != 200 {
		t.Fatalf("a 32 MB body = %d %s, want 200", code, why)
	}
	if got := reached(); len(got) != 1 || got[0] != big {
		t.Error("the large body did not arrive unchanged")
	}

	// Over the limit, with the length declared and without. The inspector is
	// called directly: over HTTP the server may close on the client mid-send.
	for name, length := range map[string]int64{"declared": maxInspectBody + 1, "chunked": -1} {
		sent := &io.LimitedReader{R: spaces{}, N: maxInspectBody + 1}
		r := httptest.NewRequest("POST", "/v1/messages", sent)
		r.ContentLength = length
		if _, err := (&bodyRules{}).inspect(r, false); err == nil || !strings.Contains(err.Error(), "over 64 MiB") {
			t.Errorf("%s: %v, want a refusal for its size", name, err)
		}
		if length > 0 && sent.N != maxInspectBody+1 {
			t.Errorf("%s: read before it was refused", name)
		}
	}
}

// What the requests in flight hold together is bounded, and given back.
func TestInjectBodyHeldBytes(t *testing.T) {
	rules := &bodyRules{}
	do, _ := bodyFront(t, rules, bodyAllow)
	rules.held.Store(maxHeldBodies - 1)
	if code, why := do(messagesPath, `{}`); code != 503 || !strings.Contains(why, "at once") {
		t.Errorf("with the budget taken: %d %s, want 503", code, why)
	}
	rules.held.Store(0)
	for _, body := range []string{`{}`, `{"mcp_servers":[1]}`, `{`} {
		do(messagesPath, body)
	}
	for i := 0; rules.held.Load() != 0; i++ { // the answer arrives before the handler returns
		if i == 100 {
			t.Fatalf("%d bytes still held after every request ended", rules.held.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type spaces struct{}

func (spaces) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

// A chunked body is read whole and sent on with its length.
func TestInjectBodyChunked(t *testing.T) {
	var length int64
	var got string
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		length, got = r.ContentLength, string(b)
	}))
	defer up.Close()
	u, _, _ := parseUpstream(up.URL)
	front := httptest.NewServer(newInjector(u, staticKey("k"), up.Client().Transport, []injectRule{{"POST", "/v1/messages"}}, &bodyRules{}))
	defer front.Close()
	resp, err := http.Post(front.URL+"/v1/messages", "application/json", io.MultiReader(strings.NewReader(`{"max_`), strings.NewReader(`tokens":1}`)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || got != `{"max_tokens":1}` || length != 16 {
		t.Errorf("status %d, upstream saw %q with length %d", resp.StatusCode, got, length)
	}
}

func TestInjectBodyGet(t *testing.T) {
	for body, refused := range map[string]bool{"": false, "{}": true} {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		if _, err := (&bodyRules{}).inspect(httptest.NewRequest("GET", "/v1/models", rd), false); (err != nil) != refused {
			t.Errorf("GET with body %q: %v", body, err)
		}
	}
}

// What the agent wrote into a type cannot forge a log line.
func TestInjectBodyRefusalQuotesTheAgentsText(t *testing.T) {
	logs := captureLog(t)
	do, _ := bodyFront(t, &bodyRules{webSearch: true}, bodyAllow)
	do(messagesPath, `{"tools":[{"type":"x\n[sandbox-proxy] INJECT POST y /v1/messages -> 200`+strings.Repeat("z", 500)+`"}]}`)
	if l := logs(); strings.Count(l, "\n") != 1 || len(l) > 400 {
		t.Errorf("log: %q", l)
	}
}

// The container's half in front of a relay this wrapper did not start: no path
// rules, but the body is read; what it has no rules for is the relay's to refuse.
func TestInjectBodyInTheContainersHalf(t *testing.T) {
	var paths []string
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { paths = append(paths, r.URL.Path) }))
	defer relay.Close()
	u, err := url.Parse(relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(newInjector(u, nil, relay.Client().Transport, nil, &bodyRules{}))
	defer front.Close()
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/v1/messages", `{"messages":[]}`, 200},
		{"/v1/messages", `{"tools":[{"type":"web_search_20250305"}]}`, 403},
		{"/v1/messages", `{"mcp_servers":[{}]}`, 403},
		{"/v1/messages/batches", `{}`, 403},
		{"/v1/other", `{}`, 200},
	} {
		resp, err := http.Post(front.URL+tc.path, "application/json", strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("POST %s %s = %d, want %d", tc.path, tc.body, resp.StatusCode, tc.want)
		}
	}
	if len(paths) != 2 {
		t.Errorf("the relay saw %v, want two requests", paths)
	}
}

// Reading the request whole must not make the answer wait: the first event has
// to reach the agent while the provider is still writing.
func TestInjectBodyAnswerStillStreams(t *testing.T) {
	release := make(chan struct{})
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: 2\n\n")
	}))
	defer up.Close()
	u, _, _ := parseUpstream(up.URL)
	front := httptest.NewServer(newInjector(u, staticKey("k"), up.Client().Transport, []injectRule{{"POST", "/v1/messages"}}, &bodyRules{}))
	defer front.Close()
	timer := time.AfterFunc(10*time.Second, func() { close(release) })
	resp, err := http.Post(front.URL+"/v1/messages", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, 9)
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "data: 1\n\n" {
		t.Fatalf("first event %q: %v", first, err)
	}
	if !timer.Stop() {
		t.Fatal("the first event arrived only once the provider had finished")
	}
	close(release)
	if rest, _ := io.ReadAll(resp.Body); string(rest) != "data: 2\n\n" {
		t.Errorf("the rest of the stream: %q", rest)
	}
}
