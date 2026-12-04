package main

import (
	"flag"
	"strings"
	"testing"
)

// Bodies-streamed spec B10: --max-tasks is refused above 8192
// (protocol.MaxRunnerTasks), as the roots file's max_tasks is.
func TestMaxTasksFlagBound(t *testing.T) {
	for _, tc := range []struct {
		n    string
		fail bool
	}{{"8192", false}, {"8193", true}} {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		cfg := newMainConfig()
		cfg.bindFlags(fs)
		if err := fs.Parse([]string{"--server-cid", "ws:127.0.0.1:8539-*", "--roots", "/tmp", "--max-tasks", tc.n}); err != nil {
			t.Fatalf("parse: %v", err)
		}
		err := cfg.validate()
		if tc.fail && (err == nil || !strings.Contains(err.Error(), "8192")) {
			t.Errorf("--max-tasks %s: %v, want an error naming 8192", tc.n, err)
		}
		if !tc.fail && err != nil {
			t.Errorf("--max-tasks %s: %v", tc.n, err)
		}
	}
}
