package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// wantedFixture: task 0x01 has two pending bits and a rejected one, task 0x02
// only an approved one.
func wantedFixture() (*protocol.ListResultBody, listWanted) {
	var a, b protocol.TaskInfo
	a.Id.Id[0], b.Id.Id[0] = 1, 2
	a.Status, b.Status = protocol.TaskStatus_Running, protocol.TaskStatus_Running
	rows := []protocol.CapsRequestRow{
		capsRow(1, protocol.Capability_FileRead, protocol.CapsRequestState_Pending, time.Time{}),
		capsRow(1, protocol.Capability_Notify, protocol.CapsRequestState_Pending, time.Time{}),
		capsRow(1, protocol.Capability_HostLog, protocol.CapsRequestState_Rejected, time.Unix(1, 0)),
		capsRow(2, protocol.Capability_Spawn, protocol.CapsRequestState_Approved, time.Unix(1, 0)),
	}
	return &protocol.ListResultBody{Tasks: []protocol.TaskInfo{a, b}}, listWanted{bits: CapsRequestWanted(rows)}
}

// wanted= names a task's pending bits and only those; a task with none
// pending (only decided entries) prints no wanted=, on every human form.
func TestLsWantedNamesPendingBitsOnly(t *testing.T) {
	lr, w := wantedFixture()
	forms := map[string]func(*bytes.Buffer){
		"flat":    func(b *bytes.Buffer) { renderList(lr, w, b) },
		"tree":    func(b *bytes.Buffer) { renderListTree(lr, w, b) },
		"ordered": func(b *bytes.Buffer) { renderListOrdered(lr, w, b, OrderState, time.Unix(2, 0)) },
	}
	for name, render := range forms {
		var b bytes.Buffer
		render(&b)
		var one, two string
		for _, l := range strings.Split(b.String(), "\n") {
			switch {
			case strings.Contains(l, "01000000000000000000000000000000"):
				one = l
			case strings.Contains(l, "02000000000000000000000000000000"):
				two = l
			}
		}
		if !strings.Contains(one, "  wanted=file_read,notify") || strings.Contains(one, "host_log") {
			t.Errorf("%s: task 1 row: %q", name, one)
		}
		if two == "" || strings.Contains(two, "wanted=") {
			t.Errorf("%s: task 2 row (nothing pending): %q", name, two)
		}
		if strings.Contains(b.String(), "wanted: unknown") {
			t.Errorf("%s: read list reported as unknown:\n%s", name, b.String())
		}
	}
}

// A list that could not be read makes every row's missing wanted= "unknown",
// and the human forms say so on their last line.
func TestLsWantedUnknownWhenListFails(t *testing.T) {
	lr, _ := wantedFixture()
	w := listWanted{err: errors.New("boom")}
	var b bytes.Buffer
	renderList(lr, w, &b)
	if !strings.Contains(b.String(), "wanted: unknown, the caps-request list was not read (boom)") || strings.Contains(b.String(), "wanted=") {
		t.Errorf("flat:\n%s", b.String())
	}
}

// ls --json carries wanted on every row: the pending names, [] for none,
// null (and caps_requests_err) when the list was not read.
func TestLsJSONWanted(t *testing.T) {
	lr, w := wantedFixture()
	decode := func(w listWanted) map[string]any {
		var b bytes.Buffer
		renderListJSON(lr, w, &b)
		var doc map[string]any
		if err := json.Unmarshal(b.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	doc := decode(w)
	tasks := doc["tasks"].([]any)
	if got := tasks[0].(map[string]any)["wanted"]; len(got.([]any)) != 2 || got.([]any)[0] != "file_read" || got.([]any)[1] != "notify" {
		t.Errorf("task 1 wanted: %v", got)
	}
	if got, ok := tasks[1].(map[string]any)["wanted"]; !ok || len(got.([]any)) != 0 {
		t.Errorf("task 2 wanted: %v (present %v)", got, ok)
	}
	if _, ok := doc["caps_requests_err"]; ok {
		t.Errorf("caps_requests_err on a read list: %v", doc)
	}

	doc = decode(listWanted{err: errors.New("boom")})
	if _, ok := doc["tasks"].([]any)[0].(map[string]any)["wanted"]; ok {
		t.Errorf("wanted present though the list was not read: %v", doc)
	}
	if doc["caps_requests_err"] != "boom" {
		t.Errorf("caps_requests_err: %v", doc["caps_requests_err"])
	}
}
