package protocol

import (
	"strings"
	"testing"
)

func TestCheckNotifyBodyLimits(t *testing.T) {
	cases := []struct {
		name        string
		title, text string
		st          NotifyStatus
		field       string
		count       int
	}{
		{"4000 four-byte characters", "", strings.Repeat("😀", 4000), NotifyStatus_Accepted, "", 0},
		{"4001 characters", "", strings.Repeat("a", 4001), NotifyStatus_TooLong, "text", 4001},
		{"256-character title", strings.Repeat("あ", 256), "x", NotifyStatus_Accepted, "", 0},
		{"257-character title", strings.Repeat("a", 257), "x", NotifyStatus_TooLong, "title", 257},
		{"invalid UTF-8 text", "", "\xff", NotifyStatus_BadBody, "text", 0},
		{"invalid UTF-8 title", "\xff", "x", NotifyStatus_BadBody, "title", 0},
	}
	for _, c := range cases {
		st, field, count := CheckNotifyBody([]byte(c.title), []byte(c.text))
		if st != c.st || field != c.field || count != c.count {
			t.Errorf("%s: CheckNotifyBody = %v %q %d, want %v %q %d", c.name, st, field, count, c.st, c.field, c.count)
		}
	}
}

func TestNotifyBodyBoundFitsU16(t *testing.T) {
	if 4*NotifyTextMax > 0xffff || 4*NotifyTitleMax > 0xffff {
		t.Fatalf("a limit's UTF-8 size exceeds u16: text %d, title %d", 4*NotifyTextMax, 4*NotifyTitleMax)
	}
	var b NotifyBody
	b.SetTitle([]byte(strings.Repeat("😀", NotifyTitleMax)))
	b.SetText([]byte(strings.Repeat("😀", NotifyTextMax)))
	enc, err := b.EncodeCopy(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(enc) > NotifyBodyMax {
		t.Errorf("the largest body encodes to %d bytes, over NotifyBodyMax %d", len(enc), NotifyBodyMax)
	}
	var got NotifyBody
	if err := got.DecodeExact(enc); err != nil {
		t.Fatal(err)
	}
	if string(got.Text) != string(b.Text) || string(got.Title) != string(b.Title) {
		t.Error("the body did not round-trip")
	}
}

func TestNotifyEventIdentityRoundTrip(t *testing.T) {
	ev := NotifyEvent{Ts: 1, Level: NotifyLevel_Warn, Origin: NotifyOrigin_Worker, ServerEpoch: 7, Seq: 9}
	var w WorkerInfo
	w.SetTaskId([]byte("ab"))
	ev.SetWorker(w)
	ev.SetText([]byte("hi"))
	enc, err := ev.EncodeCopy(nil)
	if err != nil {
		t.Fatal(err)
	}
	var got NotifyEvent
	if err := got.DecodeExact(enc); err != nil {
		t.Fatal(err)
	}
	if got.ServerEpoch != 7 || got.Seq != 9 || string(got.Text) != "hi" || got.Worker() == nil {
		t.Errorf("round-trip = %+v", got)
	}
}
