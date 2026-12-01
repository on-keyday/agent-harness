package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// fakeNotifySend records what sendNotify would put on the wire and answers
// with status.
type fakeNotifySend struct {
	req     *protocol.TaskControlRequest
	payload []byte
	calls   int
	status  protocol.NotifyStatus
}

func (f *fakeNotifySend) send(_ context.Context, build func(uint64) (*protocol.TaskControlRequest, error), payload []byte) (TaskControlResult, error) {
	f.calls++
	req, err := build(42)
	if err != nil {
		return TaskControlResult{}, err
	}
	f.req, f.payload = req, payload
	resp := &protocol.TaskControlResponse{Kind: protocol.TaskControlKind_Notify}
	resp.SetNotify(protocol.NotifyResponse{Status: f.status})
	return TaskControlResult{Resp: resp}, nil
}

// The request carries the level and the body's stream, no identity, whatever
// the environment says: the server derives it from the principal (spec
// 2026-10-19-task-progress D6).
func TestNotifyRequestCarriesOnlyLevelAndStream(t *testing.T) {
	t.Setenv("HARNESS_TASK_ID", "0f0d4dd6")
	f := &fakeNotifySend{status: protocol.NotifyStatus_Accepted}
	if err := sendNotify(context.Background(), f.send, "warn", "title", "body", io.Discard); err != nil {
		t.Fatal(err)
	}
	nr := f.req.Notify()
	if nr == nil || nr.Level != protocol.NotifyLevel_Warn || nr.PayloadStreamId != 42 {
		t.Fatalf("request = %+v", nr)
	}
}

func TestNotifySendsTheBodyWhole(t *testing.T) {
	text := strings.Repeat("あ", protocol.NotifyTextMax-1) + "\n"
	f := &fakeNotifySend{status: protocol.NotifyStatus_Accepted}
	var errOut bytes.Buffer
	if err := sendNotify(context.Background(), f.send, "info", "t", text, &errOut); err != nil {
		t.Fatal(err)
	}
	var body protocol.NotifyBody
	if err := body.DecodeExact(f.payload); err != nil {
		t.Fatal(err)
	}
	if string(body.Text) != text || string(body.Title) != "t" || errOut.Len() != 0 {
		t.Fatalf("body text %d bytes (want %d), title %q, notes %q", len(body.Text), len(text), body.Title, errOut.String())
	}
}

func TestNotifyPrecheckCountsCodePoints(t *testing.T) {
	for _, c := range []struct{ title, text, want string }{
		{"", strings.Repeat("a", protocol.NotifyTextMax+1), "notify: text is 4001 characters; the limit is 4000"},
		{strings.Repeat("a", protocol.NotifyTitleMax+1), "x", "notify: title is 257 characters; the limit is 256"},
	} {
		f := &fakeNotifySend{}
		err := sendNotify(context.Background(), f.send, "info", c.title, c.text, io.Discard)
		if err == nil || err.Error() != c.want || f.calls != 0 {
			t.Errorf("err %v, %d send(s); want %q and no send", err, f.calls, c.want)
		}
	}
	f := &fakeNotifySend{status: protocol.NotifyStatus_Accepted}
	if err := sendNotify(context.Background(), f.send, "info", "", strings.Repeat("😀", protocol.NotifyTextMax), io.Discard); err != nil {
		t.Errorf("4000 four-byte characters refused: %v", err)
	}
}

func TestNotifyServerRefusalsReported(t *testing.T) {
	for st, want := range map[protocol.NotifyStatus]string{
		protocol.NotifyStatus_TooLong: "past its limit",
		protocol.NotifyStatus_BadBody: "could not read",
	} {
		f := &fakeNotifySend{status: st}
		err := sendNotify(context.Background(), f.send, "info", "", "x", io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err %v, want one containing %q", st, err, want)
		}
	}
}
