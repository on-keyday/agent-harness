package main

import (
	"strings"
	"testing"
)

func TestParseHostHTTP(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"8090", "8090"},
		{"9000,8090/v1/", "8090/v1/,9000"},
		{"8090/v1/,8090/health,8090/v1/", "8090/health,8090/v1/"},
		{"65535,1", "1,65535"},
		{"", ""},
		{"  ", ""},
	} {
		ps, err := parseHostHTTP(c.in)
		if err != nil {
			t.Errorf("parseHostHTTP(%q): %v", c.in, err)
			continue
		}
		if got := formatHostHTTP(ps); got != c.want {
			t.Errorf("parseHostHTTP(%q) formats as %q, want %q", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"0", "65536", "080", "x", "8090/", "8090/v1/../x", "8090/./v1",
		"8090//v1", "8090/v1%2f", "8090/v 1", "8090,", ",8090", "8090,8090/v1/", "8090/v1/,8090", "18080x", "-1"} {
		_, err := parseHostHTTP(bad)
		if err == nil {
			t.Errorf("parseHostHTTP(%q) accepted", bad)
			continue
		}
		named := strings.Contains(err.Error(), "empty entry")
		for _, e := range strings.Split(bad, ",") {
			if e = strings.TrimSpace(e); e != "" && strings.Contains(err.Error(), `"`+e+`"`) {
				named = true
			}
		}
		if !named {
			t.Errorf("parseHostHTTP(%q) = %v, want the error to name an entry", bad, err)
		}
	}
}

func TestParseHostHTTPTrimsSpaces(t *testing.T) {
	ps, err := parseHostHTTP(" 8090 , 9000/v1/ ")
	if err != nil {
		t.Fatal(err)
	}
	if got := formatHostHTTP(ps); got != "8090,9000/v1/" {
		t.Errorf("got %q", got)
	}
}

func TestHostHTTPSocket(t *testing.T) {
	if got := hostHTTPSocket(hostHTTPSocketDir, 8090); got != "/run/harness-host-http/8090.sock" {
		t.Errorf("got %q", got)
	}
}
