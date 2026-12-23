package server

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/internal/testsh"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// syncLogBuf is a goroutine-safe buffer for capturing async slog output.
type syncLogBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *syncLogBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncLogBuf) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func TestCapBuf_CapsAndDropsOverflow(t *testing.T) {
	c := &capBuf{cap: 8}
	c.Write([]byte("hello "))    // 6 bytes
	c.Write([]byte("world!!!!")) // only 2 more bytes retained, rest dropped
	if got := c.String(); got != "hello wo" {
		t.Fatalf("capBuf = %q, want %q", got, "hello wo")
	}
}

// hookCmd is the --notify-hook value that runs script. It is split at spaces,
// so on Windows sh goes by name: its path has one ("Program Files").
func hookCmd(t *testing.T, script string) string {
	argv := testsh.Script(t, script)
	if len(argv) > 1 {
		argv[0] = "sh"
	}
	return strings.Join(argv, " ")
}

func TestRunNotifyHook_LogsHookOutputOnFailure(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "hook.sh")
	// Exit nonzero and print a diagnostic to stderr — what a real hook (e.g. the
	// discord example) does when delivery fails.
	body := "#!/bin/sh\necho 'discord notify: POST failed: BOOM' >&2\nexit 7\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	logbuf := &syncLogBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logbuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)

	if got := runNotifyHook(hookCmd(t, script), notifyHookPayload{Text: "x"}); got != protocol.NotifyStatus_Accepted {
		t.Fatalf("status = %v, want accepted (failures are logged, not returned)", got)
	}

	// The reap+log happens in a background goroutine — poll for it.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(logbuf.String(), "BOOM") {
			return // the hook's stderr reached the server log
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("hook stderr ('BOOM') never appeared in the server log:\n%s", logbuf.String())
}

func TestRunNotifyHook_NoHook(t *testing.T) {
	if got := runNotifyHook("", notifyHookPayload{Text: "x"}); got != protocol.NotifyStatus_NoHook {
		t.Fatalf("status = %v, want no_hook", got)
	}
}

func TestRunNotifyHook_SpawnFailed(t *testing.T) {
	if got := runNotifyHook("/nonexistent/notify-hook-xyz", notifyHookPayload{Text: "x"}); got != protocol.NotifyStatus_SpawnFailed {
		t.Fatalf("status = %v, want spawn_failed", got)
	}
}

