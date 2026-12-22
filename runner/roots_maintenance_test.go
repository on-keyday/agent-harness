package runner

import (
	"reflect"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A roots file's `update` entries are a machine's maintenance operations: an
// entry may name its operation and say it does not restart the runner
// (maintenance-operations spec §4.1). Without either it is `update`,
// restarting, as before.

func TestRootsFileMaintenanceDefaults(t *testing.T) {
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[{"target":"self","argv":["/bin/x"]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	want := []UpdateEntry{{Target: "self", Name: "update", Restarts: true, Argv: []string{osRoots("/bin/x")}}}
	if got := c.MaintenanceEntries(); !reflect.DeepEqual(got, want) {
		t.Fatalf("entries %+v, want %+v", got, want)
	}
}

func TestRootsFileMaintenanceNamedEntry(t *testing.T) {
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[
		{"target":"self","argv":["/bin/up"]},
		{"target":"self","name":"helpers","restarts":false,"argv":["/usr/bin/make","helpers"]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	e := c.MaintenanceEntries()
	if len(e) != 2 || e[1].Name != "helpers" || e[1].Restarts {
		t.Fatalf("entries %+v", e)
	}
	if argv, ok := c.MaintenanceArgv("self", "helpers"); !ok || !reflect.DeepEqual(argv, []string{osRoots("/usr/bin/make"), "helpers"}) {
		t.Fatalf("helpers argv %q %v", argv, ok)
	}
	if argv, ok := c.UpdateArgv("self"); !ok || argv[0] != osRoots("/bin/up") {
		t.Fatalf("UpdateArgv is the update entry's: %q %v", argv, ok)
	}
	// The legacy list carries only the `update` operations.
	if got := c.UpdateTargets(); !reflect.DeepEqual(got, []string{"self"}) {
		t.Fatalf("update targets %q", got)
	}
	if _, ok := c.MaintenanceArgv("self", "nope"); ok {
		t.Fatal("an unnamed operation has an argv")
	}
}

func TestRootsFileSameTargetTwoNames(t *testing.T) {
	if _, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[
		{"target":"a","argv":["/x"]},{"target":"a","name":"b","argv":["/y"]}]}`))); err != nil {
		t.Fatalf("one target, two names: %v", err)
	}
}

func TestRootsFileMaintenanceRefusals(t *testing.T) {
	var many []string
	for i := 0; i < MaxUpdateEntries+1; i++ {
		many = append(many, `{"target":"t`+string(rune('a'+i))+`","argv":["/x"]}`)
	}
	// Each entry as long as the fields allow: the list outgrows one datagram
	// well before 16 such entries.
	var wide []string
	for i := 0; i < 12; i++ {
		wide = append(wide, `{"target":"`+strings.Repeat(string(rune('a'+i)), 64)+`","name":"`+strings.Repeat("n", 32)+`","argv":["/x"]}`)
	}
	for _, tc := range []struct{ name, update, want string }{
		{"duplicate pair", `[{"target":"a","name":"h","argv":["/x"]},{"target":"a","name":"h","argv":["/y"]}]`, "twice"},
		{"duplicate default", `[{"target":"a","argv":["/x"]},{"target":"a","name":"update","argv":["/y"]}]`, "twice"},
		{"upper case name", `[{"target":"a","name":"Helpers","argv":["/x"]}]`, "name"},
		{"digit first", `[{"target":"a","name":"1x","argv":["/x"]}]`, "name"},
		{"long name", `[{"target":"a","name":"` + strings.Repeat("n", 33) + `","argv":["/x"]}]`, "name"},
		{"empty name", `[{"target":"a","name":"","argv":["/x"]}]`, "name"},
		{"too many", `[` + strings.Join(many, ",") + `]`, "16"},
		{"too wide", `[` + strings.Join(wide, ",") + `]`, "bytes"},
	} {
		_, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":` + tc.update + `}`)))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want one naming %q", tc.name, err, tc.want)
		}
	}
}

func TestRootsFileMaintenanceRoundTrip(t *testing.T) {
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[
		{"target":"self","argv":["/bin/x"]},
		{"target":"self","name":"helpers","restarts":false,"argv":["/bin/y"]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	out := string(MarshalRootsConfig(c))
	if strings.Count(out, `"name"`) != 1 || strings.Count(out, `"restarts"`) != 1 || !strings.Contains(out, `"restarts": false`) {
		t.Fatalf("only what differs from the defaults is written:\n%s", out)
	}
	back, err := ParseRootsConfig([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Update, c.Update) {
		t.Fatalf("round trip %+v, want %+v", back.Update, c.Update)
	}
}

func TestValidMaintenanceName(t *testing.T) {
	for _, ok := range []string{"update", "helpers", "sandbox-image", "a", strings.Repeat("a", 32)} {
		if !protocol.ValidMaintenanceName(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "Update", "1a", "-a", "a_b", "a b", strings.Repeat("a", 33)} {
		if protocol.ValidMaintenanceName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
