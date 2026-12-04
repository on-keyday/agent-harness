package cli

import "strings"

// ShellQuoteArgs joins args into one line that a POSIX-shell-style splitter
// (github.com/google/shlex, which the TUI's command line and its args fields
// use) turns back into the same args. An arg made only of characters no
// splitter treats specially is left bare; any other is single-quoted, an
// embedded ' written as '"'"'. An empty arg becomes two single quotes.
func ShellQuoteArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = shellQuote(a)
	}
	return strings.Join(out, " ")
}

func shellQuote(a string) string {
	if a == "" {
		return "''"
	}
	bare := true
	for _, r := range a {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_=+:,./@%", r)) {
			bare = false
			break
		}
	}
	if bare {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'"'"'`) + "'"
}
