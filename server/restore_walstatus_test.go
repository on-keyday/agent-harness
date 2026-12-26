package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// An empty `restore --list` used to be one sentence for four states, three of
// which are FAILURES that measured nothing. Zero candidates is a measurement
// -- the WAL was read and no prune in it is standing -- and it looked
// identical to: this server keeps no WAL at all, the events.log is not there,
// and the events.log would not parse. The only record of the last two was a
// line in the server's own log, which the operator asking the question cannot
// see.
//
// One test per state, because the bug was that they were indistinguishable:
// a test that only checked "empty list" would have passed on every one of
// them, before and after.

func TestRestorableSaysWhyWhenThereIsNoDataDir(t *testing.T) {
	// A server without --data-dir writes no WAL, so nothing it ever pruned
	// can come back. Reporting that as "no prune is standing" tells the
	// operator to stop looking for an id that was never recorded.
	rows, status := restorableFromPath("", func(string) bool { return true }, nil)
	if len(rows) != 0 {
		t.Fatalf("got %d rows from an unset path", len(rows))
	}
	if status != protocol.RestoreWALStatus_NoDataDir {
		t.Errorf("status = %v, want NoDataDir", status)
	}
}

func TestRestorableSaysWhyWhenTheWALIsMissing(t *testing.T) {
	// The state that motivated the whole enum: ReadWAL opens the file and
	// reports ErrNotExist as an EMPTY LIST rather than an error, so "the
	// server never wrote one" arrived at the operator as "no prunes".
	missing := filepath.Join(t.TempDir(), "events.log")
	rows, status := restorableFromPath(missing, func(string) bool { return true }, nil)
	if len(rows) != 0 {
		t.Fatalf("got %d rows from an absent WAL", len(rows))
	}
	if status != protocol.RestoreWALStatus_Missing {
		t.Errorf("status = %v, want Missing", status)
	}

	// The control: ReadWAL itself still answers the way the status exists to
	// compensate for. If this ever starts erroring, the os.Stat above is
	// redundant rather than load-bearing, and the comment saying so is wrong.
	if events, _, err := ReadWAL(missing); err != nil || len(events) != 0 {
		t.Errorf("ReadWAL on a missing file = (%d events, %v); "+
			"the Missing status exists because this returns (0, nil)", len(events), err)
	}
}

func TestRestorableSaysWhyWhenTheWALWillNotOpen(t *testing.T) {
	// Unreadable is now what it says: the read produced nothing. A directory
	// where events.log belongs passes os.Stat and opens, and fails on the first
	// Read -- so it reaches restorableFromPath exactly as an I/O failure does,
	// without depending on a permission bit that root ignores.
	dir := t.TempDir()
	path := filepath.Join(dir, "events.log")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	rows, status := restorableFromPath(path, func(string) bool { return true }, nil)
	if len(rows) != 0 {
		t.Fatalf("got %d rows from a WAL that never opened", len(rows))
	}
	if status != protocol.RestoreWALStatus_Unreadable {
		t.Errorf("status = %v, want Unreadable", status)
	}
}

