package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// The last entries of a session's conversation (`transcript get --last`,
// issue b3f4bca4): the runner's transcript helper reads each agent's own
// format and answers in roles every agent shares, so nothing here knows an
// agent.

// transcriptRoleNames are the roles' names as `--roles` and the output spell
// them, in the wire enum's order.
var transcriptRoleNames = []struct {
	role protocol.TranscriptRole
	name string
	set  func(*protocol.TranscriptRoles)
}{
	{protocol.TranscriptRole_Assistant, "assistant", func(r *protocol.TranscriptRoles) { r.SetAssistant(true) }},
	{protocol.TranscriptRole_User, "user", func(r *protocol.TranscriptRoles) { r.SetUser(true) }},
	{protocol.TranscriptRole_ToolUse, "tool_use", func(r *protocol.TranscriptRoles) { r.SetToolUse(true) }},
	{protocol.TranscriptRole_ToolResult, "tool_result", func(r *protocol.TranscriptRoles) { r.SetToolResult(true) }},
	{protocol.TranscriptRole_Thinking, "thinking", func(r *protocol.TranscriptRoles) { r.SetThinking(true) }},
}

// TranscriptDefaultRoles is what `transcript get --last` counts and prints
// without --roles: every role but thinking. It is the client's choice and the
// request names the roles, so changing it changes neither runner nor helper.
var TranscriptDefaultRoles = []string{"assistant", "user", "tool_use", "tool_result"}

// TranscriptRoleName is r as `--roles` spells it.
func TranscriptRoleName(r protocol.TranscriptRole) string {
	for _, x := range transcriptRoleNames {
		if x.role == r {
			return x.name
		}
	}
	return EnumWireName(r.String())
}

// ParseTranscriptRoles reads a --roles value: comma-separated role names;
// empty is TranscriptDefaultRoles.
func ParseTranscriptRoles(csv string) (protocol.TranscriptRoles, error) {
	names := TranscriptDefaultRoles
	if strings.TrimSpace(csv) != "" {
		names = strings.Split(csv, ",")
	}
	var bits protocol.TranscriptRoles
	for _, n := range names {
		n = strings.TrimSpace(n)
		found := false
		for _, x := range transcriptRoleNames {
			if x.name == n {
				x.set(&bits)
				found = true
			}
		}
		if !found {
			all := make([]string, 0, len(transcriptRoleNames))
			for _, x := range transcriptRoleNames {
				all = append(all, x.name)
			}
			return bits, fmt.Errorf("transcript get: unknown role %q; the roles are %s", n, strings.Join(all, ","))
		}
	}
	return bits, nil
}

// TranscriptMessages asks for the last `last` entries of a session (the
// newest one when session is empty) whose role is in roles. The note is
// otherRunnerNote when another runner answered in the task runner's place.
func (c *Client) TranscriptMessages(ctx context.Context, taskIDHex, session string, last uint16, roles protocol.TranscriptRoles) (protocol.TranscriptMessagesBody, string, error) {
	if err := CheckTranscriptNames(session, ""); err != nil {
		return protocol.TranscriptMessagesBody{}, "", err
	}
	tid, err := parseTaskIDHex(taskIDHex)
	if err != nil {
		return protocol.TranscriptMessagesBody{}, "", err
	}
	body := protocol.TranscriptMessagesRequest{TaskId: tid}
	body.SetSession([]byte(session))
	body.Params.Last = max(last, 1)
	body.Params.Roles = roles
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_TranscriptMessages}}
	req.SetTranscriptMessages(body)
	res, note, err := c.transcriptRoundTrip(ctx, transcriptLastVerb, req, io.Discard)
	if err != nil {
		return protocol.TranscriptMessagesBody{}, "", err
	}
	b := res.Messages()
	if b == nil {
		return protocol.TranscriptMessagesBody{}, note, fmt.Errorf("transcript %s: an answer without its entries", transcriptLastVerb)
	}
	return *b, joinNotes(note, string(res.Message)), nil
}

// transcriptLastVerb names `transcript get --last` in its errors.
const transcriptLastVerb = "get --last"

// TerminalSafe drops control characters (C0 but newline and tab, DEL, C1):
// an entry is the agent's or a tool's text, and an escape sequence in it
// could hide the text beside it or retitle the operator's terminal.
func TerminalSafe(s string) string { return issueSafe(s, true) }

