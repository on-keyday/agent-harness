package connauth

import "testing"

// A dial record that reaches its runner through a relay takes literal addresses only:
// the relay path refuses a named or URL address, and a host name would be resolved on the
// server, not by the relay that dials it
// (docs/superpowers/specs/2026-12-17-dial-record-via-record-design.md).
func TestIsLiteralCandidate(t *testing.T) {
	for text, want := range map[string]bool{
		"ws:192.0.2.5:7541-*":        true,
		"udp:192.0.2.5:9000-*":       true,
		"ws:192.0.2.5:7541-1234":     true, // the id is a number, or * for a random one
		"ws:runner.example:7541-*":   false,
		"wss://agent.example.com/ws": false,
		"ws://192.0.2.5:7541/path":   false,
		"192.0.2.5:7541":             false,
		"":                           false,
		"garbage":                    false,
	} {
		if got := IsLiteralCandidate(text); got != want {
			t.Errorf("IsLiteralCandidate(%q) = %v, want %v", text, got, want)
		}
	}
}
