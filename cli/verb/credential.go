package verb

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// credentialMaxTTLDays is the server's bound on a credential's lifetime
// (server.CredentialMaxTTL, spec D7), restated only to word the refusal of a
// ttl that cannot be a lifetime at all. The server alone decides whether a
// well-formed ttl is too long: `91d` parses here and is refused there.
const credentialMaxTTLDays = 90

// ParseCredentialTTL reads --ttl: a Go duration, or the same with a `d` suffix
// for days (`30d`, `1d12h`, `0.5d`). A credential always expires, so zero and
// negative are refused here with the bound named; whether the value exceeds
// the server's bound is the server's answer.
//
// Two values that parse are still refused here, each with its own words,
// because they would reach the server as something else: under 1ms (the wire
// carries whole milliseconds, so it would arrive as 0, "an expiry is
// required"), and more days than a time.Duration holds (about 106751; the
// conversion would wrap to a negative or garbage duration).
func ParseCredentialTTL(s string) (time.Duration, error) {
	return parseTTL(s, fmt.Sprintf("a credential expires: a positive duration of at most %dd, such as 30d, 12h or 1d12h", credentialMaxTTLDays))
}

// ParseUserTTL reads the --ttl of the user verbs, by ParseCredentialTTL's
// rules. The server holds the bound.
func ParseUserTTL(s string) (time.Duration, error) {
	return parseTTL(s, "a positive duration, such as 30d, 12h or 1d12h")
}

func parseTTL(s, want string) (time.Duration, error) {
	bad := func(why string) (time.Duration, error) {
		return 0, fmt.Errorf("--ttl %q: %s (%s)", s, why, want)
	}
	if strings.TrimSpace(s) != s || s == "" {
		return bad("not a duration")
	}
	d, err := parseDaysDuration(s)
	switch {
	case errors.Is(err, errDurationTooLong) && strings.HasPrefix(s, "-"):
		return bad("must be positive")
	case errors.Is(err, errDurationTooLong):
		return bad("too long")
	case err != nil:
		return bad("not a duration")
	}
	if d <= 0 {
		return bad("must be positive")
	}
	if d < time.Millisecond {
		return bad("shorter than 1ms, the smallest expiry there is")
	}
	return d, nil
}

// errDurationTooLong is a day count, or a day count plus a remainder, past
// what a time.Duration holds.
var errDurationTooLong = errors.New("longer than a time.Duration holds")

// parseDaysDuration is time.ParseDuration with `d` (24h) added as a unit.
// Days are split off the front: Go's own units are exact, and a day here is
// 24 hours with no calendar meaning.
func parseDaysDuration(s string) (time.Duration, error) {
	neg := strings.HasPrefix(s, "-")
	body := strings.TrimLeft(s, "+-")
	i := strings.IndexByte(body, 'd')
	if i < 0 {
		return time.ParseDuration(s)
	}
	num := body[:i]
	if num == "" || strings.ContainsAny(num, "eE+-") {
		return 0, fmt.Errorf("bad days")
	}
	days, err := strconv.ParseFloat(num, 64)
	if err != nil || days != days || math.IsInf(days, 0) {
		return 0, fmt.Errorf("bad days")
	}
	// Checked in float64 before the conversion, which is undefined past the
	// int64 range (amd64 yields math.MinInt64). float64(MaxInt64) is 2^63,
	// so anything below it converts.
	nanos := days * float64(24*time.Hour)
	if nanos >= float64(math.MaxInt64) {
		return 0, errDurationTooLong
	}
	d := time.Duration(nanos)
	if rest := body[i+1:]; rest != "" {
		r, err := time.ParseDuration(rest)
		if err != nil || r < 0 || strings.HasPrefix(rest, "-") || strings.HasPrefix(rest, "+") {
			return 0, fmt.Errorf("bad remainder")
		}
		if d > math.MaxInt64-r {
			return 0, errDurationTooLong
		}
		d += r
	}
	if neg {
		d = -d
	}
	return d, nil
}

// credentialAuthorityNames are the spawn grammar's authority flags, taken
// from spawnFlags as the same rows (never copies): a credential's caps and
// scope are written with the words `session new` uses.
var credentialAuthorityNames = []string{"caps", "scope", "scope-for", "grant-condition", "delegate-caps", "delegate-scope", "spawn-depth", "max-descendants"}

func credentialAuthorityFlags() []Flag {
	var out []Flag
	all := spawnFlags(spawnSessionNew)
	for _, n := range credentialAuthorityNames {
		for _, f := range all {
			if f.Name == n {
				out = append(out, f)
			}
		}
	}
	return out
}

// credentialIssueFlags are `credential new` / `credential rekey`'s flags:
// the expiry, where the seed goes (or the public key to register), and the
// authority.
func credentialIssueFlags(isNew bool) []Flag {
	own := []Flag{
		{Name: "ttl", Type: FlagString, Default: "", Field: "TTL", Required: true,
			Help: "how long the credential lives, from now on the server's clock: a Go duration or days (`30d`); required, at most 90d"},
	}
	if isNew {
		own = append(own, Flag{Name: "name", Type: FlagString, Default: "", Field: "Name",
			Help: "a label shown in `credential ls` and `ls` (at most 64 bytes)"})
	}
	own = append(own,
		Flag{Name: "out", Type: FlagString, Default: "", Field: "Out",
			CmdlineSurfaces: CLI | TUI,
			SurfaceReason:   "a browser writes no file to a path it names; the WebUI offers the generated secret as a download from its Credentials dialog",
			Help:            "generate the key pair here and write the secret to this file (mode 0600; an existing file is never overwritten) instead of printing it"},
		Flag{Name: "pubkey", Type: FlagString, Default: "", Field: "Pubkey",
			Help: "register this Ed25519 public key (64 hex, from `credential keygen` on the host that will use it) instead of generating one; no secret is produced"},
	)
	return append(own, credentialAuthorityFlags()...)
}

