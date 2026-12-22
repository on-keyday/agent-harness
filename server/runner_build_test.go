package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func testRunnerBuild(rev string, dirty bool) *protocol.RunnerBuild {
	var b protocol.RunnerBuild
	b.SetRevision([]byte(rev))
	b.SetDirty(dirty)
	return &b
}

// decodeHelloAsServer is the path the gate takes: a PskAuthRequest decoded
// exactly, then its RunnerAuth's hello.
func decodeHelloAsServer(t *testing.T, hello protocol.RunnerHello) protocol.RunnerHello {
	t.Helper()
	req := protocol.PskAuthRequest{Role: protocol.AuthRole_Runner}
	if !req.SetRunnerAuth(protocol.RunnerAuth{Hello: hello}) {
		t.Fatal("SetRunnerAuth failed")
	}
	raw, err := req.Append(nil)
	if err != nil {
		t.Fatal(err)
	}
	var got protocol.PskAuthRequest
	if err := got.DecodeExact(raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return got.RunnerAuth().Hello
}

// A runner's build rides its hello to the registry and out on RunnerInfo; a
// runner from before it (version 1, no build) still registers, and reads as
// unreported rather than as an empty revision. The second half is the
// registration path's transition rule (roots-file spec D5): a new server keeps
// registering old runners.
func TestRunnerBuildFromHelloToRunnerInfo(t *testing.T) {
	v2 := protocol.RunnerHello{Version: 2, MaxTasks: 1}
	if !v2.SetBuild(*testRunnerBuild("0123456789abcdef0123456789abcdef01234567", true)) {
		t.Fatal("SetBuild refused on a version-2 hello")
	}
	v1 := protocol.RunnerHello{Version: 1, MaxTasks: 1}
	if v1.SetBuild(*testRunnerBuild("x", false)) {
		t.Fatal("SetBuild accepted on a version-1 hello: an old runner's shape would carry it")
	}

	cid := tcid("ws:127.0.0.1:8539-1")
	conn := &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-1")}
	for _, tc := range []struct {
		name     string
		hello    protocol.RunnerHello
		reported bool
		rev      string
		dirty    bool
	}{
		{"a runner that reports its build", v2, true, "0123456789abcdef0123456789abcdef01234567", true},
		{"a runner from before the field", v1, false, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := runnerEntryFromHello(cid, decodeHelloAsServer(t, tc.hello), 1, time.Now())
			e.Conn = conn
			info := toRunnerInfo(*e)
			if info.BuildReported() != tc.reported {
				t.Fatalf("build_reported = %t, want %t", info.BuildReported(), tc.reported)
			}
			b := info.Build()
			if !tc.reported {
				if b != nil || e.Build != nil {
					t.Fatalf("an unreported build came out as %+v / %+v", b, e.Build)
				}
				return
			}
			if b == nil || string(b.Revision) != tc.rev || b.Dirty() != tc.dirty {
				t.Fatalf("build = %+v, want %s dirty=%t", b, tc.rev, tc.dirty)
			}
		})
	}
}

func testBuildOrder(count uint32, onTrunk bool) protocol.BuildOrder {
	var o protocol.BuildOrder
	o.SetStamped(true)
	o.SetOnTrunk(onTrunk)
	o.CommitCount = count
	o.CommitTime = 1789019639
	return o
}

// A runner's build order rides its hello to the registry, through the gate's
// exact decode. A version-3 runner -- one from before the order -- registers
// as it did and its entry has none; so does a version-4 runner whose build
// was not stamped with one.
func TestRunnerBuildOrderFromHelloToTheRegistry(t *testing.T) {
	hello := func(version uint8, o *protocol.BuildOrder) protocol.RunnerHello {
		h := protocol.RunnerHello{Version: version, MaxTasks: 1}
		if !h.SetBuild(*testRunnerBuild("0123456789abcdef0123456789abcdef01234567", false)) || !h.SetFeatures(protocol.RunnerFeatures{}) {
			t.Fatal("SetBuild / SetFeatures refused")
		}
		if o != nil && !h.SetBuildOrder(*o) {
			t.Fatal("SetBuildOrder refused")
		}
		return h
	}
	stamped, unstamped := testBuildOrder(3974, true), protocol.BuildOrder{}
	cid := tcid("ws:127.0.0.1:8539-1")
	for _, tc := range []struct {
		name    string
		hello   protocol.RunnerHello
		carried bool
		stamped bool
	}{
		{"a runner stamped with its order", hello(4, &stamped), true, true},
		{"a runner not stamped with one", hello(4, &unstamped), true, false},
		{"a runner from before the order", hello(3, nil), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := runnerEntryFromHello(cid, decodeHelloAsServer(t, tc.hello), 1, time.Now())
			if e.Build == nil {
				t.Fatal("the build did not reach the entry")
			}
			if (e.BuildOrder != nil) != tc.carried {
				t.Fatalf("entry order = %+v, want carried=%t", e.BuildOrder, tc.carried)
			}
			if tc.carried && e.BuildOrder.Stamped() != tc.stamped {
				t.Fatalf("entry order stamped = %t, want %t", e.BuildOrder.Stamped(), tc.stamped)
			}
			if tc.stamped && (e.BuildOrder.CommitCount != 3974 || !e.BuildOrder.OnTrunk() || e.BuildOrder.CommitTime != 1789019639) {
				t.Fatalf("entry order = %+v", e.BuildOrder)
			}
		})
	}
}
