package wsconfig

import (
	"strings"
	"testing"
)

const twoTasks = `# kept comment

[workspace dev]
server-cid  = ws:example.invalid:8539-*
server-rev  = 7

[workspace dev task 3f2a9c00000000000000000000000001]
resume   = continue
runner   = assigned
forward  = -L 3000

[workspace dev task 3f2a9c00000000000000000000000002]
resume   = no
runner   = any

[workspace other]
repo        = /r
`

func TestServerRevRoundTrips(t *testing.T) {
	f, err := Parse(strings.NewReader(twoTasks))
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := f.Workspace("dev")
	if ws.ServerRev != 7 {
		t.Fatalf("ServerRev = %d", ws.ServerRev)
	}
	if !strings.Contains(string(Block(ws)), "server-rev  = 7\n") {
		t.Errorf("block:\n%s", Block(ws))
	}
	for _, bad := range []string{"0", "-1", "x"} {
		if _, err := Parse(strings.NewReader("[workspace w]\nserver-rev = " + bad + "\n")); err == nil {
			t.Errorf("server-rev = %s parsed", bad)
		}
	}
}

func TestRenameRewritesEveryHeaderAndDropsServerRev(t *testing.T) {
	f, _ := Parse(strings.NewReader(twoTasks))
	if err := f.Rename("dev", "laptop"); err != nil {
		t.Fatal(err)
	}
	got := string(f.Render())
	if strings.Contains(got, "workspace dev") || strings.Count(got, "[workspace laptop") != 3 {
		t.Errorf("rendered:\n%s", got)
	}
	if strings.Contains(got, "server-rev") {
		t.Errorf("rename kept server-rev:\n%s", got)
	}
	if !strings.HasPrefix(got, "# kept comment\n") || !strings.Contains(got, "[workspace other]\nrepo        = /r\n") {
		t.Errorf("lines outside the span changed:\n%s", got)
	}
	// The renamed file parses back with the tasks under the new name.
	back, err := Parse(strings.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	if ws, ok := back.Workspace("laptop"); !ok || len(ws.Tasks) != 2 {
		t.Errorf("laptop after reparse: %+v %v", ws, ok)
	}
	if err := f.Rename("laptop", "other"); err == nil {
		t.Error("rename onto an existing name succeeded")
	}
	if err := f.Rename("nope", "x"); err == nil {
		t.Error("rename of a missing workspace succeeded")
	}
	if err := f.Rename("laptop", "a b"); err == nil {
		t.Error("rename to a name with a space succeeded")
	}
}

func TestParseStored(t *testing.T) {
	f, _ := Parse(strings.NewReader(twoTasks))
	dev, _ := f.Workspace("dev")
	clean := *dev
	clean.ServerRev = 0
	text := string(Block(&clean))
	if ws, err := ParseStored("dev", text); err != nil || len(ws.Tasks) != 2 {
		t.Fatalf("clean text: %v %+v", err, ws)
	}
	for name, tc := range map[string]struct{ name, text string }{
		"name mismatch":  {"other", text},
		"two workspaces": {"dev", twoTasks},
		"server-rev":     {"dev", string(Block(dev))},
		"bad key":        {"dev", "[workspace dev]\nbogus = 1\n"},
		"too long":       {"dev", "[workspace dev]\n" + strings.Repeat("# x\n", TextMax/4)},
		"empty":          {"dev", ""},
	} {
		if _, err := ParseStored(tc.name, tc.text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateName(t *testing.T) {
	for _, ok := range []string{"dev", "phone-2", "a.b_c"} {
		if err := ValidateName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "a b", "a]", "[a", "a\tb", strings.Repeat("x", NameMax+1)} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