func credentialIssueValidate(verbName string) func(Bound) error {
	return func(b Bound) error {
		if _, err := ParseCredentialTTL(b.Str("ttl")); err != nil {
			return fmt.Errorf("%s: %w", verbName, err)
		}
		if pk := b.Str("pubkey"); pk != "" {
			if raw, err := hex.DecodeString(pk); err != nil || len(raw) != 32 {
				return fmt.Errorf("%s: --pubkey: want 64 hex characters (an Ed25519 public key; `credential keygen` prints one)", verbName)
			}
		}
		if len(b.Args) > 0 {
			if raw, err := hex.DecodeString(b.Args[0]); err != nil || len(raw) != 16 {
				return fmt.Errorf("%s: credential id: want 32 hex characters", verbName)
			}
		}
		if n := b.Str("name"); len(n) > 64 {
			return fmt.Errorf("%s: --name is %d bytes, at most 64", verbName, len(n))
		}
		return nil
	}
}

// credentialSecretNotes say, per surface, where a secret generated by
// `credential new` / `credential rekey` (no --pubkey) is handed over. Each
// place is the only one: never a log, a history file or browser storage.
var credentialSecretNotes = map[Surface][]string{
	CLI:   {"the generated secret is printed once as `secret: <task-id>:<seed>`, or written to --out; an agent identity may not print it (use --out or --pubkey)"},
	TUI:   {"the generated secret is printed once into the results pane, which keeps it in memory only (or written to --out on this host)"},
	WebUI: {"the generated secret is shown once in the Credentials dialog, with copy and download; it never reaches this output, and closing the dialog removes it"},
}

// userIssueFlags are `user add` / `user rekey`'s flags: a credential's, with
// the expiry optional and without a name (the argument is it).
func userIssueFlags(isNew bool) []Flag {
	ttl := Flag{Name: "ttl", Type: FlagString, Default: "", Field: "TTL",
		Help: "a new expiry, from now on the server's clock: a Go duration or days (`30d`); not given, the user keeps the one they have"}
	if isNew {
		ttl.Help = "stop the user after this long, from now on the server's clock: a Go duration or days (`30d`); not given, they do not expire. user expiry changes it"
	}
	out := []Flag{ttl}
	if isNew {
		out = append(out, Flag{Name: "invite", Type: FlagBool, Default: false, Field: "Invite",
			Help: "add the user without a key, and print a one-time link with which they log in through an identity provider (oidc ls)"})
	}
	for _, f := range credentialIssueFlags(false) {
		if f.Name != "ttl" {
			out = append(out, f)
		}
	}
	return out
}

func userIssueValidate(verbName string) func(Bound) error {
	return func(b Bound) error {
		if pk := b.Str("pubkey"); pk != "" {
			if raw, err := hex.DecodeString(pk); err != nil || len(raw) != 32 {
				return fmt.Errorf("%s: --pubkey: want 64 hex characters (an Ed25519 public key; `credential keygen` prints one)", verbName)
			}
		}
		return userTTLValidate(verbName)(b)
	}
}

func userTTLValidate(verbName string) func(Bound) error {
	return func(b Bound) error {
		if ttl := b.Str("ttl"); ttl != "" {
			if _, err := ParseUserTTL(ttl); err != nil {
				return fmt.Errorf("%s: %w", verbName, err)
			}
		}
		return nil
	}
}

// AllLogins is `user logins --end`'s word for every login of the user.
const AllLogins = "all"

// ParseLoginTTL reads --login-ttl: a Go duration, or days. The server holds the
// bounds.
func ParseLoginTTL(s string) (time.Duration, error) {
	d, err := parseDaysDuration(s)
	if err != nil || d < time.Millisecond {
		return 0, fmt.Errorf("--login-ttl %q: want a positive duration, such as 7d or 12h", s)
	}
	return d, nil
}

// maxServed is the server's bound on the users one runner serves.
const maxServed = 16

// ParseServes reads --serves and `runner serves`' list: "operator" and users'
// names or ids, comma-separated. The words are resolved against the server's
// users when the request is built. A list with nothing in it is refused, so an
// unset shell variable does not leave a runner that serves nobody.
func ParseServes(s string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.Split(s, ",") {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no owner given: name operator, or users by name or id")
	}
	if len(out) > maxServed+1 {
		return nil, fmt.Errorf("at most %d users", maxServed)
	}
	return out, nil
}

// userSecretNotes are credentialSecretNotes for a user's login.
var userSecretNotes = map[Surface][]string{
	CLI:   {"the generated secret and the WebUI login made of it are printed once, or the secret is written to --out; an agent identity may not print it (use --out or --pubkey)"},
	TUI:   {"the generated secret and the WebUI login made of it are printed once into the results pane, which keeps them in memory only (or the secret is written to --out on this host)"},
	WebUI: {"the generated secret and the login link are shown once in the Users view; they never reach this output, and closing the box removes them"},
}
