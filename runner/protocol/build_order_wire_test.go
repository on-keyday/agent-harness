package protocol

import (
	"bytes"
	"testing"

	"github.com/on-keyday/agent-harness/buildinfo"
)

func testBuildOrder(count uint32, onTrunk bool) BuildOrder {
	var o BuildOrder
	o.SetStamped(true)
	o.SetOnTrunk(onTrunk)
	o.CommitCount = count
	o.CommitTime = 1789019639
	return o
}

// BuildOrder is 13 bytes: the flag byte, the count, the commit time.
func TestBuildOrderLayout(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    BuildOrder
		want []byte
	}{
		{"on the trunk", testBuildOrder(3974, true), []byte{0xc0, 0, 0, 0x0f, 0x86, 0, 0, 0, 0, 0x6a, 0xa2, 0x45, 0xf7}},
		{"off the trunk", testBuildOrder(3974, false), []byte{0x80, 0, 0, 0x0f, 0x86, 0, 0, 0, 0, 0x6a, 0xa2, 0x45, 0xf7}},
		{"not stamped", BuildOrder{}, make([]byte, 13)},
	} {
		raw := tc.o.MustAppend(nil)
		if !bytes.Equal(raw, tc.want) {
			t.Errorf("%s: encoded % x, want % x", tc.name, raw, tc.want)
		}
		var got BuildOrder
		if err := got.DecodeExact(raw); err != nil {
			t.Fatal(err)
		}
		if got.Stamped() != tc.o.Stamped() || got.OnTrunk() != tc.o.OnTrunk() || got.CommitCount != tc.o.CommitCount || got.CommitTime != tc.o.CommitTime {
			t.Errorf("%s: decoded %+v", tc.name, got)
		}
	}
}

func helloAt(t *testing.T, version uint8) RunnerHello {
	t.Helper()
	h := RunnerHello{Version: version, MaxTasks: 1}
	var b RunnerBuild
	b.SetRevision([]byte("abcd"))
	if !h.SetBuild(b) || !h.SetFeatures(RunnerFeatures{}) {
		t.Fatal("SetBuild / SetFeatures refused")
	}
	return h
}

// The order is the last thing in the hello, gated on version 4. A version-3
// hello -- every runner from before it -- has no place for one, decodes
// exactly as it did, and comes out with none; a version-4 hello is those same
// bytes (but for the version) plus the 13 at the END.
func TestRunnerHelloBuildOrderIsAppendedAtVersion4(t *testing.T) {
	v3 := helloAt(t, 3)
	if v3.SetBuildOrder(testBuildOrder(3974, true)) {
		t.Fatal("SetBuildOrder accepted on a version-3 hello: an old runner's shape would carry it")
	}
	v3raw := v3.MustAppend(nil)
	var got RunnerHello
	if err := got.DecodeExact(v3raw); err != nil {
		t.Fatalf("an old runner's hello: %v", err)
	}
	if got.BuildOrder() != nil {
		t.Fatalf("an old runner's hello came out with an order: %+v", got.BuildOrder())
	}

	v4 := helloAt(t, 4)
	// version 4 carries an order; one with none set does not encode.
	if _, err := v4.Append(nil); err == nil {
		t.Fatal("a version-4 hello with no build_order encoded")
	}
	if !v4.SetBuildOrder(testBuildOrder(3974, true)) {
		t.Fatal("SetBuildOrder refused on a version-4 hello")
	}
	v4raw := v4.MustAppend(nil)
	if len(v4raw) != len(v3raw)+13 {
		t.Fatalf("the order adds %d bytes to the hello, want 13", len(v4raw)-len(v3raw))
	}
	head := append([]byte{}, v4raw[:len(v3raw)]...)
	for i := range head {
		if head[i] != v3raw[i] {
			if head[i] != 4 || v3raw[i] != 3 {
				t.Fatalf("byte %d differs (%#x / %#x): something besides the version moved", i, head[i], v3raw[i])
			}
		}
	}
	if want := testBuildOrder(3974, true); !bytes.Equal(v4raw[len(v3raw):], want.MustAppend(nil)) {
		t.Fatalf("the hello does not end with the order: % x", v4raw[len(v3raw):])
	}
	got = RunnerHello{}
	if err := got.DecodeExact(v4raw); err != nil {
		t.Fatal(err)
	}
	if o := got.BuildOrder(); o == nil || !o.Stamped() || o.CommitCount != 3974 || !o.OnTrunk() || o.CommitTime != 1789019639 {
		t.Fatalf("hello build order: %+v", o)
	}
	if got.Build() == nil || got.Features() == nil {
		t.Fatal("the build and features before the order did not decode")
	}
}

func listingWithRunners(n int) ListResultBody {
	var lr ListResultBody
	for i := 0; i < n; i++ {
		var r RunnerInfo
		r.Id.Id[0] = byte(i + 1)
		r.SetHostname([]byte{byte('a' + i)})
		var b RunnerBuild
		b.SetRevision([]byte("abcd"))
		r.SetBuildReported(true)
		r.SetBuild(b)
		lr.Runners = append(lr.Runners, r)
	}
	lr.RunnersLen = uint16(n)
	var sb RunnerBuild
	sb.SetRevision([]byte("abcd"))
	lr.SetServerBuildPresent(true)
	lr.SetServerBuild(sb)
	return lr
}

