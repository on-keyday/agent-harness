package cli

import (
	"reflect"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func runnerBuilt(host, rev string, dirty bool) protocol.RunnerInfo {
	r := protocol.RunnerInfo{}
	r.SetHostname([]byte(host))
	var b protocol.RunnerBuild
	b.SetRevision([]byte(rev))
	b.SetDirty(dirty)
	r.SetBuildReported(true)
	r.SetBuild(b)
	return r
}

const (
	revNew = "3d35416e56599418e518ea05e3a7f957dde7420d"
	revOld = "724502adab5c0000000000000000000000000000"
)

// A runner's build against the server's: the server is taken as the newest,
// so "differs" is what an operator looks for. A build either side did not
// report (or was not stamped with) cannot be compared.
func TestRunnerBuildVsServer(t *testing.T) {
	lr := serverBuildList(revNew, false)
	for _, tc := range []struct {
		r    protocol.RunnerInfo
		want string
	}{
		{runnerBuilt("a", revNew, false), BuildSameAsServer},
		{runnerBuilt("b", revOld, false), BuildDiffersFromServer},
		{runnerBuilt("c", revNew, true), BuildDiffersFromServer}, // a dirty tree is not that commit
		{runnerBuilt("d", "", false), BuildUncomparable},
		{protocol.RunnerInfo{}, BuildUncomparable},
	} {
		if got := RunnerBuildVsServer(tc.r, lr); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.r.Hostname, got, tc.want)
		}
	}
	if got := RunnerBuildVsServer(runnerBuilt("a", revNew, false), &protocol.ListResultBody{}); got != BuildUncomparable {
		t.Errorf("a server that did not report its build: %q", got)
	}
}

// The builds in use, one group per build: the server's first, then by how
// many machines run it; the uncomparable together at the end.
func TestBuildGroups(t *testing.T) {
	lr := serverBuildList(revNew, false)
	lr.Runners = []protocol.RunnerInfo{runnerBuilt("host-c", revOld, false), runnerBuilt("host-b", revNew, false),
		runnerBuilt("host-d", revOld, false), runnerBuilt("host-e", revNew, false), {Hostname: []byte("old")}}
	lr.RunnersLen = uint16(len(lr.Runners))
	want := []BuildGroup{
		{Rev: "3d35416e", Server: true, Members: []string{"server", "host-b", "host-e"}},
		{Rev: "724502ad", Members: []string{"host-c", "host-d"}},
		{Rev: "unreported", Uncomparable: true, Members: []string{"old"}},
	}
	if got := BuildGroups(lr); !reflect.DeepEqual(got, want) {
		t.Errorf("groups\n %+v\nwant\n %+v", got, want)
	}
	if got := BuildGroups(&protocol.ListResultBody{}); len(got) != 0 {
		t.Errorf("an empty listing: %+v", got)
	}
}