// The inverse, and the reason the status moved: a WAL with one bad line among
// good ones is not an unreadable file. Reporting it Unreadable sent the
// operator to repair a file that was almost entirely fine AND hid the prunes it
// still recorded -- which is how a single legacy `--runner` record erased every
// restorable row on a server that had written all of them correctly.
func TestRestorableReportsTheRowsAroundABadLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	body := `{"type":"task_created","task_id":"aa","repo_path":"/r","prompt":"kept","ts":1}
not json at all
{"type":"task_pruned","task_id":"aa","ts":2}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, status := restorableFromPath(path, func(string) bool { return false }, nil)
	if status != protocol.RestoreWALStatus_Ok {
		t.Fatalf("status = %v, want Ok", status)
	}
	if len(rows) != 1 || rows[0].TaskID != "aa" || rows[0].Prompt != "kept" {
		t.Fatalf("rows = %+v; the create and the prune both read fine and must be reported", rows)
	}
}

func TestRestorableReportsOkWhenTheWALWasActuallyRead(t *testing.T) {
	// The measurement. A readable WAL with no standing prune is genuinely
	// "nothing to put back", and it must not be lumped in with the three
	// failures above.
	s, _, dir := walStore(t)
	path := filepath.Join(dir, "events.log")
	id := s.Create("/repo", "kept", protocol.TaskKind_Oneshot, protocol.OperatorOn(protocol.ClientSurface_Cli),
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{Caps: protocol.Capability_All, Scope: authority.DefaultScope()},
		"")

	s.MarkFailed(id, "x")

	rows, status := restorableFromPath(path, s.Live, nil)
	if status != protocol.RestoreWALStatus_Ok {
		t.Fatalf("status = %v, want Ok", status)
	}
	if len(rows) != 0 {
		t.Fatalf("nothing was pruned, so nothing is restorable; got %+v", rows)
	}

	// And once something IS pruned, the same call reports it -- so Ok is not
	// a synonym for "empty".
	s.PruneByIDs(nil, []string{id})
	rows, status = restorableFromPath(path, s.Live, nil)
	if status != protocol.RestoreWALStatus_Ok || len(rows) != 1 {
		t.Fatalf("after a prune: status=%v rows=%d, want Ok and 1", status, len(rows))
	}
}

// TestReadWALSurvivesALongPromptLine is the other half of the same failure.
//
// The WAL is one JSON line per event and a task_created carries the whole
// PROMPT. At the old 1 MiB scanner cap a single long-prompt submit made the
// scan fail -- and the failure is not local: it takes the whole file with it,
// so replay loses every task and `restore` reports nothing to put back
// forever, on a server that recorded everything correctly.
func TestReadWALSurvivesALongPromptLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	long := strings.Repeat("x", 4<<20) // 4 MiB: past the old cap, inside the new one
	rec, err := json.Marshal(WALEvent{Type: "task_created", TaskID: "a", Prompt: long})
	if err != nil {
		t.Fatal(err)
	}
	if werr := os.WriteFile(path, append(rec, '\n'), 0o600); werr != nil {
		t.Fatal(werr)
	}
	events, _, rerr := ReadWAL(path)
	if rerr != nil {
		t.Fatalf("ReadWAL: %v\nA prompt longer than the scanner's cap must not cost the whole WAL", rerr)
	}
	if len(events) != 1 || len(events[0].Prompt) != len(long) {
		t.Fatalf("got %d events, prompt %d bytes; want 1 and %d",
			len(events), len(events[0].Prompt), len(long))
	}
}

// A defect names its line, and costs only that line. Without the line number
// the operator is told "invalid character" about a file with a hundred thousand
// of them; without the locality, that one line is the whole history.
func TestReadWALDefectNamesItsLineAndKeepsTheRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	body := `{"type":"task_created","task_id":"a","ts":1}
{ broken
{"type":"task_created","task_id":"c","ts":3}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	events, report, err := ReadWAL(path)
	if err != nil {
		t.Fatalf("a broken LINE is not a broken FILE: %v", err)
	}
	if len(report.Defects) != 1 {
		t.Fatalf("report.Defects = %+v, want exactly the one bad line", report.Defects)
	}
	if report.Defects[0].Line != 2 {
		t.Errorf("defect line = %d, want 2", report.Defects[0].Line)
	}
	if !strings.Contains(report.Defects[0].Err.Error(), ":2:") {
		t.Errorf("defect error does not name line 2: %v", report.Defects[0].Err)
	}
	if !strings.Contains(report.Defects[0].Err.Error(), path) {
		t.Errorf("defect error does not name the file: %v", report.Defects[0].Err)
	}
	// The half that did not hold before: the records on either side of the
	// damage are still history and are still returned.
	if len(events) != 2 || events[0].TaskID != "a" || events[1].TaskID != "c" {
		t.Fatalf("events = %+v, want the records before AND after the bad line", events)
	}
	if report.Empty() {
		t.Error("a read with a skipped line reported itself as clean")
	}
}

// The index reads only what was appended, and a replaced (smaller) file starts it over.
func TestRestoreIndexReadsAppendedEventsOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	line := func(typ, id string, ts int64) string {
		b, _ := json.Marshal(WALEvent{Type: typ, TaskID: id, Ts: ts, Prompt: "p-" + id})
		return string(b) + "\n"
	}
	write := func(flags int, s string) {
		f, err := os.OpenFile(path, flags, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(s)
		f.Close()
	}
	write(os.O_CREATE|os.O_WRONLY, line("task_created", "a", 1)+line("task_pruned", "a", 2))
	x := &restoreIndex{}
	rows, status := x.list(path, nil, nil)
	if status != protocol.RestoreWALStatus_Ok || len(rows) != 1 || rows[0].TaskID != "a" {
		t.Fatalf("first read: %v %+v", status, rows)
	}
	off := x.offset
	write(os.O_APPEND|os.O_WRONLY, line("task_created", "b", 3)+line("task_pruned", "b", 4)+line("task_restored", "a", 5))
	rows, _ = x.list(path, nil, nil)
	if len(rows) != 1 || rows[0].TaskID != "b" {
		t.Fatalf("after append: %+v", rows)
	}
	if x.offset <= off {
		t.Fatalf("offset did not advance: %d -> %d", off, x.offset)
	}
	// A write in progress (no newline, not yet valid JSON) is left for the next call.
	write(os.O_APPEND|os.O_WRONLY, `{"type":"task_pru`)
	before := x.offset
	if rows, _ = x.list(path, nil, nil); len(rows) != 1 || x.offset != before {
		t.Fatalf("partial line was consumed: offset %d -> %d, %+v", before, x.offset, rows)
	}
	// The file replaced by a shorter one: start over.
	write(os.O_TRUNC|os.O_WRONLY, line("task_created", "z", 1)+line("task_pruned", "z", 2))
	rows, _ = x.list(path, nil, nil)
	if len(rows) != 1 || rows[0].TaskID != "z" {
		t.Fatalf("after replace: %+v", rows)
	}
}
