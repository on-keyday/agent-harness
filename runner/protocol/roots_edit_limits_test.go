package protocol

import (
	"strings"
	"testing"
)

// The request to a runner and its answer are one datagram each at the bounds
// (runner roots edit spec §5); 1170 bytes is what a fresh udp path holds.
func TestRootsEditMessagesFitOneDatagram(t *testing.T) {
	const budget = 1170
	fits := func(name string, body []byte) {
		if err := CheckControlMessage("udp", budget, len(body)+1); err != nil { // + the AppKind byte
			t.Errorf("%s: %v", name, err)
		}
	}
	e := RootsEdit{Op: RootsEditOp_AddRoot}
	e.SetPath([]byte("/" + strings.Repeat("p", MaxRootsEditPathLen-1)))
	er := EditRootsRequest{RequestId: ^uint32(0), Edit: e}
	er.SetBy([]byte(strings.Repeat("b", 64)))
	req := RunnerRequest{Kind: RunnerRequestType_EditRoots}
	req.SetEditRoots(er)
	fits("request", req.MustAppend(nil))

	tc := TaskControlRequest{Header: TaskControlRequestHeader{Kind: TaskControlKind_RunnerRootsEdit}}
	c := RunnerRootsEditRequest{Edit: e}
	c.SetTarget([]byte(strings.Repeat("l", 64)))
	tc.SetRunnerRootsEdit(c)
	fits("client request", tc.MustAppend(nil))

	for name, res := range map[string]RootsEditResult{
		"done":    func() (r RootsEditResult) { r.SetPath(e.Path); return }(),
		"refusal": func() (r RootsEditResult) { r.SetMessage([]byte(strings.Repeat("m", MaxRootsEditMessageLen))); return }(),
	} {
		m := RunnerMessage{Kind: RunnerMessageType_RootsEdited}
		m.SetRootsEdited(RootsEdited{RequestId: ^uint32(0), Result: res})
		fits("answer, "+name, m.MustAppend(nil))
	}
}
