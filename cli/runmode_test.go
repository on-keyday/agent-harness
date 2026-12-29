package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestBuildOpenInteractiveRequestCarriesRunModeConditions(t *testing.T) {
	oi := buildOpenInteractiveRequest("/r", SessionOpts{
		RunModeSet: true, Background: true, Detached: true,
		RunOpts: RunOpts{Deadline: new(time.Hour), TurnEnd: new(protocol.TurnEndSignal_Quiet), SizeSet: true, Rows: 40, Cols: 120},
	})
	if !oi.RunModeSet() || !oi.Background() || !oi.Run.DeadlinePresent() || !oi.Run.TurnEndPresent() ||
		*oi.Run.DeadlineMs() != 3600000 || *oi.Run.TurnEnd() != protocol.TurnEndSignal_Quiet || oi.Run.QuietPresent() {
		t.Fatalf("request %+v", oi)
	}
	// Nothing set: none of the new bits.
	plain := buildOpenInteractiveRequest("/r", SessionOpts{})
	if plain.RunModeSet() || plain.Background() || plain.Run.ConditionsNamed() || plain.PromptPresent() {
		t.Fatalf("zero opts set run-mode bits: %+v", plain)
	}
}

// The prompt rides a stream; the client refuses one the server would refuse
// before sending anything.
func TestPromptOverCapRefusedClientSide(t *testing.T) {
	if err := checkPrompt(strings.Repeat("a", protocol.PromptMax+1)); err == nil || !strings.Contains(err.Error(), "16384") {
		t.Fatalf("over-cap prompt: %v", err)
	}
	if err := checkPrompt(strings.Repeat("a", protocol.PromptMax)); err != nil {
		t.Fatalf("at-cap prompt refused: %v", err)
	}
}

func TestNewOpenStatusesHaveTexts(t *testing.T) {
	for _, st := range []protocol.OpenInteractiveStatus{
		protocol.OpenInteractiveStatus_DeadlineRequired, protocol.OpenInteractiveStatus_ProfileRequired,
		protocol.OpenInteractiveStatus_PromptRequired, protocol.OpenInteractiveStatus_TurnEndUnsupported,
		protocol.OpenInteractiveStatus_PromptTooLarge, protocol.OpenInteractiveStatus_BadPrompt,
		protocol.OpenInteractiveStatus_ConditionsWithoutBackground,
	} {
		err := openInteractiveStatusError("/r", "", st, nil)
		if err == nil || strings.Contains(err.Error(), "status=") {
			t.Errorf("%v: %v", st, err)
		}
	}
	if err := openInteractiveStatusError("/r", "", protocol.OpenInteractiveStatus_PromptTooLarge, nil); !strings.Contains(err.Error(), "16384") {
		t.Errorf("prompt_too_large text does not name the cap: %v", err)
	}
}

func TestSessionModeStatusTexts(t *testing.T) {
	for _, st := range []protocol.SessionModeStatus{
		protocol.SessionModeStatus_NotFound, protocol.SessionModeStatus_NotSession, protocol.SessionModeStatus_Queued,
		protocol.SessionModeStatus_DeadlineRequired, protocol.SessionModeStatus_TurnEndUnsupported,
		protocol.SessionModeStatus_InternalError, protocol.SessionModeStatus_SelfSwitchRefused,
	} {
		if err := sessionModeStatusError(st, nil); err == nil || strings.Contains(err.Error(), "status=") {
			t.Errorf("%v: %v", st, err)
		}
	}
	if err := sessionModeStatusError(protocol.SessionModeStatus_Ok, nil); err != nil {
		t.Errorf("ok: %v", err)
	}
	// The server's message is the answer when it gives one (not_session names
	// oneshot vs not running).
	if err := sessionModeStatusError(protocol.SessionModeStatus_NotSession, []byte("the task is not running")); !strings.Contains(err.Error(), "not running") {
		t.Errorf("server message dropped: %v", err)
	}
}

