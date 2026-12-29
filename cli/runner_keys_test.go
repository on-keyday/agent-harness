package cli

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func testKey(b byte) ed25519.PublicKey {
	k := make([]byte, ed25519.PublicKeySize)
	for i := range k {
		k[i] = b
	}
	return k
}

func TestFormatRunnerEnroll(t *testing.T) {
	k := testKey(0xab)
	if got := FormatRunnerEnroll(protocol.RunnerKeyStatus_Ok, k, "gmk", nil, nil); got != "enrolled abababababababab label=gmk binding=unbound serves=operator" {
		t.Errorf("ok: %q", got)
	}
	if got := FormatRunnerEnroll(protocol.RunnerKeyStatus_AlreadyEnrolled, k, "", nil, nil); got != "already enrolled abababababababab" {
		t.Errorf("already: %q", got)
	}
}

// Zero is a measurement: a key nobody uses prints runners=0, and the key count
// is printed even when no key is enrolled.
func TestFormatRunnerKeysNeverElidesZero(t *testing.T) {
	rows := []RunnerKeyRow{
		{Key: testKey(1), Label: "gmk", EnrolledAt: time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC), EnrolledBy: "operator", Serves: []string{"operator", "alice"},
			Runners: []RunnerKeyUser{{ID: protocol.RunnerID{Id: [16]byte{0xaa, 0xbb, 0xcc, 0xdd}}, Hostname: "host1"}}},
		{Key: testKey(2), Label: "", EnrolledAt: time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC), EnrolledBy: "task:00ff"},
	}
	got := FormatRunnerKeys(rows)
	for _, want := range []string{
		"0101010101010101 label=gmk enrolled=2026-10-27T09:00:00Z by=operator binding=unbound serves=operator,alice runners=1",
		"  aabbccdd host1",
		"0202020202020202 label= enrolled=2026-10-27T10:00:00Z by=task:00ff binding=unbound serves=nobody runners=0",
		"keys=2",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if got := FormatRunnerKeys(nil); got != "keys=0\n" {
		t.Errorf("no keys: %q, want keys=0", got)
	}
}

// --json carries the key and every runner id in full, and a key nobody uses
// has runners [] rather than null.
func TestFormatRunnerKeysJSON(t *testing.T) {
	rows := []RunnerKeyRow{
		{Key: testKey(1), Label: "gmk", EnrolledAt: time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC), EnrolledBy: "operator", Serves: []string{"operator", "alice"},
			Runners: []RunnerKeyUser{{ID: protocol.RunnerID{Id: [16]byte{0xaa, 0xbb, 0xcc, 0xdd}}, Hostname: "host1"}}},
		{Key: testKey(2), EnrolledAt: time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC), EnrolledBy: "task:00ff"},
	}
	lines := strings.Split(strings.TrimSuffix(FormatRunnerKeysJSON(rows), "\n"), "\n")
	want := []string{
		`{"key":"` + strings.Repeat("01", 32) + `","label":"gmk","enrolled_at":"2026-10-27T09:00:00Z","enrolled_by":"operator","runners":[{"id":"aabbccdd000000000000000000000000","hostname":"host1"}],"bound_tasks":[],"serves":["operator","alice"]}`,
		`{"key":"` + strings.Repeat("02", 32) + `","label":"","enrolled_at":"2026-10-27T10:00:00Z","enrolled_by":"task:00ff","runners":[],"bound_tasks":[],"serves":[]}`,
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want), strings.Join(lines, "\n"))
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i, lines[i], want[i])
		}
	}
	if got := FormatRunnerKeysJSON(nil); got != "" {
		t.Errorf("no keys: %q, want no lines", got)
	}
}

func TestFormatRunnerUnenroll(t *testing.T) {
	k := testKey(0xcd)
	res := RunnerUnenrollResult{Key: k, Label: "gmk", Runners: []RunnerKeyUser{{ID: protocol.RunnerID{Id: [16]byte{1, 2, 3, 4}}, Hostname: "host1"}}}

	got, ok := FormatRunnerUnenroll(protocol.RunnerKeyStatus_InUse, res)
	if ok || !strings.Contains(got, "refused: 1 runner(s) use cdcdcdcdcdcdcdcd (pass --force to cut them off):") || !strings.Contains(got, "  01020304 host1") {
		t.Errorf("in_use: ok=%v\n%s", ok, got)
	}
	got, ok = FormatRunnerUnenroll(protocol.RunnerKeyStatus_Ok, res)
	undo := "undo: harness-cli runner enroll " + hex.EncodeToString(k) + " --label gmk"
	if !ok || !strings.Contains(got, "unenrolled cdcdcdcdcdcdcdcd label=gmk, closed 1 runner(s)") || !strings.Contains(got, undo) {
		t.Errorf("ok: ok=%v\n%s", ok, got)
	}
	if _, ok := FormatRunnerUnenroll(protocol.RunnerKeyStatus_NotFound, RunnerUnenrollResult{}); ok {
		t.Error("not_found must not read as success")
	}
}

// The undo line is the recovery after a mistaken --force: it must run as
// printed, whatever the label holds.
func TestFormatRunnerUnenrollUndoQuotesTheLabel(t *testing.T) {
	k := testKey(0xcd)
	got, _ := FormatRunnerUnenroll(protocol.RunnerKeyStatus_Ok, RunnerUnenrollResult{Key: k, Label: "build box's"})
	want := "undo: harness-cli runner enroll " + hex.EncodeToString(k) + ` --label 'build box'\''s'`
	if !strings.Contains(got, want) {
		t.Fatalf("undo line not shell-safe:\n%s\nwant %s", got, want)
	}
	got, _ = FormatRunnerUnenroll(protocol.RunnerKeyStatus_Ok, RunnerUnenrollResult{Key: k, Label: "gmk"})
	if !strings.Contains(got, " --label gmk\n") {
		t.Fatalf("a plain label should stay unquoted:\n%s", got)
	}
}
