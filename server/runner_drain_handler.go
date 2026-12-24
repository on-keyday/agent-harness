package server

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// runner drain: one runner process is given no new task until it is undrained
// or restarts; what it runs goes on. Gated on runner_enroll within the same
// reach as runner kick (handleRunnerKick). The mark is the registry's
// (Registry.drained); every placement reads it through Candidates, and
// BindTask refuses one chosen before the mark was set.

func (h *TaskHandler) handleRunnerDrain(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerDrainRequest) {
	reply := func(body protocol.RunnerDrainResponse) {
		body.RequestId = requestID
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerDrain, RequestId: requestID}
		resp.SetRunnerDrain(body)
		respondAgent(conn, resp)
	}
	matches := h.runnersByPrefix(h.enrollReach(p), string(r.Prefix))
	if len(matches) > 1 {
		reply(protocol.RunnerDrainResponse{Status: protocol.RunnerDrainStatus_AmbiguousPrefix})
		return
	}
	if len(matches) == 0 {
		reply(protocol.RunnerDrainResponse{Status: protocol.RunnerDrainStatus_NotFound})
		return
	}
	e, changed, ok := h.Registry.SetDraining(matches[0].Identity, !r.Off())
	if !ok { // it left since the match
		reply(protocol.RunnerDrainResponse{Status: protocol.RunnerDrainStatus_NotFound})
		return
	}
	body := protocol.RunnerDrainResponse{Status: protocol.RunnerDrainStatus_Ok, ActiveTasks: uint16(len(e.ActiveTasks))}
	body.SetChanged(changed)
	body.Runner.Id = e.Identity
	body.Runner.SetHostname([]byte(e.Hostname))
	reply(body)
	if !changed {
		return
	}
	slog.Info("runner drain", "runner", e.Identity.Hex(), "host", e.Hostname, "draining", e.Draining,
		"by", h.enrolledBy(conn.ConnectionID()), "tasks", len(e.ActiveTasks))
	if h.OnRunnerUpdated != nil {
		h.OnRunnerUpdated(e)
	}
	if !e.Draining && h.OnChange != nil {
		// Tasks that waited for it (WaitReason.runner_draining) are placed now.
		go h.OnChange()
	}
}

// runnersByPrefix is the connected runners r reaches whose identity starts
// with prefix, 8-32 hex; none for any other length. One out of reach is not
// found, and cannot make a prefix ambiguous either (bound enrollment, C1).
func (h *TaskHandler) runnersByPrefix(r gate.RunnerReach, prefix string) []RunnerEntry {
	prefix = strings.ToLower(prefix)
	if len(prefix) < 8 || len(prefix) > 32 {
		return nil
	}
	var out []RunnerEntry
	for _, e := range h.reachableRunners(r) {
		if strings.HasPrefix(e.Identity.Hex(), prefix) {
			out = append(out, e)
		}
	}
	return out
}

// maxDrainedNamed and maxDrainedText bound a refusal, which is one datagram:
// the runners it names, and its bytes (a hostname and a repo path are free
// text), leaving room for how to undo it.
const (
	maxDrainedNamed = 5
	maxDrainedText  = 600
)

// drainRefusal is why a start that cannot wait finds no runner when a drained
// one is the reason: no other runner could take it. The text names the
// drained runners only when rv shows each of them; the selector's own words
// name one to anybody, as lacksRootRefusal does. profile is "" when the start
// resolved none. ok is false when some other runner could take it, or no
// drained one could.
func (h *TaskHandler) drainRefusal(rv gate.RunnerView, repo string, sel protocol.RunnerSelector, taskID, profile string, oneshot bool) (string, bool) {
	if h.Registry == nil {
		return "", false
	}
	if len(runsKind(h.Registry.PlacementCandidates(repo, sel, taskID, profile), oneshot)) > 0 {
		return "", false
	}
	drained := runsKind(h.Registry.DrainedCandidates(repo, sel, taskID, profile), oneshot)
	if len(drained) == 0 && len(h.Registry.PlacementCandidates(repo, sel, taskID, "")) == 0 {
		// Every runner of the repo is drained, whatever it offers.
		drained = h.Registry.DrainedCandidates(repo, sel, taskID, "")
	}
	if len(drained) == 0 {
		return "", false
	}
	msg := "every connected runner that could take this in " + repo + " is draining"
	if sel.Kind != protocol.RunnerSelectorKind_Any {
		msg = "runner " + sel.Target() + " is draining"
	}
	if showsEach(rv, drained) {
		var names []string
		for _, e := range drained[:min(len(drained), maxDrainedNamed)] {
			names = append(names, e.Identity.Hex()[:8]+" "+e.Hostname)
		}
		if n := len(drained) - maxDrainedNamed; n > 0 {
			names = append(names, fmt.Sprintf("%d more", n))
		}
		msg += " (" + strings.Join(names, ", ") + ")"
	}
	if len(msg) > maxDrainedText {
		msg = strings.ToValidUTF8(msg[:maxDrainedText], "") + "…"
	}
	return msg + ": it takes no new task until it restarts or runner drain --off", true
}

// pinnedDrainRefusal is drainRefusal for a start that is queued: one whose
// selector names runners is refused, one that names none waits for any
// (WaitReason.runner_draining).
func (h *TaskHandler) pinnedDrainRefusal(rv gate.RunnerView, repo string, sel protocol.RunnerSelector, taskID, profile string, kind protocol.TaskKind) (string, bool) {
	if sel.Kind == protocol.RunnerSelectorKind_Any {
		return "", false
	}
	return h.drainRefusal(rv, repo, sel, taskID, profile, kind == protocol.TaskKind_Oneshot)
}

// pinnedDrained is pinnedDrainRefusal for a start the server makes itself,
// whose refusal is stored where any reader finds it: it names no runner but
// the selector's.
func (s *Server) pinnedDrained(repo string, sel protocol.RunnerSelector, taskID, profile string, kind protocol.TaskKind) (string, bool) {
	if s.taskHandler == nil {
		return "", false
	}
	return s.taskHandler.pinnedDrainRefusal(gate.RunnerView{}, repo, sel, taskID, profile, kind)
}

// runsKind is rs without the runners that do not run --oneshot, when the
// start is one (A-D29).
func runsKind(rs []RunnerEntry, oneshot bool) []RunnerEntry {
	if !oneshot {
		return rs
	}
	return slices.DeleteFunc(slices.Clone(rs), func(e RunnerEntry) bool { return !e.OneshotSessions })
}

// runnerDrainingError is a schedule's firing or an issue's decision whose
// selector names runners that are drained (pinnedDrainRefusal's text).
type runnerDrainingError struct{ msg string }

func (e *runnerDrainingError) Error() string { return "runner_draining: " + e.msg }
