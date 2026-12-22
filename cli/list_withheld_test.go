package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A list the server withheld runners from (runners_withheld, runner-view spec
// D7) says why in every rendering, and an empty list that was not withheld
// keeps saying "(none)".
func TestListSaysRunnersWereWithheld(t *testing.T) {
	for _, withheld := range []bool{false, true} {
		lr := &protocol.ListResultBody{}
		lr.SetRunnersWithheld(withheld)
		want := "(none)"
		if withheld {
			want = "(not shown: needs runner_view)"
		}
		for name, render := range map[string]func(*bytes.Buffer){
			"ls":        func(w *bytes.Buffer) { renderList(lr, listWanted{}, w) },
			"ls --tree": func(w *bytes.Buffer) { renderListTree(lr, listWanted{}, w) },
		} {
			var out bytes.Buffer
			render(&out)
			if !strings.Contains(out.String(), "RUNNERS\n  "+want+"\n") {
				t.Errorf("%s withheld=%v:\n%s\nwant RUNNERS %s", name, withheld, out.String(), want)
			}
		}
		var out bytes.Buffer
		renderListJSON(lr, listWanted{}, &out)
		var doc map[string]any
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if got, ok := doc["runners_withheld"].(bool); !ok || got != withheld {
			t.Errorf("ls --json runners_withheld = %v (%v), want %v", doc["runners_withheld"], ok, withheld)
		}

		o := BuildOverview(OverviewInput{RunnersWithheld: withheld}, time.Now())
		var ov bytes.Buffer
		WriteOverview(&ov, o, time.Now())
		if got := strings.Contains(ov.String(), "hosts: not shown: needs runner_view"); got != withheld {
			t.Errorf("overview withheld=%v:\n%s", withheld, ov.String())
		}
	}
}

// A list limited to the runners the grant names (runners_limited, runner-view
// condition spec V5) says so in every rendering, with rows and without, and
// one that is not does not.
func TestListSaysRunnersAreLimited(t *testing.T) {
	for _, limited := range []bool{false, true} {
		for _, rows := range [][]protocol.RunnerInfo{nil, {{Hostname: []byte("shown-host")}}} {
			lr := &protocol.ListResultBody{}
			lr.SetRunnersLimited(limited)
			lr.SetRunners(rows)
			note := "RUNNERS\n  (" + RunnersLimitedNote + ")\n"
			for name, render := range map[string]func(*bytes.Buffer){
				"ls":        func(w *bytes.Buffer) { renderList(lr, listWanted{}, w) },
				"ls --tree": func(w *bytes.Buffer) { renderListTree(lr, listWanted{}, w) },
			} {
				var out bytes.Buffer
				render(&out)
				if got := strings.Contains(out.String(), note); got != limited {
					t.Errorf("%s limited=%v, %d rows:\n%s", name, limited, len(rows), out.String())
				}
				if len(rows) == 0 && !strings.Contains(out.String(), "  (none)\n") {
					t.Errorf("%s limited=%v: an empty list without (none):\n%s", name, limited, out.String())
				}
			}
			var out bytes.Buffer
			renderListJSON(lr, listWanted{}, &out)
			var doc map[string]any
			if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if got, ok := doc["runners_limited"].(bool); !ok || got != limited || doc["runners_withheld"] != false {
				t.Errorf("ls --json limited=%v: %v, withheld %v", limited, doc["runners_limited"], doc["runners_withheld"])
			}
			var ov bytes.Buffer
			o := BuildOverview(OverviewInput{Runners: rows, RunnersLimited: limited}, time.Now())
			WriteOverview(&ov, o, time.Now())
			if got := strings.Contains(ov.String(), RunnersLimitedNote); got != limited || o.HostsLimited != limited {
				t.Errorf("overview limited=%v:\n%s", limited, ov.String())
			}
		}
	}
}
