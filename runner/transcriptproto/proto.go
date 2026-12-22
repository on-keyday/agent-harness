// Package transcriptproto is the protocol between agent-runner and the
// transcript helper (cmd/harness-transcript), the process that knows each
// agent's transcript store.
//
// The split follows the stream adapter's (runner/streamagent): what an agent
// stores and in which format stops at the helper, so a store's format can
// change, or a store be added, by replacing the helper — which the runner
// starts afresh for every request — without rebuilding or restarting the
// runner and the agents it carries. The runner keeps what is about the
// request and the task: checking the request, the task's directory, which
// stores its profiles name, and the wire answer
// (docs/superpowers/specs/2026-11-14-pillar-b-transcripts-design.md, the
// 2026-12-14 amendment).
//
// One exchange per process:
//
//	stdin   one Request, as one JSON line
//	stdout  one Response, as one JSON line; after a `get` answered `ok`,
//	        exactly Response.Size bytes of the file (or of the session's tar)
//	stderr  diagnostics for a human; the runner quotes its tail when the
//	        helper fails before answering
//
// The body after a get is raw bytes, not JSON: a transcript can be hundreds of
// MiB, and the runner relays it unchanged to the wire, which carries it raw
// after a TranscriptResult header in the same way.
//
// The vocabulary is neutral: kinds are names ("claude", "codex", ...) the
// runner reads from its profiles and passes through without knowing them,
// and statuses are strings the runner maps to its wire enum.
package transcriptproto

import "encoding/json"

// Version is in every Request and Response. A helper answers a request of
// another version with StatusBadRequest; the runner refuses a response of
// another version. Bump it when an existing field changes meaning; a field
// whose absence an old reader can safely ignore does not need a bump.
const Version = 1

// Op is what a Request asks.
type Op string

const (
	// OpKinds lists the store kinds the helper knows (Response.Kinds). The
	// runner asks it once at startup, to warn about a profile naming a kind
	// no store answers to.
	OpKinds Op = "kinds"
	// OpSessions lists the sessions recorded in Dir (Response.Sessions).
	OpSessions Op = "sessions"
	// OpFiles lists the files of session Session in Dir (Response.Files).
	OpFiles Op = "files"
	// OpGet sends file File of session Session in Dir, or with File empty the
	// whole session as a tar; Response.Size bytes follow the response line.
	OpGet Op = "get"
	// OpMessages sends the last Last entries of session Session's
	// conversation in Dir whose role is in Roles (Response.Messages), the
	// newest session when Session is empty. Their text is capped at
	// MessagesMaxBytes in all: past it Response.Truncated says so.
	OpMessages Op = "messages"
	// OpTiming sums where the time of session Session in Dir went
	// (Response.Timing), the newest session when Session is empty: tool
	// calls, waiting on the model, neither; per tool; and the Top longest
	// calls with what they were given.
	OpTiming Op = "timing"
	// OpUsage sums the tokens the sessions in Dir used (Response.Usage):
	// every session of every store by default, only the newest when Newest is
	// set, only Session when one is named. With the State of an earlier
	// answer for the same Dir and Stores it reads on from where that answer
	// stopped, and the totals still cover everything.
	OpUsage Op = "usage"
)

// Store is one store the request may read: a kind a runner profile names,
// and the binaries of every profile naming it, in profile order. A store
// read through its agent's own CLI runs the one that is that CLI, so the
// transcript is read by the version that wrote it; the others ignore Bins.
type Store struct {
	Kind string   `json:"kind"`
	Bins []string `json:"bins,omitempty"`
}

// Request is the one line the runner writes.
type Request struct {
	V       int     `json:"v"`
	Op      Op      `json:"op"`
	Dir     string  `json:"dir,omitempty"`
	Session string  `json:"session,omitempty"`
	File    string  `json:"file,omitempty"`
	Stores  []Store `json:"stores,omitempty"`
	// Last and Roles are OpMessages': how many entries, and of which roles
	// (every role when empty). The roles are the client's choice, so what a
	// client shows by default can change with no helper or runner change.
	Last  int      `json:"last,omitempty"`
	Roles []string `json:"roles,omitempty"`
	// Top is OpTiming's: how many of the longest calls to list.
	Top int `json:"top,omitempty"`
	// Newest and State are OpUsage's. Newest: Dir is shared with sessions
	// that are not this task's, so with no Session only the newest is read.
	// State is Usage.State of an earlier answer, passed back unread; one the
	// helper cannot use (another helper's, or a file it covers was replaced)
	// is dropped and everything is read again.
	Newest bool            `json:"newest,omitempty"`
	State  json.RawMessage `json:"state,omitempty"`
}

