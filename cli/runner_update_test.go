//go:build !js

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// runner update, the CLI's half (runner-update plan, Task 5).

func updateResult() RunnerUpdateResult {
	var tid protocol.TaskID
	tid.Id[0] = 0xab
	var id protocol.RunnerID
	id.Id[0] = 1
	return RunnerUpdateResult{
		Runner:     RunnerKeyUser{ID: id, Hostname: "lab-s2"},
		Tasks:      []protocol.TaskID{tid},
		Updaters:   []RunnerKeyUser{{ID: id, Hostname: "gmk"}},
		Unresolved: []string{"lab-s3"},
	}
}

func TestFormatRunnerUpdate(t *testing.T) {
	res := updateResult()
	for _, tc := range []struct {
		st   protocol.RunnerUpdateStatus
		ok   bool
		want []string
	}{
		{protocol.RunnerUpdateStatus_Started, true, []string{"lab-s2", "gmk", "last_update", "end when", "ab000000"}},
		{protocol.RunnerUpdateStatus_InUse, false, []string{"--force", "ab00"}},
		{protocol.RunnerUpdateStatus_NoUpdater, false, []string{"no connected runner", "lab-s3"}},
		{protocol.RunnerUpdateStatus_AmbiguousUpdater, false, []string{"gmk"}},
		{protocol.RunnerUpdateStatus_AlreadyRunning, false, []string{"already"}},
		{protocol.RunnerUpdateStatus_NotFound, false, []string{"no registered runner"}},
		{protocol.RunnerUpdateStatus_AmbiguousPrefix, false, []string{"more than one"}},
	} {
		got, ok := FormatRunnerUpdate(tc.st, res)
		if ok != tc.ok {
			t.Errorf("%v: ok %v", tc.st, ok)
		}
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%v: %q lacks %q", tc.st, got, w)
			}
		}
	}
}

// started is said before anything ended: the tasks are the ones that will.
func TestFormatRunnerUpdateStartedDoesNotSayEnded(t *testing.T) {
	got, _ := FormatRunnerUpdate(protocol.RunnerUpdateStatus_Started, updateResult())
	if strings.Contains(got, "ended") {
		t.Fatalf("%q says the tasks ended", got)
	}
	none := updateResult()
	none.Tasks = nil
	if got, _ := FormatRunnerUpdate(protocol.RunnerUpdateStatus_Started, none); !strings.Contains(got, "no task runs on its machine") {
		t.Fatalf("%q", got)
	}
}

func TestUpdateOfferNeedsForceOnInUse(t *testing.T) {
	o := UpdateOffer(protocol.RunnerUpdateStatus_InUse, updateResult())
	if !o.NeedsForce || len(o.InTheWay) != 1 {
		t.Fatalf("offer %+v", o)
	}
	if o := UpdateOffer(protocol.RunnerUpdateStatus_Started, updateResult()); o.NeedsForce || !o.OK {
		t.Fatalf("started offer %+v", o)
	}
}

func runnerWithUpdater(host string) protocol.RunnerInfo {
	r := makeRunnerInfo("lab", protocol.RunnerStatus_Idle, 1, []string{"/r"}, 0)
	if host != "" {
		var u protocol.RunnerKeyUser
		u.SetHostname([]byte(host))
		r.SetUpdaterPresent(true)
		r.SetUpdater(u)
	}
	return r
}

func TestListRunnerRowPrintsUpdate(t *testing.T) {
	for _, tc := range []struct{ host, want string }{{"gmk", "update=gmk"}, {"", "update=none"}} {
		lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{runnerWithUpdater(tc.host)}}
		lr.RunnersLen = 1
		var flat, tree strings.Builder
		renderList(lr, listWanted{}, &flat)
		renderListTree(lr, listWanted{}, &tree)
		if !strings.Contains(flat.String(), tc.want) || !strings.Contains(tree.String(), tc.want) {
			t.Errorf("want %q in both renderers:\n%s\n%s", tc.want, flat.String(), tree.String())
		}
	}
}

