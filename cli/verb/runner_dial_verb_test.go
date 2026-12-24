package verb

import (
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestRunnerDialAddNeedsKey(t *testing.T) {
	if _, err := ParseCmdRunnerDialAdd(CLI, []string{"ws:127.0.0.1:8540-*"}, nil); err == nil || !strings.Contains(err.Error(), "--key") {
		t.Fatalf("no --key: %v, want an error naming --key", err)
	}
	a, err := ParseCmdRunnerDialAdd(CLI, []string{"ws:a.example:8540-*,udp:a.example:8541-*", "--key", "3f9c01ab", "--label", "aws"}, nil)
	if err != nil || a.Candidates != "ws:a.example:8540-*,udp:a.example:8541-*" || a.Key != "3f9c01ab" || a.Label != "aws" {
		t.Fatalf("parsed %+v %v", a, err)
	}
}

func TestRunnerKickParses(t *testing.T) {
	a, err := ParseCmdRunnerKick(CLI, []string{"83e97d9c", "--force"}, nil)
	if err != nil || a.RunnerID != "83e97d9c" || !a.Force {
		t.Fatalf("parsed %+v %v", a, err)
	}
}

func TestCapDescriptionNamesDialAndKick(t *testing.T) {
	admin := CapDescription(protocol.Capability_RunnerAdmin)
	for _, v := range []string{"runner dial add", "runner dial ls", "runner dial rm"} {
		if !strings.Contains(admin, v) {
			t.Errorf("runner_admin description %q does not name %q", admin, v)
		}
	}
	if enroll := CapDescription(protocol.Capability_RunnerEnroll); !strings.Contains(enroll, "runner kick") || !strings.Contains(enroll, "runner drain") {
		t.Errorf("runner_enroll description %q does not name runner kick and runner drain", enroll)
	} else if strings.Contains(enroll, "runner update,") {
		t.Errorf("runner_enroll description %q still offers the maintenance verbs", enroll)
	}
	maint := CapDescription(protocol.Capability_RunnerMaint)
	for _, v := range []string{"runner maint", "runner update"} {
		if !strings.Contains(maint, v) {
			t.Errorf("runner_maint description %q does not name %q", maint, v)
		}
	}
}

// --via-record is one declaration: the same flag parses on the CLI, the TUI command line and
// the WebUI command input, and a record without it parses as before (no relay).
func TestRunnerDialAddTakesViaRecordOnEverySurface(t *testing.T) {
	for _, sf := range []Surface{CLI, TUI, WebUI} {
		a, err := ParseCmdRunnerDialAdd(sf, []string{"ws:192.0.2.5:7541-*", "--key", "3f9c01ab", "--via-record", "0000000a"}, nil)
		if err != nil || a.ViaRecord != "0000000a" || a.Candidates != "ws:192.0.2.5:7541-*" {
			t.Errorf("%v: parsed %+v %v", sf, a, err)
		}
		if a, err := ParseCmdRunnerDialAdd(sf, []string{"ws:192.0.2.5:7541-*", "--key", "3f9c01ab"}, nil); err != nil || a.ViaRecord != "" {
			t.Errorf("%v without it: %+v %v", sf, a, err)
		}
	}
}