// Status is a Response's outcome.
type Status string

const (
	StatusOK            Status = "ok"
	StatusNoSuchSession Status = "no_such_session"
	StatusNoSuchFile    Status = "no_such_file"
	// StatusStoreError: no store could be read; Message says why.
	StatusStoreError Status = "store_error"
	// StatusNoStore: no kind in Request.Stores is one the helper knows.
	StatusNoStore Status = "no_store"
	// StatusBadRequest: the request was not this protocol (another version,
	// an unknown op, not JSON).
	StatusBadRequest Status = "bad_request"
)

// Session is one row of a sessions answer. Times are Unix nanoseconds of the
// store's time; a store that keeps no creation time sends the zero time's
// (time.Time{}.UnixNano()), so the runner passes on exactly what the store
// said.
type Session struct {
	Agent     string `json:"agent"`
	ID        string `json:"id"`
	CreatedNs int64  `json:"created_ns"`
	UpdatedNs int64  `json:"updated_ns"`
	Size      int64  `json:"size"`
	SizeKnown bool   `json:"size_known"`
}

// File is one row of a files answer.
type File struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	SizeKnown bool   `json:"size_known"`
}

// Message is one conversation entry of a messages answer. Role is one of
// the roles every store shares: assistant, user, tool_use, tool_result,
// thinking. Size is Text's size before the cap: Text is shorter when the
// answer was cut.
type Message struct {
	Role   string `json:"role"`
	Name   string `json:"name,omitempty"`
	Text   string `json:"text"`
	TimeNs int64  `json:"time_ns,omitempty"`
	Size   int64  `json:"size"`
}

// MessagesMaxBytes caps the text of one messages answer. The cap is the
// helper's, not the caller's: a caller asking for the last 10 000 entries of
// a session full of tool output must not make the runner relay hundreds of
// MiB it never asked to hold.
const MessagesMaxBytes = 1 << 20

