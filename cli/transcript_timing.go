package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// Where a session's time went (`transcript time`, issue 8e590833): the
// runner's transcript helper sums it from the times the agent's store keeps
// on each entry, and only the sums travel (a session's file is 8-33 MB).
// docs/superpowers/specs/2026-12-19-transcript-timing-design.md.

// transcriptTimeVerb names `transcript time` in its errors.
const transcriptTimeVerb = "time"

// TranscriptTimeDefaultTop is how many of the longest calls `transcript time`
// lists without --top, and what the task details show.
const TranscriptTimeDefaultTop = 10

// TranscriptTiming asks the task's runner where the time of a session went
// (the newest one when session is empty), with the top longest calls. The
// note is otherRunnerNote when another runner answered in the task runner's
// place.
func (c *Client) TranscriptTiming(ctx context.Context, taskIDHex, session string, top uint16) (protocol.TranscriptTimingBody, string, error) {
	if err := CheckTranscriptNames(session, ""); err != nil {
		return protocol.TranscriptTimingBody{}, "", err
	}
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return protocol.TranscriptTimingBody{}, "", err
	}
	body := protocol.TranscriptTimingRequest{TaskId: tid}
	body.SetSession([]byte(session))
	body.Params.Top = top
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptTiming}}
	req.SetTranscriptTiming(body)
	res, note, err := c.transcriptRoundTrip(ctx, transcriptTimeVerb, req, io.Discard)
	if err != nil {
		return protocol.TranscriptTimingBody{}, "", err
	}
	b := res.Timing()
	if b == nil {
		return protocol.TranscriptTimingBody{}, note, fmt.Errorf("transcript %s: an answer without its timing", transcriptTimeVerb)
	}
	return *b, joinNotes(note, string(res.Message)), nil
}

// timingDuration is a span as the timing output prints it: tenths of a
// second under a minute (most calls are short), else its two largest units.
func timingDuration(ns uint64) string {
	d := time.Duration(ns)
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return compactDuration(d)
}

func timingShare(part, whole uint64) string {
	if whole == 0 {
		return "-"
	}
	return fmt.Sprintf("%d%%", (part*100+whole/2)/whole)
}

// timingArgsLines is how many lines of a call's arguments the text shows: a
// heredoc would otherwise push the next call off a popup.
const timingArgsLines = 4

// RenderTranscriptTiming writes a timing answer as every surface shows it:
// the session, the split of its span, the per-tool sums and the longest
// calls with what they were given. The TUI's detail popup and the WebUI's
// task details show these same lines.
func RenderTranscriptTiming(w io.Writer, b protocol.TranscriptTimingBody, note string) {
	fmt.Fprintf(w, "session %s %s\n", TerminalSafe(string(b.Agent)), TerminalSafe(string(b.Session)))
	if b.Support == protocol.TranscriptTimingSupport_AgentUnsupported {
		fmt.Fprintf(w, "not measured: the runner's transcript helper does not read %s's store for times\n", TerminalSafe(string(b.Agent)))
		if note != "" {
			fmt.Fprintln(w, "note: "+TerminalSafe(note))
		}
		return
	}
	if b.FirstNs == 0 || b.LastNs < b.FirstNs {
		fmt.Fprintln(w, "no entry of this session has a time: nothing to measure")
		if note != "" {
			fmt.Fprintln(w, "note: "+TerminalSafe(note))
		}
		return
	}
	span := b.LastNs - b.FirstNs
	fmt.Fprintf(w, "span %s, %s to %s (last entry %s before the read)\n",
		timingDuration(span), recordTime(b.FirstNs), recordTime(b.LastNs), timingDuration(b.ReadNs-min(b.ReadNs, b.LastNs)))
	// The open count is printed at zero too: zero is a measurement.
	calls := fmt.Sprintf("%d calls, %d without a result", b.Calls, b.OpenCalls)
	if b.OpenCalls > 0 {
		calls += ", counted to the last entry"
	}
	fmt.Fprintf(w, "  tool   %8s %4s  (%s)\n", timingDuration(b.ToolNs), timingShare(b.ToolNs, span), calls)
	fmt.Fprintf(w, "  model  %8s %4s  (from the entry the model answered to its last entry)\n", timingDuration(b.ModelNs), timingShare(b.ModelNs, span))
	fmt.Fprintf(w, "  gap    %8s %4s  (neither: waiting for a human, between runs)\n", timingDuration(b.GapNs), timingShare(b.GapNs, span))
	if len(b.Tools) > 0 {
		fmt.Fprintln(w, "by tool (each call's own span; calls side by side each count):")
		width := 0
		for _, t := range b.Tools {
			width = max(width, len(TerminalSafe(string(t.Name))))
		}
		for _, t := range b.Tools {
			fmt.Fprintf(w, "  %-*s %5d %8s\n", width, TerminalSafe(string(t.Name)), t.Count, timingDuration(t.TotalNs))
		}
	}
	if b.ToolsOmitted > 0 {
		fmt.Fprintf(w, "  (%d more tools, each shorter)\n", b.ToolsOmitted)
	}
	if len(b.Top) > 0 {
		fmt.Fprintln(w, "longest calls:")
	}
	for i, c := range b.Top {
		head := fmt.Sprintf("  %2d. %8s  %s  %s", i+1, timingDuration(c.DurationNs), TerminalSafe(string(c.Name)), recordTime(c.StartNs))
		if c.Open() {
			head += "  no result"
		}
		if uint32(len(c.Args)) < c.ArgsSize {
			head += fmt.Sprintf("  (cut: %s of %s)", humanBytes(uint64(len(c.Args))), humanBytes(uint64(c.ArgsSize)))
		}
		fmt.Fprintln(w, head)
		args := strings.TrimRight(TerminalSafe(string(c.Args)), "\n")
		if args == "" {
			continue
		}
		lines := strings.Split(args, "\n")
		for i, line := range lines {
			if i == timingArgsLines {
				more := "lines"
				if len(lines)-i == 1 {
					more = "line"
				}
				fmt.Fprintf(w, "      … %d more %s (`transcript time --json` has them)\n", len(lines)-i, more)
				break
			}
			fmt.Fprintln(w, "      "+line)
		}
	}
	if note != "" {
		fmt.Fprintln(w, "note: "+TerminalSafe(note))
	}
}