// The listing's orders are the last thing in the body, behind a bit that was
// reserved. So a listing from a server of before them is exactly the bytes
// this side writes with none, and decodes with none; and one with them is
// those same bytes, the bit set, plus 13 per build at the END: no runner row
// moves.
func TestListBuildOrdersAreAppendedBehindAReservedBit(t *testing.T) {
	lr := listingWithRunners(2)
	without := lr.MustAppend(nil)
	var got ListResultBody
	if err := got.DecodeExact(without); err != nil {
		t.Fatal(err)
	}
	if got.BuildOrdersPresent() || got.ServerBuildOrder() != nil || got.RunnerBuildOrders() != nil {
		t.Fatal("a listing with no orders decoded with some")
	}

	lr.SetBuildOrdersPresent(true)
	if !lr.SetServerBuildOrder(testBuildOrder(100, true)) || !lr.SetRunnerBuildOrders([]BuildOrder{testBuildOrder(97, true), {}}) {
		t.Fatal("setting the orders refused")
	}
	with := lr.MustAppend(nil)
	if len(with) != len(without)+13*3 {
		t.Fatalf("the orders add %d bytes, want %d", len(with)-len(without), 13*3)
	}
	differ := 0
	for i := range without {
		if without[i] != with[i] {
			differ++
			if without[i]^with[i] != 0x08 {
				t.Fatalf("byte %d differs by %#x, want only the presence bit 0x08", i, without[i]^with[i])
			}
		}
	}
	if differ != 1 {
		t.Fatalf("%d bytes of the old shape changed, want exactly the flag byte", differ)
	}
	got = ListResultBody{}
	if err := got.DecodeExact(with); err != nil {
		t.Fatal(err)
	}
	if o := got.ServerBuildOrder(); o == nil || o.CommitCount != 100 || !o.OnTrunk() {
		t.Fatalf("server order: %+v", o)
	}
	orders := got.RunnerBuildOrders()
	if orders == nil || len(*orders) != 2 || (*orders)[0].CommitCount != 97 || !(*orders)[0].Stamped() || (*orders)[1].Stamped() {
		t.Fatalf("runner orders: %+v", orders)
	}
	// One order per runner row: a mismatched count does not encode.
	lr.SetRunnerBuildOrders([]BuildOrder{testBuildOrder(97, true)})
	if _, err := lr.Append(nil); err == nil {
		t.Fatal("one order for two runners encoded")
	}
}

// WhoAmIResponse: the order sits behind a bit that was reserved, in front of
// the user the principal belongs to (all-zero owner, empty name: 17 bytes).
func TestWhoAmIServerOrderIsAppendedBehindAReservedBit(t *testing.T) {
	var w WhoAmIResponse
	w.SetServerRevision([]byte("abcd"))
	w.SetServerDirty(true)
	without := w.MustAppend(nil)

	var got WhoAmIResponse
	if err := got.DecodeExact(without); err != nil {
		t.Fatal(err)
	}
	if got.ServerOrderPresent() || got.ServerOrder() != nil {
		t.Fatalf("a response with no order decoded with one: %+v", got.ServerOrder())
	}

	w.SetServerOrderPresent(true)
	if !w.SetServerOrder(testBuildOrder(3974, true)) {
		t.Fatal("SetServerOrder refused")
	}
	with := w.MustAppend(nil)
	if len(with) != len(without)+13 {
		t.Fatalf("the order adds %d bytes, want 13", len(with)-len(without))
	}
	const ownerTail = 17
	if tail := with[len(with)-ownerTail:]; !bytes.Equal(tail, make([]byte, ownerTail)) {
		t.Fatalf("the owner does not follow the order: %x", tail)
	}
	differ := 0
	for i := range without[:len(without)-ownerTail] {
		if without[i] != with[i] {
			differ++
			if without[i]^with[i] != 0x40 {
				t.Fatalf("byte %d differs by %#x, want only the presence bit 0x40", i, without[i]^with[i])
			}
		}
	}
	if differ != 1 {
		t.Fatalf("%d bytes of the old shape changed, want exactly the flag byte", differ)
	}
	got = WhoAmIResponse{}
	if err := got.DecodeExact(with); err != nil {
		t.Fatal(err)
	}
	if so := got.ServerOrder(); so == nil || so.CommitCount != 3974 || !so.OnTrunk() || so.CommitTime != 1789019639 {
		t.Fatalf("server order: %+v", so)
	}
}

// The stamp maps onto the wire once, for a runner's hello and the server's
// own row alike. A stamp with no order is sent as not stamped: nothing here
// derives one.
func TestBuildAndOrderFromStamp(t *testing.T) {
	const rev = "0123456789abcdef0123456789abcdef01234567"
	s := buildinfo.Stamp{Revision: rev, Modified: true, Time: "2026-09-10T05:53:59Z",
		Order: &buildinfo.Order{CommitCount: 3974, OnTrunk: true}}
	if b := BuildFromStamp(s); string(b.Revision) != rev || !b.Dirty() {
		t.Fatalf("build %+v", b)
	}
	if o := OrderFromStamp(s); !o.Stamped() || o.CommitCount != 3974 || !o.OnTrunk() || o.CommitTime != 1789019639 {
		t.Fatalf("order %+v", o)
	}
	if o := OrderFromStamp(buildinfo.Stamp{Revision: rev, Order: &buildinfo.Order{CommitCount: 3975}}); !o.Stamped() || o.OnTrunk() || o.CommitTime != 0 {
		t.Fatalf("off-trunk, no time: %+v", o)
	}
	// A revision and a time with no order (a shallow clone, a bare go build).
	if o := OrderFromStamp(buildinfo.Stamp{Revision: rev, Time: "2026-09-10T05:53:59Z"}); o != (BuildOrder{}) {
		t.Fatalf("a stamp with no order sent %+v", o)
	}
	if b := BuildFromStamp(buildinfo.Stamp{}); len(b.Revision) != 0 || b.Dirty() {
		t.Fatalf("an empty stamp: %+v", b)
	}
}
