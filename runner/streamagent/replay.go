package streamagent

import (
	"encoding/json"
	"fmt"

	"github.com/on-keyday/agent-harness/runner/agentlog"
)

// boundReplay marks events as replayed, caps their fields and keeps the END of
// the conversation, until the byte budget or the event cap is reached.
func boundReplay(events []Event) []Event {
	for i := range events {
		ev := &events[i]
		ev.Replay = true
		ev.Text = agentlog.TruncateBytes(ev.Text, replayTextCap)
		ev.Args = agentlog.TruncateBytes(ev.Args, replayFieldCap)
		ev.Result = agentlog.TruncateBytes(ev.Result, replayFieldCap)
	}
	size, start := 0, len(events)
	for start > 0 && len(events)-start < replayMaxEvents {
		b, _ := json.Marshal(events[start-1])
		if size+len(b) > replayBudgetBytes {
			break
		}
		size += len(b)
		start--
	}
	return events[start:]
}

func writeReplay(w *Writer, events []Event, total int) {
	_ = w.Event(Event{Kind: EventRaw, Replay: true,
		Text: fmt.Sprintf("── previous conversation: last %d of %d events ──", len(events), total)})
	for _, ev := range events {
		_ = w.Event(ev)
	}
	_ = w.Event(Event{Kind: EventRaw, Replay: true, Text: "── resumed ──"})
}

// ReplayConversation shows the operator the conversation a resumed agent goes
// on with, bounded and marked. It changes events.
func ReplayConversation(w *Writer, events []Event) {
	writeReplay(w, boundReplay(events), len(events))
}
