package hoststats

import (
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestParseProcStat(t *testing.T) {
	const s = "cpu  30 0 30 300 30 3 3 3 9 0\n" +
		"cpu0 10 1 10 100 20 1 2 3 5 1\n" +
		"cpu2 1 0 1 8\n" +
		"intr 4681015163 27 0 0\nctxt 5\n"
	got, ok := parseProcStat(s)
	// guest (5) and guest_nice (1) are inside user and nice; the sum line is
	// left out; an offline cpu1 leaves a gap in the numbers.
	want := []cpuTimes{{id: 0, busy: 27, total: 147}, {id: 2, busy: 2, total: 10}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v %v, want %+v", got, ok, want)
	}
	for _, bad := range []string{"", "intr 5\n", "cpu 1 2 3 4\n", "cpu0 1 2\n", "cpu0 1 x 3 4 5\n"} {
		if got, ok := parseProcStat(bad); ok {
			t.Errorf("%q parsed as %+v", bad, got)
		}
	}
}

func TestCPUPercents(t *testing.T) {
	c := func(id int, busy, total uint64) cpuTimes { return cpuTimes{id, busy, total} }
	big := make([]cpuTimes, MaxCPUs+1)
	bigger := make([]cpuTimes, MaxCPUs+1)
	for i := range big {
		big[i], bigger[i] = c(i, 1, 1), c(i, 2, 3)
	}
	cases := []struct {
		name      string
		prev, cur []cpuTimes
		want      []uint8
	}{
		{"idle, a third, all of it", []cpuTimes{c(0, 5, 10), c(1, 5, 10), c(2, 5, 10)}, []cpuTimes{c(0, 5, 40), c(1, 15, 40), c(2, 35, 40)}, []uint8{0, 33, 100}},
		{"busy went back", []cpuTimes{c(0, 5, 10)}, []cpuTimes{c(0, 4, 40)}, []uint8{0}},
		{"busy past the total", []cpuTimes{c(0, 5, 10)}, []cpuTimes{c(0, 50, 40)}, []uint8{100}},
		{"the most there may be", big[1:], bigger[1:], nil},
		{"one more", big, bigger, nil},
		{"first read", nil, []cpuTimes{c(0, 5, 10)}, nil},
		{"unreadable now", []cpuTimes{c(0, 5, 10)}, nil, nil},
		{"a CPU came online", []cpuTimes{c(0, 5, 10)}, []cpuTimes{c(0, 6, 20), c(1, 6, 20)}, nil},
		{"another CPU in its place", []cpuTimes{c(1, 5, 10)}, []cpuTimes{c(2, 6, 20)}, nil},
		{"counters that never move", []cpuTimes{c(0, 0, 0)}, []cpuTimes{c(0, 0, 0)}, nil},
	}
	for _, k := range cases {
		got, ok := cpuPercents(k.prev, k.cur)
		if k.name == "the most there may be" {
			if !ok || len(got) != MaxCPUs {
				t.Errorf("%s: %d CPUs, %v", k.name, len(got), ok)
			}
			continue
		}
		if ok != (k.want != nil) || !reflect.DeepEqual(got, k.want) {
			t.Errorf("%s: got %v %v, want %v", k.name, got, ok, k.want)
		}
	}
}

// The first answer comes minCPUInterval after the sampler was made, a repeated
// question soon after gets the same answer rather than one over milliseconds,
// and a failed read ends the answer and starts over.
func TestCPUSampler(t *testing.T) {
	now := time.Unix(1000, 0)
	var busy, total uint64 = 100, 1000
	readable := true
	s := newCPUSampler(func() ([]cpuTimes, bool) { return []cpuTimes{{0, busy, total}}, readable }, func() time.Time { return now })
	step := func(d time.Duration, b uint64) {
		now = now.Add(d)
		busy, total = busy+b, total+uint64(d/time.Millisecond)
	}
	if u, ok := s.Usage(); ok {
		t.Fatalf("an answer before a second read: %+v", u)
	}
	step(minCPUInterval-time.Millisecond, 1)
	if _, ok := s.Usage(); ok {
		t.Fatal("an answer over less than minCPUInterval")
	}
	step(time.Millisecond, 1249)
	u, ok := s.Usage()
	if !ok || u.IntervalMs != 5000 || !reflect.DeepEqual(u.Percent, []uint8{25}) {
		t.Fatalf("first answer %+v %v, want 25%% over 5000 ms", u, ok)
	}
	step(time.Second, 1000)
	if u, ok := s.Usage(); !ok || u.Percent[0] != 25 {
		t.Fatalf("asked again a second later: %+v %v, want the same 25%%", u, ok)
	}
	step(29*time.Second, 0)
	if u, ok := s.Usage(); !ok || u.IntervalMs != 30000 || u.Percent[0] != 3 {
		t.Fatalf("next interval %+v %v, want 3%% over 30000 ms", u, ok)
	}
	readable = false
	step(30*time.Second, 0)
	if _, ok := s.Usage(); ok {
		t.Fatal("an answer from an unreadable counter")
	}
	readable = true
	step(30*time.Second, 0)
	if _, ok := s.Usage(); ok {
		t.Fatal("an answer with only one read since the failure")
	}
	step(30*time.Second, 0)
	if u, ok := s.Usage(); !ok || u.Percent[0] != 0 {
		t.Fatalf("an idle CPU is 0%%, not absent: %+v %v", u, ok)
	}
	if _, ok := newCPUSampler(nil, time.Now).Usage(); ok {
		t.Fatal("an answer on an OS without counters")
	}
}

// The real counters of this machine: one entry per CPU, moving, and a CPU kept
// busy reads busier than idle.
func TestCPUTimesThisMachine(t *testing.T) {
	if current.cpu == nil {
		t.Skipf("no CPU counters on %s", runtime.GOOS)
	}
	a, ok := current.cpu()
	if !ok || len(a) < runtime.NumCPU() {
		t.Fatalf("%d CPUs read (%v), the process may use %d", len(a), ok, runtime.NumCPU())
	}
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); {
	}
	b, _ := current.cpu()
	pct, ok := cpuPercents(a, b)
	if !ok {
		t.Fatalf("no usage between two reads: %+v then %+v", a, b)
	}
	var busiest uint8
	for _, p := range pct {
		busiest = max(busiest, p)
	}
	if busiest == 0 {
		t.Errorf("a loop ran for 500 ms and every CPU reads 0%%: %v", pct)
	}
}
