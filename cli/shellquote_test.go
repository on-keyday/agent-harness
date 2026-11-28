package cli

import (
	"reflect"
	"testing"

	"github.com/google/shlex"
)

// Whatever ShellQuoteArgs writes, the splitter the TUI parses with must give
// back the same args: the line is prefilled for the operator to edit and send.
func TestShellQuoteArgsRoundTripsThroughShlex(t *testing.T) {
	cases := [][]string{
		{"--toolchain=go", "--history-window"},
		{"--add-dir", "C:/Program Files/x"},
		{"it's", `back\slash`, `"dq"`, "tab\there", "$HOME", "a;b", "*"},
		{""},
	}
	for _, args := range cases {
		line := ShellQuoteArgs(args)
		got, err := shlex.Split(line)
		if err != nil {
			t.Fatalf("shlex.Split(%q): %v", line, err)
		}
		if !reflect.DeepEqual(got, args) {
			t.Errorf("ShellQuoteArgs(%q) = %q, split back to %q", args, line, got)
		}
	}
	if got := ShellQuoteArgs([]string{"--toolchain=go"}); got != "--toolchain=go" {
		t.Errorf("a plain arg was quoted: %q", got)
	}
}
