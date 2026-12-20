package connauth

import "testing"

// CandidateHostPort is what a runner_admin host_set condition is checked
// against: the host as written and the port a dial would use.

func TestCandidateHostPortLiteral(t *testing.T) {
	for _, tc := range []struct {
		text, host string
		port       uint16
	}{
		{"ws:127.0.0.1:8540-*", "127.0.0.1", 8540},
		{"udp:[::1]:8541-*", "::1", 8541},
	} {
		host, port, literal, err := CandidateHostPort(tc.text)
		if err != nil || host != tc.host || port != tc.port || !literal {
			t.Errorf("%s = %q %d literal=%v %v; want %q %d literal", tc.text, host, port, literal, err, tc.host, tc.port)
		}
	}
}

func TestCandidateHostPortName(t *testing.T) {
	host, port, literal, err := CandidateHostPort("ws:VM1.example.com:8540-*")
	if err != nil || host != "VM1.example.com" || port != 8540 || literal {
		t.Fatalf("= %q %d literal=%v %v", host, port, literal, err)
	}
}

func TestCandidateHostPortURLDefaultPort(t *testing.T) {
	for _, tc := range []struct {
		text, host string
		port       uint16
		literal    bool
	}{
		{"wss://vm1.example.com/h", "vm1.example.com", 443, false},
		{"ws://vm1.example.com/h", "vm1.example.com", 80, false},
		{"wss://vm1.example.com:9443/h", "vm1.example.com", 9443, false},
		{"wss://10.0.0.1/h", "10.0.0.1", 443, true},
	} {
		host, port, literal, err := CandidateHostPort(tc.text)
		if err != nil || host != tc.host || port != tc.port || literal != tc.literal {
			t.Errorf("%s = %q %d literal=%v %v; want %q %d literal=%v", tc.text, host, port, literal, err, tc.host, tc.port, tc.literal)
		}
	}
}

func TestCandidateHostPortRefusesGarbage(t *testing.T) {
	for _, bad := range []string{"", "ws:nohost", "wss://"} {
		if _, _, _, err := CandidateHostPort(bad); err == nil {
			t.Errorf("CandidateHostPort(%q) accepted", bad)
		}
	}
}
