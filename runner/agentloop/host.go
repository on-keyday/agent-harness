//go:build linux

package agentloop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// host is what the loop runs on the runner's host: harness-cli, with the task's
// ticket. Nothing the sandbox says chooses the program or its flags.
type host struct {
	cli    string // harness-cli
	errOut io.Writer
}

const (
	hostCallTimeout = 30 * time.Second
	inboxAttempts   = 3
	// maxBoardText bounds what one read of the inbox puts in the conversation.
	maxBoardText = 256 << 10
)

func (h host) run(ctx context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, hostCallTimeout)
	defer cancel()
	cmd := hostcmd.CommandContext(ctx, h.cli, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = errors.New("timed out")
		}
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				err = errors.New(msg)
			} else {
				err = fmt.Errorf("%w: %s", err, msg)
			}
		}
	}
	return out.String(), err
}

// inbox takes the board messages this task has not been given yet, as JSON
// lines: the read every other agent's prompt hook makes. "" means none. What was
// printed before an error comes back with it.
func (h host) inbox(ctx context.Context) (string, error) {
	// --hook kiro is the form without another agent's envelope around it.
	var out string
	var err error
	for n := 1; ; n++ {
		// Again only when nothing came: what was printed is off the list.
		out, err = h.run(ctx, "", "agent", "inbox", "--user-prompt-submit-hook", "--hook", "kiro")
		if err == nil || out != "" || ctx.Err() != nil || n == inboxAttempts {
			break
		}
		time.Sleep(time.Duration(n) * 200 * time.Millisecond)
	}
	var b strings.Builder
	full := false
	var cut []string // the seqs that did not fit
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// A body over the hook's limit is named and left out. The model may
		// have no way to fetch it, so it is fetched here.
		var rec struct {
			Seq     uint64 `json:"seq"`
			Omitted bool   `json:"payload_omitted"`
		}
		parsed := json.Unmarshal([]byte(line), &rec) == nil
		if full {
			if parsed {
				cut = append(cut, strconv.FormatUint(rec.Seq, 10))
			}
			continue
		}
		if parsed && rec.Omitted {
			if whole, err := h.run(ctx, "", "agent", "read", strconv.FormatUint(rec.Seq, 10)); err == nil {
				line = strings.TrimSpace(whole)
			}
		}
		if room := maxBoardText - b.Len(); len(line) > room {
			b.WriteString(clip(line, max(room, 0)))
			b.WriteString("\n" + truncatedNoteStart + "the rest of this message cut ...]\n")
			full = true
			continue
		}
		b.WriteString(line + "\n")
	}
	if len(cut) > 0 {
		fmt.Fprintf(&b, "%smessages not shown, by seq: %s ...]\n", truncatedNoteStart, clip(strings.Join(cut, ", "), 4<<10))
	}
	return b.String(), err
}

type sendArgs struct {
	Topic     string `json:"topic"`
	Text      string `json:"text"`
	InReplyTo uint64 `json:"in_reply_to"`
}

// send is agent_send. The text goes by stdin and the topic in one argument with
// its flag, so neither can become a flag.
func (h host) send(ctx context.Context, raw json.RawMessage) toolReply {
	var a sendArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return toolReply{Content: "arguments: " + err.Error(), IsError: true}
	}
	if a.Text == "" || (a.Topic == "" && a.InReplyTo == 0) {
		return toolReply{Content: "text, and topic or in_reply_to, are needed", IsError: true}
	}
	args := []string{"agent", "send", "--data=-"}
	if a.Topic != "" {
		args = append(args, "--topic="+a.Topic)
	}
	if a.InReplyTo != 0 {
		args = append(args, "--in-reply-to="+strconv.FormatUint(a.InReplyTo, 10))
	}
	out, err := h.run(ctx, a.Text, args...)
	if err != nil {
		return toolReply{Content: strings.TrimSpace(out + "\n" + err.Error()), IsError: true}
	}
	return toolReply{Content: strings.TrimSpace(out)}
}

// reportLifecycle runs in one goroutine, in order: the state the server keeps is
// the last one reported.
func (h host) reportLifecycle(states <-chan string, done chan<- struct{}) {
	defer close(done)
	for s := range states {
		// harness-cli lifecycle exits 0 and names a failure on stderr.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := hostcmd.CommandContext(ctx, h.cli, "lifecycle", s)
		cmd.Stderr = h.errOut
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(h.errOut, "harness-agent: lifecycle %s: %v\n", s, err)
		}
		cancel()
	}
}
