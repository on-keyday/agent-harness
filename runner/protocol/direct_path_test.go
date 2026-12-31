package protocol

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func eightCandidates(t *testing.T) []PathCandidate {
	t.Helper()
	var out []PathCandidate
	for i := byte(0); i < MaxPathCandidates; i++ {
		c, ok := NewPathCandidate(CandidateKind_Local, netip.AddrPortFrom(netip.AddrFrom16([16]byte{0x20, 1, 0xd, 0xb8, 15: i + 1}), 50000))
		if b := c.MustAppend(nil); !ok || len(b) > 20 {
			t.Fatalf("a candidate of %d bytes, ok=%v; the design allows 20", len(b), ok)
		}
		out = append(out, c)
	}
	return out
}

func fullEnd(t *testing.T) PathEnd {
	e := PathEnd{ObserversAsked: MaxPathObservers, ObserversAnswered: MaxPathObservers, Ports: ObservedPorts_Changes}
	e.SetCandidates(eightCandidates(t))
	return e
}

// Every message that carries candidates or observers is one datagram, over udp
// too, with as many as may be named and the longest names beside them.
func TestDirectMessagesFit(t *testing.T) {
	offer := DirectOffer{Attempt: [16]byte{1}, End: fullEnd(t)}
	answer := DirectAnswer{Token: [16]byte{1}, End: fullEnd(t)}
	name := []byte(strings.Repeat("n", 253))

	var observers []PathObserver
	for i := 0; i < MaxPathObservers; i++ {
		o := PathObserver{Port: 1, Token: [16]byte{1}}
		o.SetHost(bytes.Repeat([]byte("o"), MaxObserverLen))
		observers = append(observers, o)
	}
	forward := RunnerOpenPortForwardRequest{Protocol: ForwardProtocol_Tcp}
	forward.SetRemoteHost(name)
	forward.SetBindAddr(name)
	forward.SetAgentProfile(bytes.Repeat([]byte("p"), 64))

	client := map[string]func(*TaskControlRequest){
		"file transfer": func(r *TaskControlRequest) {
			r.Header.Kind = TaskControlKind_OpenFileTransfer
			b := OpenFileTransferRequest{Route: DataPlaneRoute_Direct}
			b.SetRelPath(bytes.Repeat([]byte("p"), 512))
			b.SetDirectOfferPresent(true)
			b.SetDirectOffer(offer)
			r.SetOpenFileTransfer(b)
		},
		"listing": func(r *TaskControlRequest) {
			r.Header.Kind = TaskControlKind_ListFiles
			b := ListFilesRequest{Route: DataPlaneRoute_Direct}
			b.SetDirectOfferPresent(true)
			b.SetRelPath(bytes.Repeat([]byte("p"), 512))
			b.SetDirectOffer(offer)
			r.SetListFiles(b)
		},
		"forward": func(r *TaskControlRequest) {
			r.Header.Kind = TaskControlKind_RegisterPortForward
			b := RegisterPortForwardRequest{Route: DataPlaneRoute_Direct}
			b.SetBindAddr(name)
			b.SetTargetHost(name)
			b.SetDirectOfferPresent(true)
			b.SetDirectOffer(offer)
			r.SetRegisterPortForward(b)
		},
		"reach": func(r *TaskControlRequest) {
			r.Header.Kind = TaskControlKind_RunnerReach
			r.SetRunnerReach(RunnerReachRequest{Offer: offer})
		},
	}
	for what, fill := range client {
		var r TaskControlRequest
		fill(&r)
		checkFits(t, what, r.MustAppend([]byte{0}))
		var back TaskControlRequest
		if err := back.DecodeExact(r.MustAppend(nil)); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}

	toClient := map[string]func(*TaskControlResponse){
		"prepared": func(r *TaskControlResponse) {
			r.Kind = TaskControlKind_PrepareDirect
			b := PrepareDirectResponse{}
			b.SetObservers(observers)
			r.SetPrepareDirect(b)
		},
		"file transfer": func(r *TaskControlResponse) {
			r.Kind = TaskControlKind_OpenFileTransfer
			r.SetOpenFileTransfer(OpenFileTransferResponse{Direct: answer})
		},
		"listing": func(r *TaskControlResponse) {
			r.Kind = TaskControlKind_ListFiles
			r.SetListFiles(ListFilesResponse{Direct: answer})
		},
		"forward": func(r *TaskControlResponse) {
			r.Kind = TaskControlKind_RegisterPortForward
			r.SetRegisterPortForward(RegisterPortForwardResponse{Direct: answer})
		},
		"reach": func(r *TaskControlResponse) {
			r.Kind = TaskControlKind_RunnerReach
			r.SetRunnerReach(RunnerReachResponse{Direct: answer})
		},
	}
	for what, fill := range toClient {
		var r TaskControlResponse
		fill(&r)
		checkFits(t, what+" answer", r.MustAppend([]byte{0}))
	}

	authorize := AuthorizeDataPlaneRequest{Grant: DataPlaneGrant{Kind: TaskControlKind_RegisterPortForward}}
	authorize.Grant.SetForward(forward)
	authorize.SetDirectOfferPresent(true)
	authorize.SetDirectOffer(offer)
	gather := GatherCandidatesRequest{}
	gather.SetObservers(observers)
	toRunner := map[string]func(*RunnerRequest){
		"authorize": func(r *RunnerRequest) {
			r.Kind = RunnerRequestType_AuthorizeDataPlane
			r.SetAuthorizeDataPlane(authorize)
		},
		"gather": func(r *RunnerRequest) {
			r.Kind = RunnerRequestType_GatherCandidates
			r.SetGatherCandidates(gather)
		},
		"check": func(r *RunnerRequest) {
			r.Kind = RunnerRequestType_CheckPaths
			r.SetCheckPaths(CheckPathsRequest{Offer: offer})
		},
	}
	for what, fill := range toRunner {
		var r RunnerRequest
		fill(&r)
		checkFits(t, what, r.MustAppend([]byte{0}))
	}
}

