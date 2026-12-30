package tui

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A runner that refuses a route is marked where runners are listed, and the
// file picker takes a route it does not refuse.
func TestRunnerThatRefusesARoute(t *testing.T) {
	for _, tc := range []struct {
		p     protocol.DataRoutePolicy
		mark  string
		route protocol.DataPlaneRoute
	}{
		{protocol.DataRoutesAny, "", protocol.DataPlaneRoute_Splice},
		{protocol.DataRoutesNoDirect, "[no-direct] ", protocol.DataPlaneRoute_Splice},
		{protocol.DataRoutesNoSplice, "[no-splice] ", protocol.DataPlaneRoute_Forwarded},
	} {
		r := rootsRunnerInfo(true, true)
		r.SetRefuseDirect(tc.p.RefuseDirect)
		r.SetRefuseSplice(tc.p.RefuseSplice)
		if got := runnerRefusedRoutes(r); got != tc.mark {
			t.Errorf("%v: mark %q", tc.p, got)
		}
		if d := formatRunnerDetail(r, nil); !strings.Contains(d, tc.p.String()) || !strings.Contains(d, "terminals, exec and git") {
			t.Errorf("%v: detail\n%s", tc.p, d)
		}
		a := New(Config{})
		a.runners.rowRunners = []protocol.RunnerInfo{r}
		task := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{7}}, AssignedTo: r.Id}
		a.tasks.SetRows([]protocol.TaskInfo{task}, a.runners.rowRunners)
		if got := a.widgetFileRoute(FormatTaskID(task.Id)); got != tc.route {
			t.Errorf("%v: the picker takes %v, want %v", tc.p, got, tc.route)
		}
	}
}