// Response is the line the helper writes.
type Response struct {
	V        int       `json:"v"`
	Status   Status    `json:"status"`
	Message  string    `json:"message,omitempty"`
	Kinds    []string  `json:"kinds,omitempty"`
	Sessions []Session `json:"sessions,omitempty"`
	Files    []File    `json:"files,omitempty"`
	// Size is, for a get answered ok, the number of bytes after the line.
	Size int64 `json:"size,omitempty"`
	// A messages answer: the session and the agent whose store holds it
	// (the newest one when none was named), its entries oldest first, and,
	// when they did not fit MessagesMaxBytes, Truncated with TotalSize the
	// text they had before the cut.
	Agent     string    `json:"agent,omitempty"`
	Session   string    `json:"session,omitempty"`
	Messages  []Message `json:"messages,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	TotalSize int64     `json:"total_size,omitempty"`
	// A timing answer, with Agent and Session.
	Timing *Timing `json:"timing,omitempty"`
	// A usage answer. Message then names the stores that could not be read.
	Usage *Usage `json:"usage,omitempty"`
}

// Usage is a usage answer: one entry per session read, oldest first. The
// sum over Sessions counts every model request in the transcripts once: a
// request an agent copied into another session (a fork) counts in the session
// that made it.
type Usage struct {
	ReadNs   int64          `json:"read_ns"`
	Sessions []UsageSession `json:"sessions"`
	// Incomplete: a store or a session could not be read, so what it used is
	// missing from Sessions; Response.Message says which.
	Incomplete bool `json:"incomplete,omitempty"`
	// State continues this read (Request.State). Opaque to the runner.
	State json.RawMessage `json:"state,omitempty"`
}

// UsageSession is one session's use. A subagent's session is part of the
// session that started it, as Rows with Subagent set.
type UsageSession struct {
	Agent string `json:"agent"`
	ID    string `json:"id"`
	// Unsupported: this agent records no token counts; nothing else is set.
	Unsupported bool       `json:"unsupported,omitempty"`
	Rows        []UsageRow `json:"rows,omitempty"`
	// CostMicroUSD is what the agent itself reported the session cost, in
	// millionths of a US dollar; nil when it reported none. The harness
	// computes no price. CostPartial: the report covers only part of Rows.
	CostMicroUSD *int64 `json:"cost_micro_usd,omitempty"`
	CostPartial  bool   `json:"cost_partial,omitempty"`
}

// UsageRow is one model's use in a session, by the session's own agent or by
// its subagents.
type UsageRow struct {
	Model    string `json:"model,omitempty"`
	Subagent bool   `json:"subagent,omitempty"`
	UsageTokens
}

// UsageTokens counts model requests and their tokens. The four token counts
// do not overlap: Input is what was sent and not read from the cache, Output
// includes reasoning.
type UsageTokens struct {
	Requests      uint64 `json:"requests"`
	Input         uint64 `json:"input"`
	Output        uint64 `json:"output"`
	CacheRead     uint64 `json:"cache_read"`
	CacheCreation uint64 `json:"cache_creation"`
}

// Add adds o to t.
func (t *UsageTokens) Add(o UsageTokens) {
	t.Requests += o.Requests
	t.Input += o.Input
	t.Output += o.Output
	t.CacheRead += o.CacheRead
	t.CacheCreation += o.CacheCreation
}

// Timing is a timing answer. Times are Unix nanoseconds of the store's
// clock. Between FirstNs and LastNs every instant is counted once: ToolNs
// while any call ran (call entry to result; calls side by side count once),
// ModelNs from the entry the model answered (a user turn or a tool result)
// to the model's last entry of that answer, GapNs the rest. Unsupported: the
// helper does not read this agent's store for times, and nothing else is set.
type Timing struct {
	Unsupported bool         `json:"unsupported,omitempty"`
	FirstNs     int64        `json:"first_ns"`
	LastNs      int64        `json:"last_ns"`
	ReadNs      int64        `json:"read_ns"`
	ToolNs      int64        `json:"tool_ns"`
	ModelNs     int64        `json:"model_ns"`
	GapNs       int64        `json:"gap_ns"`
	Calls       int          `json:"calls"`
	OpenCalls   int          `json:"open_calls"`
	Tools       []TimingTool `json:"tools,omitempty"`
	// ToolsOmitted counts the tools past TimingMaxTools, the shortest.
	ToolsOmitted int          `json:"tools_omitted,omitempty"`
	Top          []TimingCall `json:"top,omitempty"`
}

// TimingTool is one tool's calls: Name is the tool, and for a shell tool the
// command's first word after it ("Bash git"). TotalNs sums each call's own
// span, so it can add up to more than ToolNs.
type TimingTool struct {
	Name    string `json:"name"`
	Count   int    `json:"count"`
	TotalNs int64  `json:"total_ns"`
}

// TimingCall is one call: Args is a shell command's text, else the call's
// arguments as JSON, cut to TimingArgsMaxBytes; ArgsSize is its size before
// the cut. Open: no result in the session; DurationNs runs to the next user
// turn, else to LastNs.
type TimingCall struct {
	Name       string `json:"name"`
	StartNs    int64  `json:"start_ns"`
	DurationNs int64  `json:"duration_ns"`
	Open       bool   `json:"open,omitempty"`
	Args       string `json:"args"`
	ArgsSize   int    `json:"args_size"`
}

// The bounds of a timing answer: rows per tool, the longest calls a request
// may ask for, and the bytes of one call's Args.
const (
	TimingMaxTools     = 64
	TimingMaxTop       = 100
	TimingArgsMaxBytes = 512
)

// MaxLine bounds one JSON line in either direction. A sessions answer is the
// long one; at about 200 bytes a row this is some 300 000 sessions.
const MaxLine = 64 << 20