// TranscriptTimingJSON is `transcript time --json`: every number exact and
// always present, times as unix ns.
type TranscriptTimingJSON struct {
	Agent        string                     `json:"agent"`
	Session      string                     `json:"session"`
	Measured     bool                       `json:"measured"`
	FirstNs      uint64                     `json:"first_ns"`
	LastNs       uint64                     `json:"last_ns"`
	ReadNs       uint64                     `json:"read_ns"`
	ToolNs       uint64                     `json:"tool_ns"`
	ModelNs      uint64                     `json:"model_ns"`
	GapNs        uint64                     `json:"gap_ns"`
	Calls        uint32                     `json:"calls"`
	OpenCalls    uint32                     `json:"open_calls"`
	Tools        []TranscriptTimingToolJSON `json:"tools"`
	ToolsOmitted uint32                     `json:"tools_omitted"`
	Top          []TranscriptTimingCallJSON `json:"top"`
	Note         string                     `json:"note"`
}

type TranscriptTimingToolJSON struct {
	Name    string `json:"name"`
	Count   uint32 `json:"count"`
	TotalNs uint64 `json:"total_ns"`
}

type TranscriptTimingCallJSON struct {
	Name       string `json:"name"`
	StartNs    uint64 `json:"start_ns"`
	DurationNs uint64 `json:"duration_ns"`
	Open       bool   `json:"open"`
	Args       string `json:"args"`
	ArgsSize   uint32 `json:"args_size"`
}

// TranscriptTimingAsJSON is b as `transcript time --json` writes it.
func TranscriptTimingAsJSON(b protocol.TranscriptTimingBody, note string) TranscriptTimingJSON {
	j := TranscriptTimingJSON{
		Agent: string(b.Agent), Session: string(b.Session),
		Measured: b.Support == protocol.TranscriptTimingSupport_Measured,
		FirstNs:  b.FirstNs, LastNs: b.LastNs, ReadNs: b.ReadNs,
		ToolNs: b.ToolNs, ModelNs: b.ModelNs, GapNs: b.GapNs,
		Calls: b.Calls, OpenCalls: b.OpenCalls, ToolsOmitted: b.ToolsOmitted,
		Tools: []TranscriptTimingToolJSON{}, Top: []TranscriptTimingCallJSON{}, Note: note,
	}
	for _, t := range b.Tools {
		j.Tools = append(j.Tools, TranscriptTimingToolJSON{Name: string(t.Name), Count: t.Count, TotalNs: t.TotalNs})
	}
	for _, c := range b.Top {
		j.Top = append(j.Top, TranscriptTimingCallJSON{
			Name: string(c.Name), StartNs: c.StartNs, DurationNs: c.DurationNs, Open: c.Open(),
			Args: string(c.Args), ArgsSize: c.ArgsSize,
		})
	}
	return j
}

// TranscriptTimeWith prints `transcript time` on c.
func TranscriptTimeWith(ctx context.Context, c *Client, taskIDHex, session string, top uint16, asJSON bool, out io.Writer) error {
	b, note, err := c.TranscriptTiming(ctx, taskIDHex, session, top)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(TranscriptTimingAsJSON(b, note))
	}
	RenderTranscriptTiming(out, b, note)
	return nil
}

// TranscriptTime is `transcript time` for the CLI, on a fresh connection.
func TranscriptTime(ctx context.Context, peerCID objproto.ConnectionID, taskIDHex, session string, top uint16, asJSON bool, out io.Writer) error {
	return transcriptDial(ctx, peerCID, func(c *Client) error {
		return TranscriptTimeWith(ctx, c, taskIDHex, session, top, asJSON, out)
	})
}

// TimingText is a task's timing as the task details show it: the lines
// RenderTranscriptTiming writes, read once when the details open and again
// when they are refreshed, never polled. At is when it was fetched (this
// client's clock).
type TimingText struct {
	Text string
	At   time.Time
}

// TranscriptTimingText reads the newest session's timing for a task's
// details, with the default number of longest calls.
func TranscriptTimingText(ctx context.Context, c *Client, taskIDHex string) (TimingText, error) {
	b, note, err := c.TranscriptTiming(ctx, taskIDHex, "", TranscriptTimeDefaultTop)
	tt := TimingText{At: time.Now()}
	if err != nil {
		return tt, err
	}
	var sb strings.Builder
	RenderTranscriptTiming(&sb, b, note)
	tt.Text = strings.TrimRight(sb.String(), "\n")
	return tt, nil
}

// TimingHeader is the label line every task-details surface puts above the
// text: when it was fetched.
func (t TimingText) TimingHeader() string {
	return "time spent (fetched " + t.At.Local().Format("15:04:05") + ", transcript time)"
}