func TestRunNotifyHook_Accepted_DeliversPayload(t *testing.T) {
	dir := t.TempDir()
	outFile := filepath.Join(dir, "out.txt")
	script := filepath.Join(dir, "hook.sh")
	body := "#!/bin/sh\ncat > " + testsh.Word(outFile) + "\necho \"LEVEL=$HARNESS_NOTIFY_LEVEL\" >> " + testsh.Word(outFile) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	status := runNotifyHook(hookCmd(t, script), notifyHookPayload{Level: "warn", Text: "hello", Origin: "external"})
	if status != protocol.NotifyStatus_Accepted {
		t.Fatalf("status = %v, want accepted", status)
	}
	// Wait for the hook to FINISH, not merely to have started writing. It
	// writes twice -- `cat > out` then `echo LEVEL=... >> out` -- so "the file
	// is non-empty" is true in between, and polling on that caught the payload
	// without the env line often enough to fail the package run (seen
	// 2026-09-18). The last write is the completion condition, so wait for it.
	var s string
	for i := 0; i < 200; i++ {
		if b, err := os.ReadFile(outFile); err == nil {
			s = string(b)
			if strings.Contains(s, "LEVEL=") {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(s, `"text":"hello"`) || !strings.Contains(s, "LEVEL=warn") {
		t.Fatalf("hook did not receive payload/env, got: %q", s)
	}
}

func TestRunNotifyHook_ArgsPassedThrough(t *testing.T) {
	dir := t.TempDir()
	outFile := filepath.Join(dir, "out.txt")
	script := filepath.Join(dir, "hook.sh")
	body := "#!/bin/sh\necho \"ARGS=$*\" > " + testsh.Word(outFile) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	status := runNotifyHook(hookCmd(t, script)+" --flag value", notifyHookPayload{Text: "x"})
	if status != protocol.NotifyStatus_Accepted {
		t.Fatalf("status = %v, want accepted", status)
	}
	var data []byte
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(outFile); err == nil && len(b) > 0 {
			data = b
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := strings.TrimSpace(string(data)); got != "ARGS=--flag value" {
		t.Fatalf("hook argv = %q, want %q", got, "ARGS=--flag value")
	}
}

func TestResolveNotifyHook_Precedence(t *testing.T) {
	dir := t.TempDir()
	hookFile := filepath.Join(dir, NotifyHookFileName)
	if err := os.WriteFile(hookFile, []byte("# comment\n\n/from/file --arg\n/ignored/second-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Flag wins over env and file.
	if cmd, src := ResolveNotifyHook("/from/flag", "/from/env", dir); cmd != "/from/flag" || src != "flag" {
		t.Fatalf("flag precedence: got (%q, %q)", cmd, src)
	}
	// Env wins over file.
	if cmd, src := ResolveNotifyHook("", "/from/env", dir); cmd != "/from/env" || src != "env" {
		t.Fatalf("env precedence: got (%q, %q)", cmd, src)
	}
	// File: comments and blank lines skipped, first real line only (args kept).
	if cmd, src := ResolveNotifyHook("", "", dir); cmd != "/from/file --arg" || src != "file" {
		t.Fatalf("file fallback: got (%q, %q)", cmd, src)
	}
	// Absent file → no hook, no error.
	if cmd, src := ResolveNotifyHook("", "", t.TempDir()); cmd != "" || src != "" {
		t.Fatalf("absent file: got (%q, %q), want empty", cmd, src)
	}
	// Comment-only file → no hook.
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, NotifyHookFileName), []byte("# only a comment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cmd, src := ResolveNotifyHook("", "", dir2); cmd != "" || src != "" {
		t.Fatalf("comment-only file: got (%q, %q), want empty", cmd, src)
	}
}

func TestNotifyRing_AppendEvicts(t *testing.T) {
	r := newNotifyRing(3)
	for i := 0; i < 5; i++ {
		r.record("", protocol.NotifyEvent{Ts: uint64(i)})
	}
	snap := r.snapshot()
	if len(snap) != 3 {
		t.Fatalf("ring len = %d, want 3", len(snap))
	}
	if snap[0].ev.Ts != 2 || snap[2].ev.Ts != 4 {
		t.Fatalf("ring kept wrong entries: first=%d last=%d", snap[0].ev.Ts, snap[2].ev.Ts)
	}
}

// captureConn is a minimal ConnHandle that records the last SendMessage.
type captureConn struct {
	last []byte
	st   trsf.ReceiveStream // the payload stream GetReceiveStream answers
}

func (c *captureConn) ConnectionID() objproto.ConnectionID { return objproto.ConnectionID{} }
func (c *captureConn) SendMessage(b []byte) (int, uint64, error) {
	c.last = append([]byte(nil), b...)
	return len(b), 0, nil
}
func (c *captureConn) CreateSendStream() trsf.SendStream                    { return nil }
func (c *captureConn) CreateBidirectionalStream() trsf.BidirectionalStream  { return nil }
func (c *captureConn) GetReceiveStream(id trsf.StreamID) trsf.ReceiveStream { return c.st }
func (c *captureConn) GetBidirectionalStream(id trsf.StreamID) trsf.BidirectionalStream {
	return nil
}

func TestHandleNotify_NoHook_RunsLiveLeg(t *testing.T) {
	var captured *protocol.NotifyEvent
	h := &TaskHandler{
		OnNotify: func(_ string, ev protocol.NotifyEvent) protocol.NotifyEvent { captured = &ev; return ev },
	}
	recordOperator(h, objproto.ConnectionID{})

	req := notifyRequest(7, 1)
	conn := &captureConn{st: &fakeRecv{data: notifyBodyBytes(t, "", "hi")}}
	h.handleNotify(conn, pOf(h, objproto.ConnectionID{}), req)

	if captured == nil {
		t.Fatal("OnNotify (live leg) was not called")
	}
	if string(captured.Text) != "hi" || captured.Level != protocol.NotifyLevel_Warn {
		t.Fatalf("event wrong: text=%q level=%v", captured.Text, captured.Level)
	}
	var resp protocol.TaskControlResponse
	if err := resp.DecodeExact(conn.last[1:]); err != nil { // strip AppKind byte
		t.Fatalf("decode response: %v", err)
	}
	if resp.Kind != protocol.TaskControlKind_Notify || resp.RequestId != 7 {
		t.Fatalf("response kind/id wrong: %v/%d", resp.Kind, resp.RequestId)
	}
	if out := resp.Notify(); out == nil || out.Status != protocol.NotifyStatus_NoHook {
		t.Fatalf("status = %v, want no_hook", out)
	}
}

// The worker block is derived server-side now: see
// TestHandleNotify_IdentityFromPrincipalNotClient in notify_identity_test.go.

// The datagram half of ConnHandle, stubbed like the rest of this fake: no test
// in this package drives the udp forward relay through it. MaxDatagramSize
// answers a realistic size rather than 0, so a caller comparing a payload
// against it is not told everything is oversized.
func (c *captureConn) SendDatagram([]byte) error { return nil }
func (c *captureConn) MaxDatagramSize() int      { return 1169 }

// notifyBodyBytes is an encoded NotifyBody, what a client writes on the
// request's payload stream.
func notifyBodyBytes(t *testing.T, title, text string) []byte {
	t.Helper()
	var b protocol.NotifyBody
	b.SetTitle([]byte(title))
	b.SetText([]byte(text))
	enc, err := b.EncodeCopy(nil)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func notifyRequest(requestID uint32, streamID uint64) *protocol.TaskControlRequest {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Notify, RequestId: requestID}}
	req.SetNotify(protocol.NotifyRequest{Level: protocol.NotifyLevel_Warn, PayloadStreamId: streamID})
	return req
}

// waitNotifySent waits until conn has sent n messages.
func waitNotifySent(t *testing.T, conn *fakeConn, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(conn.Sent()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("no answer: %d message(s) sent, want %d", len(conn.Sent()), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func notifyStatusOf(t *testing.T, msg []byte) protocol.NotifyStatus {
	t.Helper()
	var resp protocol.TaskControlResponse
	if err := resp.DecodeExact(msg[1:]); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	out := resp.Notify()
	if out == nil {
		t.Fatalf("not a notify response: %v", resp.Kind)
	}
	return out.Status
}

// runNotify serves one notify whose body stream is st (nil: none) and
// returns its status and the events the live leg recorded.
func runNotify(t *testing.T, streamID uint64, st trsf.ReceiveStream) (protocol.NotifyStatus, []protocol.NotifyEvent) {
	t.Helper()
	var events []protocol.NotifyEvent
	var mu sync.Mutex
	h := newTestHandler(t)
	h.OnNotify = func(_ string, ev protocol.NotifyEvent) protocol.NotifyEvent {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
		return ev
	}
	conn := opFake(h, &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9811-1")})
	if st != nil {
		conn.recvByID = map[trsf.StreamID]trsf.ReceiveStream{trsf.StreamID(streamID): st}
	}
	h.Handle(conn, encodeTaskControlRequest(t, notifyRequest(3, streamID)))
	waitNotifySent(t, conn, 1)
	mu.Lock()
	defer mu.Unlock()
	return notifyStatusOf(t, conn.Sent()[0]), events
}

func TestHandleNotify_StreamedBodyReachesTheLiveLegWhole(t *testing.T) {
	text := strings.Repeat("あ", protocol.NotifyTextMax-4) + "\nend"
	st, events := runNotify(t, 5, &fakeRecv{data: notifyBodyBytes(t, "title", text)})
	if st != protocol.NotifyStatus_NoHook {
		t.Fatalf("status = %v, want no_hook (accepted, no hook configured)", st)
	}
	if len(events) != 1 || string(events[0].Text) != text || string(events[0].Title) != "title" {
		t.Fatalf("event = %+v, want the whole title and text", events)
	}
}

// The byte bound must admit the largest valid body: every code point four
// bytes, at both limits.
func TestHandleNotify_FourByteMaximumAccepted(t *testing.T) {
	title, text := strings.Repeat("😀", protocol.NotifyTitleMax), strings.Repeat("😀", protocol.NotifyTextMax)
	st, events := runNotify(t, 5, &fakeRecv{data: notifyBodyBytes(t, title, text)})
	if st != protocol.NotifyStatus_NoHook || len(events) != 1 || string(events[0].Text) != text || string(events[0].Title) != title {
		t.Fatalf("status %v, %d event(s); want the 4-byte maximum accepted whole", st, len(events))
	}
}

func TestHandleNotify_TooLongRefusedNothingDelivered(t *testing.T) {
	st, events := runNotify(t, 5, &fakeRecv{data: notifyBodyBytes(t, "", strings.Repeat("a", protocol.NotifyTextMax+1))})
	if st != protocol.NotifyStatus_TooLong || len(events) != 0 {
		t.Fatalf("status %v, %d event(s); want too_long and none", st, len(events))
	}
	st, _ = runNotify(t, 5, &fakeRecv{data: notifyBodyBytes(t, strings.Repeat("a", protocol.NotifyTitleMax+1), "x")})
	if st != protocol.NotifyStatus_TooLong {
		t.Fatalf("an over-long title: status %v, want too_long", st)
	}
}

func TestHandleNotify_OverByteBoundCancelled(t *testing.T) {
	rs := &fakeRecv{data: make([]byte, protocol.NotifyBodyMax+1)}
	st, events := runNotify(t, 5, rs)
	if st != protocol.NotifyStatus_TooLong || len(events) != 0 || !rs.cancelled {
		t.Fatalf("status %v, %d event(s), cancelled %v; want too_long, none, cancelled", st, len(events), rs.cancelled)
	}
}

func TestHandleNotify_BadBody(t *testing.T) {
	if st, _ := runNotify(t, 0, nil); st != protocol.NotifyStatus_BadBody {
		t.Errorf("no stream: status %v, want bad_body", st)
	}
	if st, _ := runNotify(t, 5, &fakeRecv{data: []byte{0xff}}); st != protocol.NotifyStatus_BadBody {
		t.Errorf("undecodable body: status %v, want bad_body", st)
	}
	if st, _ := runNotify(t, 5, &fakeRecv{data: notifyBodyBytes(t, "", "\xff")}); st != protocol.NotifyStatus_BadBody {
		t.Errorf("invalid UTF-8: status %v, want bad_body", st)
	}
}

// A notify whose body never arrives waits off the receive loop: the next
// request on the same connection is answered first.
func TestNotifyBodyStallDoesNotBlockTheConnection(t *testing.T) {
	h := newTestHandler(t)
	conn := opFake(h, &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9812-1")})
	start := time.Now()
	h.Handle(conn, encodeTaskControlRequest(t, notifyRequest(1, 9))) // stream 9 never appears
	who := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_Whoami, RequestId: 2}}
	who.SetWhoami(protocol.WhoAmIRequest{})
	h.Handle(conn, encodeTaskControlRequest(t, who))
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("the second request waited %v behind the stalled notify", elapsed)
	}
	if len(conn.Sent()) != 1 {
		t.Fatalf("%d answer(s) before the notify's wait ended, want the whoami's alone", len(conn.Sent()))
	}
	waitNotifySent(t, conn, 2)
	if st := notifyStatusOf(t, conn.Sent()[1]); st != protocol.NotifyStatus_BadBody {
		t.Fatalf("stalled notify: status %v, want bad_body", st)
	}
}

func TestNotifyRingStampsEpochAndSeq(t *testing.T) {
	r := newNotifyRing(64)
	var got []protocol.NotifyEvent
	for i := 0; i < 3; i++ {
		got = append(got, r.record("", protocol.NotifyEvent{Ts: uint64(i), Origin: protocol.NotifyOrigin_External}))
	}
	for i, ev := range got {
		if ev.ServerEpoch == 0 || ev.ServerEpoch != got[0].ServerEpoch || ev.Seq != uint64(i+1) {
			t.Fatalf("event %d: epoch %d seq %d, want one non-zero epoch and seq %d", i, ev.ServerEpoch, ev.Seq, i+1)
		}
	}
	if other := newNotifyRing(64).record("", protocol.NotifyEvent{}); other.ServerEpoch == got[0].ServerEpoch {
		t.Fatal("a second ring (a restarted server) has the same epoch")
	}
	var replayed []protocol.NotifyEvent
	replayNotifications(r, topics.Notifications(), everyNotification, func(b []byte) error {
		var ev protocol.NotifyEvent
		if err := ev.DecodeExact(b); err != nil {
			return err
		}
		replayed = append(replayed, ev)
		return nil
	})
	if len(replayed) != 3 || replayed[2].Seq != 3 || replayed[2].ServerEpoch != got[0].ServerEpoch {
		t.Fatalf("replay = %+v, want the stamped events", replayed)
	}
}

// A client drops an event at or below the highest seq it has shown (L11), so
// the topic must deliver in seq order: a second emit may not publish while the
// first is still publishing, or its higher seq arrives first and the lower one
// is dropped as already shown.
func TestNotifyRingEmitPublishesInSeqOrder(t *testing.T) {
	r := newNotifyRing(8)
	var mu sync.Mutex
	var got []uint64
	add := func(ev protocol.NotifyEvent) {
		mu.Lock()
		got = append(got, ev.Seq)
		mu.Unlock()
	}
	inFirst, release, firstDone, secondDone := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		r.emit("", protocol.NotifyEvent{}, func(ev protocol.NotifyEvent) {
			close(inFirst)
			<-release
			add(ev)
		})
		close(firstDone)
	}()
	<-inFirst
	go func() {
		r.emit("", protocol.NotifyEvent{}, add)
		close(secondDone)
	}()
	time.Sleep(50 * time.Millisecond) // room for the second emit to overtake
	close(release)
	<-firstDone
	<-secondDone
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("published seqs = %v, want [1 2]", got)
	}
}

// The hook gets the identity the live leg stamped, so a duplicate seen in a
// chat can be told apart from one notification sent twice.
func TestHandleNotify_HookCarriesIdentity(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out.json")
	hook := filepath.Join(dir, "hook.sh")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ncat > "+testsh.Word(out)+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t)
	h.NotifyHook = hookCmd(t, hook)
	h.OnNotify = func(_ string, ev protocol.NotifyEvent) protocol.NotifyEvent {
		ev.ServerEpoch, ev.Seq = 7, 12
		return ev
	}
	conn := opFake(h, &fakeConn{id: objproto.MustParseConnectionID("ws:127.0.0.1:9811-1"),
		recvByID: map[trsf.StreamID]trsf.ReceiveStream{5: &fakeRecv{data: notifyBodyBytes(t, "", "x")}}})
	h.Handle(conn, encodeTaskControlRequest(t, notifyRequest(3, 5)))
	waitNotifySent(t, conn, 1)
	deadline := time.Now().Add(3 * time.Second)
	var got []byte
	for time.Now().Before(deadline) {
		if got, _ = os.ReadFile(out); len(got) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(string(got), `"server_epoch":"7"`) || !strings.Contains(string(got), `"seq":12`) {
		t.Fatalf("hook stdin = %s, want server_epoch \"7\" and seq 12", got)
	}
}
