package webui

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
)

var (
	needsAttr   = regexp.MustCompile(`(?:\sneeds|\bnewNeeds)=(?:"([^"]*)"|\$\{([^\n]*))`)
	needsField  = regexp.MustCompile(`, needs: "([^"]*)"`)
	submitNeeds = regexp.MustCompile(`(?s)function submitNeeds\(.*?\n\}`)
	quoted      = regexp.MustCompile(`"([^"]*)"`)
	comparison  = regexp.MustCompile(`===\s*"[^"]*"`)
)

// A name authority.Refused never answers would leave its button pressable for
// everybody, and nothing would say so.
func TestButtonNeedsNameActsGoKnows(t *testing.T) {
	seen := map[string]bool{}
	check := func(path, name string) {
		seen[name] = true
		if !authority.IsAct(name) {
			t.Errorf("%s: needs %q, which is no act of authority.Refused", path, name)
		}
	}
	err := filepath.WalkDir("static/next", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".js" {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		src := string(b)
		for _, m := range needsAttr.FindAllStringSubmatch(src, -1) {
			if m[1] != "" {
				check(path, m[1])
				continue
			}
			for _, q := range quoted.FindAllStringSubmatch(comparison.ReplaceAllString(expression(m[2]), ""), -1) {
				check(path, q[1])
			}
		}
		for _, m := range needsField.FindAllStringSubmatch(src, -1) {
			check(path, m[1])
		}
		if f := submitNeeds.FindString(src); f != "" {
			for _, q := range quoted.FindAllStringSubmatch(comparison.ReplaceAllString(f, ""), -1) {
				check(path, q[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// One of each way a name is written, so a changed spelling is not read as
	// "no buttons".
	for _, want := range []string{"RunnerKick", "decide resume", "GitQuery", "OidcShow", "ActionPut", "ScheduleCreate"} {
		if !seen[want] {
			t.Errorf("found no button or screen that needs %q (%d names found)", want, len(seen))
		}
	}
}

// expression is s up to the brace that closes the ${ before it.
func expression(s string) string {
	depth := 1
	for i, r := range s {
		depth += strings.Count("{", string(r)) - strings.Count("}", string(r))
		if depth == 0 {
			return s[:i]
		}
	}
	return s
}
