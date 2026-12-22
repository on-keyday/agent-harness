package runner

import (
	"reflect"
	"strings"
	"testing"
)

// A roots file's `update` entries name, per target, the command this runner
// runs when the operator updates that target (runner-update spec §4).

func TestRootsFileUpdateEntriesParse(t *testing.T) {
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[
		{"target":"self","argv":["/bin/x","a"]},
		{"target":"lab-s2","argv":["/bin/y"]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.UpdateTargets(); !reflect.DeepEqual(got, []string{"self", "lab-s2"}) {
		t.Fatalf("targets %q", got)
	}
	argv, ok := c.UpdateArgv("lab-s2")
	if !ok || !reflect.DeepEqual(argv, []string{osRoots("/bin/y")}) {
		t.Fatalf("argv %q %v", argv, ok)
	}
	if _, ok := c.UpdateArgv("g1"); ok {
		t.Fatal("a target the file does not name has an argv")
	}
}

func TestRootsFileUpdateRefusals(t *testing.T) {
	long := strings.Repeat("a", MaxUpdateTargetLen+1)
	var nine []string
	for i := 0; i < MaxUpdateEntries+1; i++ {
		nine = append(nine, `{"target":"t`+string(rune('a'+i))+`","argv":["/x"]}`)
	}
	for _, tc := range []struct{ name, update, want string }{
		{"empty argv", `[{"target":"self","argv":[]}]`, "argv"},
		{"relative argv0", `[{"target":"self","argv":["x"]}]`, "absolute"},
		{"duplicate target", `[{"target":"a","argv":["/x"]},{"target":"a","argv":["/y"]}]`, "twice"},
		{"empty target", `[{"target":"","argv":["/x"]}]`, "target"},
		{"long target", `[{"target":"` + long + `","argv":["/x"]}]`, "64"},
		{"too many", `[` + strings.Join(nine, ",") + `]`, "16"},
		{"control character", `[{"target":"a\u0007b","argv":["/x"]}]`, "control"},
	} {
		_, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":` + tc.update + `}`)))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want one naming %q", tc.name, err, tc.want)
		}
	}
	// The control: a valid entry is accepted.
	if _, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[{"target":"self","argv":["/x"]}]}`))); err != nil {
		t.Fatalf("a valid entry: %v", err)
	}
}

func TestRootsFileWithoutUpdateStillParses(t *testing.T) {
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"max_tasks":2}`)))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Update) != 0 || len(c.UpdateTargets()) != 0 {
		t.Fatalf("update %+v from a file without the key", c.Update)
	}
}

func TestRootsFileUpdateRoundTrips(t *testing.T) {
	c, err := ParseRootsConfig([]byte(osRoots(`{"roots":[{"path":"/r"}],"update":[{"target":"self","argv":["/bin/x","a b"]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseRootsConfig(MarshalRootsConfig(c))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Update, c.Update) {
		t.Fatalf("round trip %+v, want %+v", back.Update, c.Update)
	}
	if strings.Contains(string(MarshalRootsConfig(RootsConfig{Roots: c.Roots})), "update") {
		t.Fatal("a config without entries writes the key")
	}
}