func TestListJSONCarriesUpdater(t *testing.T) {
	for _, tc := range []struct{ host string }{{"gmk"}, {""}} {
		lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{runnerWithUpdater(tc.host)}}
		lr.RunnersLen = 1
		var out strings.Builder
		renderListJSONGroups(lr, listWanted{}, &out, nil)
		var doc struct {
			Runners []map[string]any `json:"runners"`
		}
		if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
			t.Fatal(err)
		}
		host, ok := doc.Runners[0]["updater_host"]
		if !ok || host != tc.host {
			t.Errorf("updater_host %v (present %v), want %q always present", host, ok, tc.host)
		}
		if _, ok := doc.Runners[0]["updater_id"]; !ok {
			t.Error("updater_id absent")
		}
	}
}

func withLastUpdate(r protocol.RunnerInfo, rec protocol.RunnerUpdateRecord) protocol.RunnerInfo {
	r.SetLastUpdatePresent(true)
	r.SetLastUpdate(rec)
	return r
}

// The last update reads the same on every surface: when it started, the
// command's outcome, whether the machine came back.
func TestRunnerLastUpdateStr(t *testing.T) {
	base := runnerWithUpdater("gmk")
	if s := RunnerLastUpdateStr(base); s != "" {
		t.Fatalf("no record: %q", s)
	}
	back := protocol.RunnerUpdateRecord{Command: protocol.UpdateCommandState_Exited, ExitCode: 0, Returned: protocol.UpdateReturnState_Back}
	back.SetRev([]byte("ac9841d64b0b25ed9730b20b39cd45f18105d678"))
	for _, tc := range []struct {
		rec  protocol.RunnerUpdateRecord
		want string
	}{
		{protocol.RunnerUpdateRecord{Command: protocol.UpdateCommandState_Pending, Returned: protocol.UpdateReturnState_Waiting}, "running, not back yet"},
		{protocol.RunnerUpdateRecord{Command: protocol.UpdateCommandState_Exited, ExitCode: 3, Returned: protocol.UpdateReturnState_Waiting}, "exit 3, not back yet"},
		{back, "exit 0, back on ac9841d6"},
		{protocol.RunnerUpdateRecord{Command: protocol.UpdateCommandState_Exited, Returned: protocol.UpdateReturnState_NotBack}, "exit 0, not back after 30m"},
		{protocol.RunnerUpdateRecord{Command: protocol.UpdateCommandState_NotConfigured}, "not configured on the updater, not back yet"},
	} {
		if s := RunnerLastUpdateStr(withLastUpdate(base, tc.rec)); !strings.HasSuffix(s, tc.want) {
			t.Errorf("%q, want it to end %q", s, tc.want)
		}
	}
	same := back
	same.SetSameBuild(true)
	if s := RunnerLastUpdateStr(withLastUpdate(base, same)); !strings.HasSuffix(s, "(the same build)") {
		t.Errorf("%q", s)
	}
}

func TestListShowsTheLastUpdateWhenThereIsOne(t *testing.T) {
	rec := protocol.RunnerUpdateRecord{Command: protocol.UpdateCommandState_Exited, ExitCode: 3, Returned: protocol.UpdateReturnState_Waiting}
	for _, tc := range []struct {
		r    protocol.RunnerInfo
		want bool
	}{{runnerWithUpdater("gmk"), false}, {withLastUpdate(runnerWithUpdater("gmk"), rec), true}} {
		lr := &protocol.ListResultBody{Runners: []protocol.RunnerInfo{tc.r}}
		lr.RunnersLen = 1
		var flat, js strings.Builder
		renderList(lr, listWanted{}, &flat)
		if got := strings.Contains(flat.String(), `last_update="`) && strings.Contains(flat.String(), "exit 3"); got != tc.want {
			t.Errorf("row %q: last_update shown %v, want %v", flat.String(), got, tc.want)
		}
		renderListJSONGroups(lr, listWanted{}, &js, nil)
		var doc struct {
			Runners []map[string]any `json:"runners"`
		}
		if err := json.Unmarshal([]byte(js.String()), &doc); err != nil {
			t.Fatal(err)
		}
		v, ok := doc.Runners[0]["last_update"]
		if !ok || (v != nil) != tc.want {
			t.Errorf("json last_update %v (present %v), want an object %v and always the key", v, ok, tc.want)
		}
	}
}
