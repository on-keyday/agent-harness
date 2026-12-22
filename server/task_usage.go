package server

import (
	"encoding/hex"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The tokens a task used, as its runners report them (issue 4da8d0ab,
// docs/superpowers/specs/2026-12-23-task-token-usage-design.md, stage 2).

// maxUsageRows bounds one task's rows: hosts it ran on times agents used
// there. Past it a new row is refused; the held ones still update.
const maxUsageRows = 64

// UsageRow is what one agent used for a task on one host, over every session
// of the task there: the runner's last reading. It is also the WAL's form, so
// its keys are kept.
type UsageRow struct {
	Host       string      `json:"host"`
	Agent      string      `json:"agent"`
	State      uint8       `json:"state"` // protocol.TaskUsageStatus
	Incomplete bool        `json:"incomplete,omitempty"`
	ReadAt     uint64      `json:"read_at"` // the runner's clock
	Total      UsageCounts `json:"total"`
	Subagents  UsageCounts `json:"subagents"`
	Cost       *UsageCost  `json:"cost,omitempty"` // nil: the agent reported none
}

type UsageCounts struct {
	Requests      uint64 `json:"requests"`
	Input         uint64 `json:"input"`
	Output        uint64 `json:"output"`
	CacheRead     uint64 `json:"cache_read"`
	CacheCreation uint64 `json:"cache_creation"`
}

type UsageCost struct {
	MicroUSD uint64 `json:"micro_usd"`
	Partial  bool   `json:"partial,omitempty"`
}

func usageCounts(c protocol.TokenCounts) UsageCounts {
	return UsageCounts{c.Requests, c.InputTokens, c.OutputTokens, c.CacheReadTokens, c.CacheCreationTokens}
}

func (c UsageCounts) addTo(t *protocol.TokenCounts) {
	t.Requests += c.Requests
	t.InputTokens += c.Input
	t.OutputTokens += c.Output
	t.CacheReadTokens += c.CacheRead
	t.CacheCreationTokens += c.CacheCreation
}

// usageHost names the host whose transcripts a reading is of. Two runners on
// one host read the same files, so a task moved between them is not counted
// twice; a runner that is not Known shares them with none.
func usageHost(h RunnerHost, id protocol.RunnerID) string {
	if !h.Known() {
		return "runner:" + id.Hex()
	}
	return fmt.Sprintf("%s/%s/%t", hex.EncodeToString(h.Key), h.Hostname, h.IsolatedState)
}

// SetUsage records a runner's reading for the task it last ran, and reports
// whether anything was: not for an unknown task, a state no runner may
// report, a reading older than the one held (datagrams reorder), or the held
// one again (a runner repeats them on every connection). A task
// that has ended is written to the WAL again, its earlier record holding the
// reading before this one.
func (s *TaskStore) SetUsage(id string, m *protocol.TaskUsage) bool {
	switch m.Status {
	case protocol.TaskUsageStatus_Measured, protocol.TaskUsageStatus_AgentUnsupported, protocol.TaskUsageStatus_SharedDirectory:
	default:
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return false
	}
	row := UsageRow{Host: usageHost(t.AssignedHost, t.AssignedTo), Agent: string(m.Agent), State: uint8(m.Status), Incomplete: m.Incomplete(), ReadAt: m.ReadAt}
	if m.Status == protocol.TaskUsageStatus_Measured {
		row.Total, row.Subagents = usageCounts(m.Total), usageCounts(m.Subagents)
		if m.Cost.Present() {
			row.Cost = &UsageCost{MicroUSD: m.Cost.MicroUsd, Partial: m.Cost.Partial()}
		}
	}
	// A new slice: an entry handed out by Get shares the old one.
	rows := slices.Clone(t.Usage)
	i := slices.IndexFunc(rows, func(r UsageRow) bool { return r.Host == row.Host && r.Agent == row.Agent })
	switch {
	case i >= 0 && (rows[i].ReadAt > row.ReadAt || reflect.DeepEqual(rows[i], row)):
		return false
	case i >= 0:
		rows[i] = row
	case len(rows) >= maxUsageRows:
		slog.Warn("task usage: too many hosts and agents; not recorded", "task_id", id, "rows", len(rows))
		return false
	default:
		rows = append(rows, row)
	}
	t.Usage, t.UsageAt = rows, time.Now().UnixNano()
	if scheduleTerminal(t.Status) {
		s.writeUsageLocked(id, t)
	}
	return true
}

// writeUsageLocked puts what the task used in the WAL. Called where a run
// ends or is held: otherwise its runner reports again to a server that
// restarted, and a held one's runner may not come back.
func (s *TaskStore) writeUsageLocked(id string, t *TaskEntry) {
	if s.wal == nil || len(t.Usage) == 0 {
		return
	}
	if err := s.wal.Write(WALEvent{Type: "task_usage", TaskID: id, Usage: t.Usage, Ts: t.UsageAt}); err != nil {
		slog.Error("WAL write failed", "op", "task_usage", "task_id", id, "err", err)
	}
}

// usageInfo adds the task's rows up for its listing.
func usageInfo(t *TaskEntry) protocol.TaskUsageInfo {
	var info protocol.TaskUsageInfo
	var measured, unmeasured, shared, incomplete, costMissing, costSeen bool
	for _, r := range t.Usage {
		incomplete = incomplete || r.Incomplete
		if protocol.TaskUsageStatus(r.State) != protocol.TaskUsageStatus_Measured {
			unmeasured = true
			shared = shared || protocol.TaskUsageStatus(r.State) == protocol.TaskUsageStatus_SharedDirectory
			continue
		}
		measured = true
		r.Total.addTo(&info.Total)
		r.Subagents.addTo(&info.Subagents)
		if r.Cost != nil {
			costSeen = true
			info.Cost.MicroUsd += r.Cost.MicroUSD
			costMissing = costMissing || r.Cost.Partial
		} else if r.Total != (UsageCounts{}) {
			costMissing = true
		}
	}
	switch {
	case measured:
		info.Status = protocol.TaskUsageStatus_Measured
		info.SetIncomplete(incomplete || unmeasured)
	case shared:
		info.Status = protocol.TaskUsageStatus_SharedDirectory
	case unmeasured:
		info.Status = protocol.TaskUsageStatus_AgentUnsupported
	}
	if costSeen {
		info.Cost.SetPresent(true)
		info.Cost.SetPartial(costMissing || unmeasured || incomplete)
	}
	info.ReportedAt = uint64(t.UsageAt)
	return info
}

// requestUsageSample asks the runner of a task whose turn ended to read what
// it used so far. Nothing is sent to a runner from before the request.
func (s *Server) requestUsageSample(taskHex string) {
	t, ok := s.eventTask(taskHex)
	if !ok || t.AssignedTo.IsZero() {
		return
	}
	e, ok := s.registry.GetByIdentity(t.AssignedTo)
	if !ok || e.Conn == nil || !e.UsageSamples {
		return
	}
	req := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_SampleUsage}
	req.SetSampleUsage(protocol.SampleUsageRequest{TaskId: taskIDFromHex(taskHex)})
	if err := sendRunnerRequest(e.Conn, req); err != nil {
		slog.Warn("sample_usage not sent", "task_id", taskHex, "err", err)
	}
}