// A drained runner is its own refusal, with the server's sentence, and a pin a
// resume that only preferred the runner gets past.
func TestRunnerDrainingError(t *testing.T) {
	msg := []byte("runner host-a is draining")
	err := openInteractiveStatusError("", "", protocol.OpenInteractiveStatus_RunnerDraining, msg)
	if !errors.Is(err, ErrRunnerDraining) || errors.Is(err, ErrPinnedLacksRoot) || !PinMissed(err) || !strings.Contains(err.Error(), string(msg)) {
		t.Fatalf("err %v", err)
	}
	if err := openInteractiveStatusError("", "", protocol.OpenInteractiveStatus_RunnerDraining, nil); !errors.Is(err, ErrRunnerDraining) {
		t.Fatalf("fixed text: %v", err)
	}
	if got := WaitStr(&protocol.TaskInfo{WaitReason: protocol.WaitReason_RunnerDraining}); got != "runner_draining" {
		t.Fatalf("wait %q", got)
	}
}

// A pin to a connected runner that does not serve the repo is its own
// refusal, with the server's sentence, and a pin the resume retry gets past
// (PinMissed) as it gets past pinned_not_found.
func TestPinnedLacksRootError(t *testing.T) {
	msg := []byte("runner cloud-vm is connected but does not serve /x/repo")
	err := openInteractiveStatusError("", "", protocol.OpenInteractiveStatus_PinnedLacksRoot, msg)
	if err == nil || err.Error() != "interactive pinned_lacks_root: "+string(msg) {
		t.Fatalf("err %v", err)
	}
	if !errors.Is(err, ErrPinnedLacksRoot) || errors.Is(err, ErrPinnedNotFound) || !PinMissed(err) {
		t.Fatalf("classification of %v", err)
	}
	if err := openInteractiveStatusError("", "", protocol.OpenInteractiveStatus_PinnedLacksRoot, nil); !errors.Is(err, ErrPinnedLacksRoot) {
		t.Fatalf("fixed text: %v", err)
	}
	if err := openInteractiveStatusError("", "", protocol.OpenInteractiveStatus_PinnedNotFound, nil); !PinMissed(err) {
		t.Fatalf("pinned_not_found: %v", err)
	}
}

func TestRunStr(t *testing.T) {
	queued := protocol.TaskInfo{Status: protocol.TaskStatus_Queued, RunMode: protocol.RunMode_Background, WaitReason: protocol.WaitReason_AllBusy}
	if got := RunStr(&queued); got != "run=bg wait=all_busy" {
		t.Errorf("queued: %q", got)
	}
	placing := queued
	placing.WaitReason = protocol.WaitReason_None
	if got := RunStr(&placing); got != "run=bg wait=placing" {
		t.Errorf("placing: %q", got)
	}
	// lacks_root names the runner by the task's selector; the parent-hop row
	// carries the zero one and reads plain lacks_root.
	lacks := queued
	lacks.WaitReason = protocol.WaitReason_LacksRoot
	lacks.SetWaitSelector(protocol.RunnerSelector{})
	if got := RunStr(&lacks); got != "run=bg wait=lacks_root" {
		t.Errorf("lacks_root, no selector: %q", got)
	}
	sel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_ByHostname}
	sel.SetHostname(protocol.Hostname{NameLen: uint8(len("cloud-vm")), Name: []byte("cloud-vm")})
	lacks.SetWaitSelector(sel)
	if got := RunStr(&lacks); got != "run=bg wait=lacks_root:cloud-vm" {
		t.Errorf("lacks_root: %q", got)
	}
	agent := lacks
	agent.WaitReason = protocol.WaitReason_LacksAgent
	agent.SetAgentProfile([]byte("codex"))
	if got := RunStr(&agent); got != "run=bg wait=lacks_agent:codex" {
		t.Errorf("lacks_agent: %q", got)
	}
	if j := newTaskJSON(&lacks, nil); j.WaitReason != "lacks_root" || j.WaitRunner != "cloud-vm" {
		t.Errorf("json: wait_reason=%q wait_runner=%q", j.WaitReason, j.WaitRunner)
	}
	// until= is the deadline on the reader's clock; the date joins it once
	// the deadline is a day or more away, where a bare time is ambiguous.
	// The expectation is read in time.Local rather than time.Local being set:
	// goroutines other tests leave behind call time.Now, which reads it (a
	// data race CI caught).
	at := time.Date(2026, 11, 13, 8, 30, 0, 0, time.UTC)
	local := at.Local()
	running := protocol.TaskInfo{Status: protocol.TaskStatus_Detached, RunMode: protocol.RunMode_Background, DeadlineNs: uint64(at.UnixNano()), DeadlineRemainingMs: 90_000}
	if got, want := RunStr(&running), "run=bg deadline=1m30s until="+local.Format("15:04"); got != want {
		t.Errorf("running: %q, want %q", got, want)
	}
	far := running
	far.DeadlineRemainingMs = uint64((30 * time.Hour).Milliseconds())
	if got, want := RunStr(&far), "run=bg deadline=30h0m0s until="+local.Format("01-02T15:04"); got != want {
		t.Errorf("running, a day out: %q, want %q", got, want)
	}
	ended := protocol.TaskInfo{Status: protocol.TaskStatus_Cancelled, EndedAt: 5, RunMode: protocol.RunMode_Background, EndReason: protocol.EndReason_TurnDoneQuiet}
	if got := RunStr(&ended); got != "run=bg end=turn_done_quiet" {
		t.Errorf("ended: %q", got)
	}
	byOperator := protocol.TaskInfo{Status: protocol.TaskStatus_Cancelled, EndedAt: 5, EndReason: protocol.EndReason_Cancelled}
	if got := RunStr(&byOperator); got != "end=cancelled by=operator" {
		t.Errorf("operator cancel: %q", got)
	}
	byAgent := byOperator
	byAgent.CancelledBy.Id[0], byAgent.CancelledBy.Id[1] = 0xab, 0xcd
	if got := RunStr(&byAgent); got != "end=cancelled by=abcd0000" {
		t.Errorf("agent cancel: %q", got)
	}
	hidden := byOperator
	hidden.SetCancelledByHidden(true)
	if got := RunStr(&hidden); got != "end=cancelled by=hidden" {
		t.Errorf("hidden cancel: %q", got)
	}
	legacy := protocol.TaskInfo{Status: protocol.TaskStatus_Succeeded, EndedAt: 5}
	if got := RunStr(&legacy); got != "end=unknown" {
		t.Errorf("legacy terminal: %q", got)
	}
	if got := RunStr(&protocol.TaskInfo{Status: protocol.TaskStatus_Running}); got != "" {
		t.Errorf("foreground running: %q", got)
	}
}

