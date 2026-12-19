package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func serverBuildList(rev string, dirty bool) *protocol.ListResultBody {
	lr := &protocol.ListResultBody{}
	var b protocol.RunnerBuild
	b.SetRevision([]byte(rev))
	b.SetDirty(dirty)
	lr.SetServerBuildPresent(true)
	lr.SetServerBuild(b)
	return lr
}

// The server line carries rev= in the runner rows' form, never elided: a
// server too old to send its build says unreported, one built without VCS
// stamping unstamped.
func TestListServerLinePrintsRev(t *testing.T) {
	for _, tc := range []struct {
		lr   *protocol.ListResultBody
		want string
	}{
		{serverBuildList("0123456789abcdef0123", false), "  server  rev=0123456789ab"},
		{serverBuildList("0123456789abcdef0123", true), "  server  rev=0123456789ab+dirty"},
		{serverBuildList("", false), "  server  rev=unstamped"},
	} {
		var out strings.Builder
		renderList(tc.lr, listWanted{}, &out)
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("want %q in:\n%s", tc.want, out.String())
		}
	}
	// An older server listing its maintenance but not its build.
	lr := &protocol.ListResultBody{}
	lr.SetServerMaintenancePresent(true)
	lr.SetServerMaintenance(protocol.MaintenanceInfo{})
	var out strings.Builder
	renderList(lr, listWanted{}, &out)
	if !strings.Contains(out.String(), "  server  rev=unreported") {
		t.Errorf("an older server:\n%s", out.String())
	}
	// No server facts at all (no runner_view): no server line.
	out.Reset()
	renderList(&protocol.ListResultBody{}, listWanted{}, &out)
	if strings.Contains(out.String(), "  server") {
		t.Errorf("a listing without the server's facts printed a server line:\n%s", out.String())
	}
}

func TestListJSONServerBuild(t *testing.T) {
	var out strings.Builder
	renderListJSON(serverBuildList("0123456789abcdef", true), listWanted{}, &out)
	var doc struct {
		ServerBuild *struct {
			Revision string `json:"revision"`
			Dirty    bool   `json:"dirty"`
		} `json:"server_build"`
	}
	if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ServerBuild == nil || doc.ServerBuild.Revision != "0123456789abcdef" || !doc.ServerBuild.Dirty {
		t.Fatalf("server_build: %+v\n%s", doc.ServerBuild, out.String())
	}
	out.Reset()
	renderListJSON(&protocol.ListResultBody{}, listWanted{}, &out)
	if !strings.Contains(out.String(), `"server_build":null`) {
		t.Fatalf("absent server_build is not null:\n%s", out.String())
	}
}

func TestServerRevisionDetail(t *testing.T) {
	if got := ServerRevisionDetail(serverBuildList("0123456789abcdef", true)); got != "0123456789abcdef DIRTY (the revision does not describe this binary)" {
		t.Errorf("dirty: %q", got)
	}
	if got := ServerRevisionDetail(&protocol.ListResultBody{}); !strings.HasPrefix(got, "unreported") {
		t.Errorf("absent: %q", got)
	}
}
