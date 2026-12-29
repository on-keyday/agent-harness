package webui

import (
	"os"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A role without a rule is drawn in SVG's default fill, a black disc, as a
// user's connection was.
func TestEveryConnectionRoleHasAColour(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	sheets := map[string]string{"static/style.css": read("static/style.css"), "static/next/data/data.css": read("static/next/data/data.css")}
	graph := read("static/graph.js")
	n := 0
	for r := protocol.ConnRole(0); !strings.HasPrefix(r.String(), "ConnRole("); r++ {
		if r == protocol.ConnRole_Server {
			continue // the peer of a runner's own connection; no row of the server's has it
		}
		n++
		w := r.Word()
		if r == protocol.ConnRole_Unspecified {
			w = "unspecified"
		}
		for p, css := range sheets {
			for _, sel := range []string{".ct-conn-node.role-", ".ct-legend-dot.role-", ".conn-role-badge.role-"} {
				if !strings.Contains(css, sel+w+" ") {
					t.Errorf("%s: no rule for %s%s", p, sel, w)
				}
			}
		}
		if !strings.Contains(graph, `["role-`+w+`", `) {
			t.Errorf("graph.js: the legend lacks role-%s", w)
		}
	}
	if n < 7 {
		t.Fatalf("only %d roles seen", n)
	}
}