func TestRunModeFlagsApply(t *testing.T) {
	var o SessionOpts
	RunModeFlags{Background: true, Prompt: "p", Deadline: time.Hour}.Apply(&o)
	if !o.RunModeSet || !o.Background || !o.Detached || o.Prompt != "p" || o.Deadline == nil || *o.Deadline != time.Hour || o.Quiet != nil {
		t.Fatalf("background: %+v", o)
	}
	// A resume naming no mode but carrying conditions: detached, mode unset.
	var r SessionOpts
	RunModeFlags{Deadline: time.Minute}.Apply(&r)
	if r.RunModeSet || !r.Detached || r.Deadline == nil {
		t.Fatalf("conditions only: %+v", r)
	}
	var f SessionOpts
	RunModeFlags{Foreground: true}.Apply(&f)
	if !f.RunModeSet || f.Background || f.conditionsNamed() || f.Detached {
		t.Fatalf("foreground: %+v", f)
	}
	var none SessionOpts
	RunModeFlags{}.Apply(&none)
	if none.RunModeSet || none.RunOpts.named() || none.Detached {
		t.Fatalf("nothing set changed opts: %+v", none)
	}
}

// --rows 0 --cols 0 sends no size: a detached open's 0x0 stays possible.
func TestRowsColsZeroSendsNoSize(t *testing.T) {
	oi := buildOpenInteractiveRequest("/r", SessionOpts{Detached: true, RunOpts: RunOpts{SizeSet: true}})
	if r, c := oi.Run.InitialRows(), oi.Run.InitialCols(); r == nil || c == nil || *r != 0 || *c != 0 {
		t.Fatalf("size %v x %v, want 0 x 0 (the server applies none)", r, c)
	}
}

// The refusal says how to resume instead: without the conversation (TUI R).
func TestModeChangeWithConversationMessage(t *testing.T) {
	err := runModeStatusError(protocol.OpenInteractiveStatus_ModeChangeWithConversation)
	if err == nil || !strings.Contains(err.Error(), "--resume-conversation") || !strings.Contains(err.Error(), "TUI R") {
		t.Fatalf("message: %v", err)
	}
}
