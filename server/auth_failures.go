package server

import (
	"log/slog"
	"net/netip"
	"sync"
	"time"
)

const (
	// authFailureWindow is how often a source that keeps failing gets a line.
	authFailureWindow = time.Minute
	// maxAuthFailureSources bounds the table, and with it the lines. It counts
	// rows, so a host failing in several ways takes several. The failures that
	// find it full are counted in one row per role and reason
	// (remote=other_sources), of which there are about fifteen.
	maxAuthFailureSources = 32
)

// Reasons and roles that are not a PskAuthStatus / AuthRole. The others are
// those enums' String, which is also what the refused client prints.
const (
	// authReasonNoRequest: the first message was not a PskAuthRequest.
	authReasonNoRequest = "NoAuthRequest"
	// authReasonNotRecorded: the proof held, but who it proved could not be
	// recorded (pskGate.RefuseIdentity).
	authReasonNotRecorded = "IdentityNotRecorded"

	// authRoleNone: no role was read (no request, or one that does not decode).
	authRoleNone = "None"
	// authRoleUnknown: a role this server does not take. One label for all of
	// them, because the peer chooses the number and a label is a row.
	authRoleUnknown = "Unknown"
)

type authFailureKind struct{ role, reason string }

type authFailureKey struct {
	authFailureKind
	// host is the zero Addr in the row that stands for every further source.
	host netip.Addr
}

type authFailureRow struct {
	pending uint64 // counted and not in a line yet
	last    time.Time
	active  bool // counted since the last flush
}

// authFailures counts the handshakes pskGate refuses and writes them to the
// server log as `auth_failed` lines: the first failure of a (role, reason,
// source host) at once, the following ones as one line per window. A row with
// no failure for a whole window is forgotten, so its next one is a first again.
//
// Every line carries the total of its (role, reason) over all hosts since this
// server started, failures no line has counted yet included. Once a window has
// ended, the counts of the lines add up to it.
//
// A line holds nothing the peer sent. The role is a label from a fixed set, and
// the binder, the signature and the names in a hello never get here.
type authFailures struct {
	log *slog.Logger

	mu     sync.Mutex
	rows   map[authFailureKey]*authFailureRow
	totals map[authFailureKind]uint64
	// sources is the number of rows with a host.
	sources int
	timer   *time.Timer // non-nil while rows is not empty
}

func newAuthFailures(log *slog.Logger) *authFailures {
	return &authFailures{
		log:    log,
		rows:   map[authFailureKey]*authFailureRow{},
		totals: map[authFailureKind]uint64{},
	}
}

// Note counts one refused handshake from host.
func (f *authFailures) Note(host netip.Addr, role, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	kind := authFailureKind{role, reason}
	f.totals[kind]++
	key := authFailureKey{kind, host.Unmap()}
	row := f.rows[key]
	if row == nil && key.host.IsValid() && f.sources >= maxAuthFailureSources {
		key.host = netip.Addr{}
		row = f.rows[key]
	}
	first := row == nil
	if first {
		row = &authFailureRow{}
		f.rows[key] = row
		if key.host.IsValid() {
			f.sources++
		}
	}
	row.pending++
	row.last = time.Now()
	row.active = true
	if first {
		f.writeLocked(key, row)
	}
	if f.timer == nil {
		f.timer = time.AfterFunc(authFailureWindow, f.windowEnd)
	}
}

func (f *authFailures) windowEnd() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.timer = nil
	for key, row := range f.rows {
		if row.pending > 0 {
			f.writeLocked(key, row)
		}
		if !row.active {
			delete(f.rows, key)
			if key.host.IsValid() {
				f.sources--
			}
			continue
		}
		row.active = false
	}
	if len(f.rows) > 0 {
		f.timer = time.AfterFunc(authFailureWindow, f.windowEnd)
	}
}

// Flush writes what is counted and not in a line yet: a stopping server's last
// window.
func (f *authFailures) Flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, row := range f.rows {
		if row.pending > 0 {
			f.writeLocked(key, row)
		}
	}
}

func (f *authFailures) writeLocked(key authFailureKey, row *authFailureRow) {
	remote := "other_sources"
	if key.host.IsValid() {
		remote = key.host.String()
	}
	f.log.Warn("auth_failed", "remote", remote, "role", key.role, "reason", key.reason,
		"count", row.pending, "last", row.last.UTC().Format(time.RFC3339),
		"total", f.totals[key.authFailureKind])
	row.pending = 0
}