func checkFits(t *testing.T, what string, b []byte) {
	t.Helper()
	if err := CheckControlMessage("udp", 1170, len(b)); err != nil {
		t.Errorf("%s: %v", what, err)
	}
}

// The presence bits stand where every earlier client and server wrote zero: a
// message without an offer has the bytes it always had, and one from before
// decodes as one without.
func TestNoOfferIsTheOldBytes(t *testing.T) {
	lf := ListFilesRequest{TaskId: TaskID{Id: [16]byte{7}}, Route: DataPlaneRoute_Direct}
	lf.SetRelPath([]byte("ab"))
	want := append(append([]byte{}, lf.TaskId.MustAppend(nil)...), 0, 2, 'a', 'b', byte(DataPlaneRoute_Direct))
	if got := lf.MustAppend(nil); !bytes.Equal(got, want) {
		t.Fatalf("listing %x, was %x", got, want)
	}
	var back ListFilesRequest
	if err := back.DecodeExact(want); err != nil || back.DirectOfferPresent() || back.DirectOffer() != nil || string(back.RelPath) != "ab" {
		t.Fatalf("%v, %+v", err, back)
	}

	az := AuthorizeDataPlaneRequest{SlotId: 0x0102, Grant: DataPlaneGrant{Kind: TaskControlKind_ListFiles}}
	az.SetMtu(16384)
	want = append([]byte{1, 2, 0x40, 0}, az.PunchTarget.MustAppend(nil)...)
	want = append(want, az.Grant.MustAppend(nil)...)
	if got := az.MustAppend(nil); !bytes.Equal(got, want) {
		t.Fatalf("authorize %x, was %x", got, want)
	}
	var ar AuthorizeDataPlaneResponse
	if err := ar.DecodeExact([]byte{byte(AuthorizeDataPlaneStatus_Ok), 1, 2}); err != nil || ar.Direct() != nil {
		t.Fatalf("an old runner's answer: %v %+v", err, ar)
	}
}

func TestUsablePathAddress(t *testing.T) {
	for addr, want := range map[string]bool{
		"192.0.2.1:5":          true,
		"10.0.0.1:5":           true,
		"[2001:db8::1]:5":      true,
		"[fd00::1]:5":          true,
		"[::ffff:10.0.0.1]:5":  true,
		"192.0.2.1:0":          false,
		"127.0.0.1:5":          false,
		"[::1]:5":              false,
		"[::ffff:127.0.0.1]:5": false,
		"169.254.1.1:5":        false,
		"[fe80::1]:5":          false,
		"224.0.0.1:5":          false,
		"[ff02::1]:5":          false,
		"0.0.0.0:5":            false,
		"[::]:5":               false,
		"255.255.255.255:5":    false,
	} {
		ap := netip.MustParseAddrPort(addr)
		if got := UsablePathAddress(ap); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
		if _, ok := NewPathCandidate(CandidateKind_Observed, ap); ok != want {
			t.Errorf("%s offered: %v, want %v", addr, ok, want)
		}
	}
}

// What the other end names is looked at again on arrival, and no more of it is
// taken than one end may name.
func TestReceivedCandidatesAreFiltered(t *testing.T) {
	raw := func(s string) PathCandidate {
		ap := netip.MustParseAddrPort(s)
		c := PathCandidate{Port: ap.Port()}
		c.SetIp(ap.Addr().AsSlice())
		return c
	}
	var e PathEnd
	cs := []PathCandidate{raw("127.0.0.1:9"), raw("192.0.2.1:9"), raw("192.0.2.1:9"), raw("[::ffff:192.0.2.1]:9"), raw("224.0.0.1:9")}
	for i := byte(2); i < 20; i++ {
		cs = append(cs, raw(netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 2, i}), 9).String()))
	}
	e.SetCandidates(cs)
	got := e.Usable()
	if len(got) != MaxPathCandidates || got[0].AddrPort() != netip.MustParseAddrPort("192.0.2.1:9") || got[1].AddrPort() != netip.MustParseAddrPort("192.0.2.2:9") {
		t.Fatalf("%d taken: %v", len(got), got)
	}
}

func TestParseObserver(t *testing.T) {
	for s, want := range map[string]string{
		"relay.example:8540": "relay.example", "192.0.2.1:1": "192.0.2.1", "[2001:db8::1]:65535": "2001:db8::1",
		"": "", "host": "", ":8540": "", "host:0": "", "host:65536": "", "host:x": "", "host:": "", "0.0.0.0:8540": "", "[::]:8540": "",
		"udp:host:1": "", "a b:1": "", "host:99999999999999999999999": "", strings.Repeat("h", 200) + ":1": "",
	} {
		host, port, err := ParseObserver(s)
		if host != want || (err == nil) != (want != "") || (port == 0) != (want == "") {
			t.Errorf("%q: %q %d %v, want %q", s, host, port, err, want)
		}
	}
}

func TestPathRTT(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "0ms", 300 * time.Microsecond: "0.3ms", 2 * time.Millisecond: "2ms", 9900 * time.Microsecond: "9.9ms", 41400 * time.Microsecond: "41ms"} {
		if got := PathRTT(d); got != want {
			t.Errorf("%v: %s, want %s", d, got, want)
		}
	}
}
