package runner

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Kiro hook file is the harness's alone: written whole, in the shape
// kiro-cli 3.8.0 loads from .kiro/hooks/*.json, and the same bytes on a
// repeat. A retired entry is gone after a rewrite because nothing is merged.
func TestWriteAgentSettings_KiroHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".kiro", "hooks", "harness.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version":"v1","hooks":[{"name":"old","trigger":"Stop","action":{"type":"command","command":"harness-cli retired"}}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// A user's own hook set beside it is not touched.
	userPath := filepath.Join(dir, ".kiro", "hooks", "lint.json")
	userBody := []byte(`{"version":"v1","hooks":[]}`)
	if err := os.WriteFile(userPath, userBody, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := WriteAgentSettings(dir); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteAgentSettings(dir); err != nil {
		t.Fatal(err)
	}
	if second, _ := os.ReadFile(path); !bytes.Equal(first, second) {
		t.Fatal("a repeat write changed the kiro hook file")
	}
	if got, _ := os.ReadFile(userPath); !bytes.Equal(got, userBody) {
		t.Errorf("the user's hook file changed: %s", got)
	}

	var f struct {
		Version string `json:"version"`
		Hooks   []struct {
			Name    string `json:"name"`
			Trigger string `json:"trigger"`
			Action  struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"action"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(first, &f); err != nil {
		t.Fatal(err)
	}
	if f.Version != "v1" || len(f.Hooks) != len(kiroHookEntries) {
		t.Fatalf("version %q, %d hooks; want v1, %d", f.Version, len(f.Hooks), len(kiroHookEntries))
	}
	names := map[string]bool{}
	inbox := 0
	for i, h := range f.Hooks {
		if names[h.Name] {
			t.Errorf("duplicate hook name %q", h.Name)
		}
		names[h.Name] = true
		if h.Trigger != kiroHookEntries[i].Event || h.Action.Type != "command" || h.Action.Command != kiroHookEntries[i].Command {
			t.Errorf("hook %d = %+v, want %+v", i, h, kiroHookEntries[i])
		}
		if strings.Contains(h.Action.Command, "retired") {
			t.Errorf("retired entry survived: %q", h.Action.Command)
		}
		// Only the inbox hook may print: kiro splices hook stdout into the
		// prompt, and a SessionStart hook's stdout replaced a headless answer.
		switch {
		case strings.HasPrefix(h.Action.Command, "harness-cli agent inbox "):
			inbox++
			if h.Trigger != "UserPromptSubmit" || !strings.HasSuffix(h.Action.Command, " --hook kiro") {
				t.Errorf("inbox hook %+v: want UserPromptSubmit with --hook kiro", h)
			}
		case strings.HasPrefix(h.Action.Command, "harness-cli lifecycle --hook kiro "):
		default:
			t.Errorf("hook %q is neither the inbox nor a kiro lifecycle report", h.Action.Command)
		}
	}
	if inbox != 1 {
		t.Errorf("%d inbox hooks, want 1", inbox)
	}
}

// The Kiro custom agent the kiro presets select: the harness-cli allow rule
// and the skill resources a custom agent does not inherit, written whole.
func TestWriteAgentSettings_KiroAgent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".kiro", "agents", "harness.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// A repo's own agent of that name is replaced, not merged.
	if err := os.WriteFile(path, []byte(`{"name":"harness","tools":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteAgentSettings(dir); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(path)
	if err := WriteAgentSettings(dir); err != nil {
		t.Fatal(err)
	}
	if second, _ := os.ReadFile(path); !bytes.Equal(first, second) {
		t.Fatal("a repeat write changed the kiro agent file")
	}
	var a struct {
		Name        string   `json:"name"`
		Tools       []string `json:"tools"`
		Resources   []string `json:"resources"`
		Permissions struct {
			Rules []struct {
				Capability string   `json:"capability"`
				Match      []string `json:"match"`
				Effect     string   `json:"effect"`
			} `json:"rules"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(first, &a); err != nil {
		t.Fatal(err)
	}
	if a.Name != kiroAgentName || strings.Join(a.Tools, ",") != "*" {
		t.Errorf("name %q tools %v", a.Name, a.Tools)
	}
	if r := a.Permissions.Rules; len(r) != 1 || r[0].Capability != "shell" || strings.Join(r[0].Match, ",") != "harness-cli *" || r[0].Effect != "allow" {
		t.Errorf("rules %+v, want the one harness-cli allow rule", r)
	}
	if !strings.Contains(strings.Join(a.Resources, " "), "skill://.agents/skills/*/SKILL.md") {
		t.Errorf("resources %v lack the injected skills' directory", a.Resources)
	}
}