// RenderTranscriptMessages writes the entries as `transcript get --last`
// prints them: a line naming the session, then each entry under a line with
// its role (and tool) and time, then what the helper cut, if anything.
func RenderTranscriptMessages(w io.Writer, b protocol.TranscriptMessagesBody, note string) {
	fmt.Fprintf(w, "session %s %s\n", TerminalSafe(string(b.Agent)), TerminalSafe(string(b.Session)))
	if len(b.Messages) == 0 {
		fmt.Fprintln(w, "(no entries of these roles)")
	}
	for _, m := range b.Messages {
		head := "── " + TranscriptRoleName(m.Role)
		if len(m.Name) > 0 {
			head += " " + TerminalSafe(string(m.Name))
		}
		if m.TimeNs != 0 {
			head += " · " + recordTime(m.TimeNs)
		}
		if uint64(len(m.Text)) < m.Size {
			head += fmt.Sprintf(" · cut: %s of %s", humanBytes(uint64(len(m.Text))), humanBytes(m.Size))
		}
		fmt.Fprintln(w, head+" ──")
		fmt.Fprintln(w, strings.TrimRight(TerminalSafe(string(m.Text)), "\n"))
	}
	if b.Truncated() {
		fmt.Fprintf(w, "note: the runner's transcript helper caps one answer's text; these entries held %s, and what did not fit was cut or left out (oldest first)\n",
			humanBytes(b.TotalSize))
	}
	if note != "" {
		fmt.Fprintln(w, "note: "+TerminalSafe(note))
	}
}

// TranscriptLastMode decides which form a `transcript get` is: the last
// entries (--last, or no session named) with how many, or a file. A file
// named beside --last, or --roles without it, is refused rather than one
// silently ignored.
func TranscriptLastMode(last uint16, session, file, roles string) (uint16, bool, error) {
	entries := last > 0 || session == ""
	switch {
	case entries && file != "":
		return 0, false, fmt.Errorf("transcript get: --last prints conversation entries and takes no file; drop the file name, or --last to fetch the file")
	case !entries && roles != "":
		return 0, false, fmt.Errorf("transcript get: --roles goes with --last (or with no session); a file is sent whole")
	case !entries:
		return 0, false, nil
	}
	return max(last, 1), true, nil
}

// TranscriptLastWith prints the last entries for `transcript get --last`.
func TranscriptLastWith(ctx context.Context, c *Client, taskIDHex, session string, last uint16, rolesCSV string, out io.Writer) error {
	roles, err := ParseTranscriptRoles(rolesCSV)
	if err != nil {
		return err
	}
	b, note, err := c.TranscriptMessages(ctx, taskIDHex, session, last, roles)
	if err != nil {
		return err
	}
	RenderTranscriptMessages(out, b, note)
	return nil
}

// TranscriptLast is `transcript get --last` for the CLI, on a fresh connection.
func TranscriptLast(ctx context.Context, peerCID objproto.ConnectionID, taskIDHex, session string, last uint16, rolesCSV string, out io.Writer) error {
	return transcriptDial(ctx, peerCID, func(c *Client) error {
		return TranscriptLastWith(ctx, c, taskIDHex, session, last, rolesCSV, out)
	})
}

// LastMessage is a task's last assistant text, as a task's detail shows it:
// read once when the detail opens and again when it is refreshed, never
// polled. At is when it was fetched (this client's clock), not when it was
// written.
type LastMessage struct {
	Text    string    // TerminalSafe; "" with None
	None    bool      // the newest session holds no assistant text
	Session string    // the session it was read from
	Written time.Time // when the agent wrote it; zero when the store keeps no time
	At      time.Time
	Note    string
}

// TranscriptLastMessage reads the newest session's last assistant entry.
func TranscriptLastMessage(ctx context.Context, c *Client, taskIDHex string) (LastMessage, error) {
	var roles protocol.TranscriptRoles
	roles.SetAssistant(true)
	b, note, err := c.TranscriptMessages(ctx, taskIDHex, "", 1, roles)
	lm := LastMessage{At: time.Now(), Note: note}
	if err != nil {
		return lm, err
	}
	lm.Session = string(b.Session)
	if len(b.Messages) == 0 {
		lm.None = true
		return lm, nil
	}
	m := b.Messages[len(b.Messages)-1]
	lm.Text = strings.TrimRight(TerminalSafe(string(m.Text)), "\n")
	if uint64(len(m.Text)) < m.Size {
		lm.Text += fmt.Sprintf("\n[cut by the runner's transcript helper: %s of %s]", humanBytes(uint64(len(m.Text))), humanBytes(m.Size))
	}
	if m.TimeNs != 0 {
		lm.Written = time.Unix(0, int64(m.TimeNs))
	}
	return lm, nil
}

// LastMessageHeader is the label line every surface puts above the text:
// when it was fetched, and when it was written where the store says.
func (m LastMessage) LastMessageHeader() string {
	h := "last message (fetched " + m.At.Local().Format("15:04:05")
	if !m.Written.IsZero() {
		h += ", written " + m.Written.Local().Format("2006-01-02 15:04:05")
	}
	return h + ")"
}
