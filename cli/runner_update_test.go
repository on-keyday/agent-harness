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
		{protocol.RunnerUpdateStatus_Started, true, []string{"lab-s2", "gmk", "notification", "end when", "ab000000"}},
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
