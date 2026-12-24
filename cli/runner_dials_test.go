package cli

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func dialTestRunnerID(b byte) protocol.RunnerID {
	var id protocol.RunnerID
	for i := range id.Id {
		id.Id[i] = b
	}
	return id
}

func TestFormatRunnerDialListPrintsEveryField(t *testing.T) {
	key := ed25519.PublicKey(make([]byte, 32))
	key[0] = 0xab
	at := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	rows := []RunnerDialRow{
		{ID: 0x3fa9c012, Label: "aws", Key: key, Candidates: []string{"ws:a.example:8540-*", "udp:a.example:8541-*"},
			State: protocol.RunnerDialState_Connected, Runner: dialTestRunnerID(0x11), Answered: 1,
			AddedAt: at, AddedBy: "operator"},
		{ID: 0x00000007, Key: key, Candidates: []string{"ws:b.example:8540-*"},
			State: protocol.RunnerDialState_Waiting, Answered: -1, NextAttempt: at.Add(time.Minute),
			LastError: "key mismatch: 00112233", AddedAt: at, AddedBy: "task:00112233445566778899aabbccddeeff"},
		{ID: 0x00000008, Key: key, Candidates: []string{"ws:c.example:8540-*"},
			State: protocol.RunnerDialState_Duplicate, Answered: -1, DuplicateOf: 0x3fa9c012, AddedAt: at, AddedBy: "operator"},
	}
	out := FormatRunnerDialList(rows)
	for _, want := range []string{
		"3fa9c012 state=connected label=aws key=ab00000000000000 runner=11111111 answered=udp:a.example:8541-* by=operator added=2026-11-04T10:00:00Z",
		"  candidates: ws:a.example:8540-*, udp:a.example:8541-*",
		"00000007 state=waiting label= key=ab00000000000000 runner=- next=2026-11-04T10:01:00Z err=\"key mismatch: 00112233\" by=task:00112233445566778899aabbccddeeff",
		"00000008 state=duplicate label= key=ab00000000000000 runner=- duplicate_of=3fa9c012",
		"records=3",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if got := FormatRunnerDialList(nil); got != "records=0\n" {
		t.Errorf("empty list: %q, want the count even at zero", got)
	}
}

// The server clears a record's last error only when it connects, so a record
// back to dialing (or yielded as a duplicate) still carries why its previous
// attempt failed. The row shows it whenever there is one, not only in waiting.
func TestFormatRunnerDialListShowsTheLastErrorOutsideWaiting(t *testing.T) {
	key := ed25519.PublicKey(make([]byte, 32))
	at := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	rows := []RunnerDialRow{
		{ID: 1, Key: key, Candidates: []string{"ws:a.example:8540-*"}, State: protocol.RunnerDialState_Dialing,
			Answered: -1, LastError: "dial ws:a.example:8540: connection refused", AddedAt: at, AddedBy: "operator"},
		{ID: 2, Key: key, Candidates: []string{"ws:b.example:8540-*"}, State: protocol.RunnerDialState_Duplicate,
			Answered: -1, DuplicateOf: 1, LastError: "yielded", AddedAt: at, AddedBy: "operator"},
		{ID: 3, Key: key, Candidates: []string{"ws:c.example:8540-*"}, State: protocol.RunnerDialState_Dialing,
			Answered: -1, AddedAt: at, AddedBy: "operator"},
	}
	out := FormatRunnerDialList(rows)
	for _, want := range []string{
		"00000001 state=dialing label= key=0000000000000000 runner=- err=\"dial ws:a.example:8540: connection refused\" by=operator",
		"00000002 state=duplicate label= key=0000000000000000 runner=- duplicate_of=00000001 err=\"yielded\" by=operator",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// A first attempt has no previous error: absence, not an empty value.
	if line := strings.SplitN(out, "\n", 6)[4]; !strings.HasPrefix(line, "00000003") || strings.Contains(line, "err=") {
		t.Errorf("first-attempt row should carry no err=: %q", line)
	}
}

func TestFormatRunnerDialAddAndRemove(t *testing.T) {
	if s, ok := FormatRunnerDialAdd(protocol.RunnerDialStatus_Ok, 0x3fa9c012, []string{"ws:a:1-*"}); !ok || s != "dial 3fa9c012 added: ws:a:1-*" {
		t.Errorf("ok add: %q %v", s, ok)
	}
	for st, want := range map[protocol.RunnerDialStatus]string{
		protocol.RunnerDialStatus_InvalidCandidates:  "runner dial add: invalid candidates",
		protocol.RunnerDialStatus_KeyNotFound:        "runner dial add: no enrolled key has that prefix",
		protocol.RunnerDialStatus_AmbiguousKey:       "runner dial add: more than one enrolled key has that prefix",
		protocol.RunnerDialStatus_DuplicateCandidate: "runner dial add: a candidate is already another record's",
		protocol.RunnerDialStatus_StoreFailed:        "runner dial add: the server could not write runner-dials.json; nothing was added",
	} {
		if s, ok := FormatRunnerDialAdd(st, 0, nil); ok || !strings.HasPrefix(s, want) {
			t.Errorf("%v: %q %v, want prefix %q", st, s, ok, want)
		}
	}
	if s, ok := FormatRunnerDialRemove(protocol.RunnerDialStatus_Ok, 7); !ok || !strings.HasPrefix(s, "dial 00000007 removed") {
		t.Errorf("remove: %q", s)
	}
	if s, ok := FormatRunnerDialRemove(protocol.RunnerDialStatus_NotFound, 7); ok || s != "runner dial rm: no dial record 00000007" {
		t.Errorf("remove not found: %q", s)
	}
	if s, ok := FormatRunnerDialRemove(protocol.RunnerDialStatus_StoreFailed, 7); ok || s != "runner dial rm: the server could not write runner-dials.json; record 00000007 stays" {
		t.Errorf("remove store failed: %q", s)
	}
}

func TestFormatRunnerDrainEveryStatus(t *testing.T) {
	r := protocol.RunnerDrainResponse{ActiveTasks: 3}
	r.Runner.Id = protocol.RunnerID{Id: [16]byte{0x22, 0x22, 0x22, 0x22}}
	r.Runner.SetHostname([]byte("aws-a"))
	for _, c := range []struct {
		st          protocol.RunnerDrainStatus
		off, change bool
		ok          bool
		substr      string
	}{
		{protocol.RunnerDrainStatus_Ok, false, true, true, "runner 22222222 aws-a: draining: no new task until it restarts or runner drain --off; 3 task(s) still running"},
		{protocol.RunnerDrainStatus_Ok, false, false, true, "already draining"},
		{protocol.RunnerDrainStatus_Ok, true, true, true, "runner 22222222 aws-a: taking new tasks; 3 task(s) running"},
		{protocol.RunnerDrainStatus_Ok, true, false, true, "already taking new tasks"},
		{protocol.RunnerDrainStatus_NotFound, false, false, false, "no registered runner in your runner_enroll reach"},
		{protocol.RunnerDrainStatus_AmbiguousPrefix, false, false, false, "more than one runner"},
	} {
		r.Status = c.st
		r.SetChanged(c.change)
		if s, ok := FormatRunnerDrain(c.off, r); ok != c.ok || !strings.Contains(s, c.substr) {
			t.Errorf("%v off=%v: %q ok=%v, want %q ok=%v", c.st, c.off, s, ok, c.substr, c.ok)
		}
	}
	info := protocol.RunnerInfo{Status: protocol.RunnerStatus_Draining}
	if runnerStatusJSON(info.Status) != "draining" || strings.TrimSpace(runnerStatusStr(info.Status)) != "Draining" {
		t.Error("ls does not say draining")
	}
}

func TestFormatRunnerKickEveryStatus(t *testing.T) {
	res := RunnerKickResult{Runner: RunnerKeyUser{ID: dialTestRunnerID(0x22), Hostname: "aws-a"},
		Tasks: []protocol.TaskID{{Id: [16]byte{0xaa}}}, RemovedDials: []uint32{0x3fa9c012}}
	cases := []struct {
		st     protocol.RunnerKickStatus
		ok     bool
		substr string
	}{
		{protocol.RunnerKickStatus_Left, true, "kicked 22222222 aws-a: it left; ended 1 task(s); removed dial record(s) 3fa9c012"},
		{protocol.RunnerKickStatus_ClosedWithoutLeaving, true, "the runner did not leave (too old to know the request?); a dial-mode runner reconnects"},
		{protocol.RunnerKickStatus_InUse, false, "refused: 22222222 aws-a has 1 live task(s) (pass --force to end them)"},
		{protocol.RunnerKickStatus_NotFound, false, "runner kick: no registered runner has that id prefix"},
		{protocol.RunnerKickStatus_AmbiguousPrefix, false, "runner kick: more than one runner has that id prefix"},
	}
	for _, c := range cases {
		s, ok := FormatRunnerKick(c.st, res)
		if ok != c.ok || !strings.Contains(s, c.substr) {
			t.Errorf("%v: %q ok=%v, want %q ok=%v", c.st, s, ok, c.substr, c.ok)
		}
	}
	if s, _ := FormatRunnerKick(protocol.RunnerKickStatus_InUse, res); !strings.Contains(s, "  aa000000000000000000000000000000") {
		t.Errorf("in_use must list the task ids: %q", s)
	}
}

func TestRunnerLinkStr(t *testing.T) {
	var r protocol.RunnerInfo
	cases := []struct {
		link protocol.RunnerLink
		rec  uint32
		via  protocol.RunnerID
		want string
	}{
		{protocol.RunnerLink_DialedIn, 0, protocol.RunnerID{}, "in"},
		{protocol.RunnerLink_DialedOut, 0, protocol.RunnerID{}, "out"},
		{protocol.RunnerLink_DialRecord, 0x3fa9c012, protocol.RunnerID{}, "dial:3fa9c012"},
		{protocol.RunnerLink_Via, 0, dialTestRunnerID(0x5c), "via:5c5c5c5c"},
		{protocol.RunnerLink_Via, 0, protocol.RunnerID{}, "via:withheld"},
	}
	for _, c := range cases {
		r.Link, r.LinkRecord, r.LinkVia = c.link, c.rec, c.via
		if got := RunnerLinkStr(r); got != c.want {
			t.Errorf("%v: %q, want %q", c.link, got, c.want)
		}
	}
}

func TestDialIDRoundTrip(t *testing.T) {
	if s := FormatDialID(0x3fa9c012); s != "3fa9c012" {
		t.Fatalf("format: %q", s)
	}
	if id, err := ParseDialID("3FA9C012"); err != nil || id != 0x3fa9c012 {
		t.Fatalf("parse: %x %v", id, err)
	}
	for _, bad := range []string{"", "3fa9c01", "3fa9c0123", "zzzzzzzz"} {
		if _, err := ParseDialID(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestFormatRunnerUnenrollListsRemovedDials(t *testing.T) {
	key := ed25519.PublicKey(make([]byte, 32))
	s, _ := FormatRunnerUnenroll(protocol.RunnerKeyStatus_Ok, RunnerUnenrollResult{Key: key, RemovedDials: []uint32{7, 8}})
	if !strings.Contains(s, "removed 2 dial record(s): 00000007 00000008") {
		t.Fatalf("%q", s)
	}
	s, _ = FormatRunnerUnenroll(protocol.RunnerKeyStatus_Ok, RunnerUnenrollResult{Key: key})
	if !strings.Contains(s, "removed 0 dial record(s)") {
		t.Fatalf("zero must be printed: %q", s)
	}
}

// The added line names what the server stored: a URL in its canonical form.
func TestFormatRunnerDialAddShowsStoredURL(t *testing.T) {
	s, ok := FormatRunnerDialAdd(protocol.RunnerDialStatus_Ok, 0x51750478, []string{"WSS://LOCALHOST:443/b/ws", "ws:a:1-*"})
	if !ok || s != "dial 51750478 added: wss://localhost/b/ws, ws:a:1-*" {
		t.Fatalf("got %q", s)
	}
	s, _ = FormatRunnerDialAdd(protocol.RunnerDialStatus_InvalidCandidates, 0, nil)
	if !strings.Contains(s, "ws(s)://host[:port]/path") {
		t.Fatalf("invalid_candidates text does not name the URL form: %q", s)
	}
}

func TestFormatRunnerDialListShowsTheRelayRecord(t *testing.T) {
	key := ed25519.PublicKey(make([]byte, 32))
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	rows := []RunnerDialRow{
		{ID: 0x0000000b, Key: key, Candidates: []string{"ws:192.0.2.5:7541-*"}, ViaRecord: 0x0000000a,
			State: protocol.RunnerDialState_Waiting, Answered: -1, NextAttempt: at.Add(time.Second),
			LastError: "waiting for relay record 0000000a", AddedAt: at, AddedBy: "operator"},
		{ID: 0x0000000a, Key: key, Candidates: []string{"ws:192.0.2.4:7541-*"},
			State: protocol.RunnerDialState_Connected, Runner: dialTestRunnerID(0x11), Answered: 0, AddedAt: at, AddedBy: "operator"},
	}
	out := FormatRunnerDialList(rows)
	lines := strings.Split(out, "\n")
	if !strings.Contains(lines[0], " via_record=0000000a") || !strings.Contains(lines[0], `err="waiting for relay record 0000000a"`) {
		t.Errorf("a relayed record's row: %q", lines[0])
	}
	if strings.Contains(lines[2], "via_record=") {
		t.Errorf("a direct record's row names a relay record: %q", lines[2])
	}
	var js []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(FormatRunnerDialListJSON(rows)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		js = append(js, m)
	}
	if js[0]["via_record"] != "0000000a" || js[1]["via_record"] != "" {
		t.Errorf("json via_record: %v / %v", js[0]["via_record"], js[1]["via_record"])
	}
	v := RunnerDialViews(rows)
	if v[0].ViaRecord != "0000000a" || v[1].ViaRecord != "" {
		t.Errorf("views: %+v", v)
	}
}

func TestRunnerDialAddWithCarriesTheRelayRecord(t *testing.T) {
	f := &fakeTaskControlClient{}
	// The fake answers with another kind; only the request matters here.
	_, _, _ = RunnerDialAddWith(context.Background(), f, []string{"ws:192.0.2.5:7541-*"}, "abcd1234", "guest", "0000000a")
	if f.lastRequest == nil {
		t.Fatal("the request was not sent")
	}
	if got := f.lastRequest.RunnerDialAdd().ViaRecord; got != 0x0a {
		t.Fatalf("ViaRecord on the wire = %d, want 10", got)
	}
	g := &fakeTaskControlClient{}
	_, _, _ = RunnerDialAddWith(context.Background(), g, []string{"ws:192.0.2.5:7541-*"}, "abcd1234", "", "")
	if got := g.lastRequest.RunnerDialAdd().ViaRecord; got != 0 {
		t.Fatalf("no relay: ViaRecord = %d, want 0", got)
	}
}

// A malformed relay id is refused before the request leaves, naming the flag; and 0 is not
// an id a record can have, so "00000000" is refused rather than read as "no relay".
func TestRunnerDialAddWithRefusesABadRelayIDLocally(t *testing.T) {
	for _, bad := range []string{"zz", "0000000", "000000000a", "0000000g", "00000000"} {
		f := &fakeTaskControlClient{}
		_, _, err := RunnerDialAddWith(context.Background(), f, []string{"ws:192.0.2.5:7541-*"}, "abcd1234", "", bad)
		if err == nil || !strings.Contains(err.Error(), "--via-record") {
			t.Errorf("%q: err = %v, want one naming --via-record", bad, err)
		}
		if f.lastRequest != nil {
			t.Errorf("%q: the request was sent", bad)
		}
	}
}

func TestFormatRunnerDialAddAndRemoveNameTheRelayRefusals(t *testing.T) {
	for st, want := range map[protocol.RunnerDialStatus]string{
		protocol.RunnerDialStatus_ViaRecordNotFound:          "runner dial add: no dial record has that id (see runner dial ls)",
		protocol.RunnerDialStatus_ViaRecordHasVia:            "runner dial add: that record is itself relayed",
		protocol.RunnerDialStatus_ViaRecordInvalidCandidates: "runner dial add: a record through a relay takes host:port-* addresses",
	} {
		if s, ok := FormatRunnerDialAdd(st, 0, nil); ok || !strings.HasPrefix(s, want) {
			t.Errorf("%v: %q %v, want prefix %q", st, s, ok, want)
		}
	}
	if s, ok := FormatRunnerDialRemove(protocol.RunnerDialStatus_ViaRecordInUse, 0x0a); ok || !strings.HasPrefix(s, "runner dial rm: other records reach their runners through dial 0000000a") {
		t.Errorf("rm in use: %q %v", s, ok)
	}
}

func TestFormatRunnerDialAddOutsideCondition(t *testing.T) {
	s, ok := FormatRunnerDialAdd(protocol.RunnerDialStatus_OutsideCondition, 0, nil)
	if ok || !strings.Contains(s, "runner_admin condition") || !strings.Contains(s, "whoami") {
		t.Fatalf("= %q %v", s, ok)
	}
}
