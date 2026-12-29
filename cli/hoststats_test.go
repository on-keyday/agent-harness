package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// hs builds a reading; a negative argument leaves that value absent.
func hs(cpus uint16, load1 float64, memTotal, memAvail, diskTotal, diskFree int64) *protocol.HostStats {
	var s protocol.HostStats
	s.CpuCount = cpus
	if load1 >= 0 {
		s.SetLoadPresent(true)
		s.SetLoad1Milli(uint32(load1 * 1000))
		s.SetLoad5Milli(500)
		s.SetLoad15Milli(250)
	}
	if memTotal >= 0 {
		s.SetMemPresent(true)
		s.SetMemTotal(uint64(memTotal))
		s.SetMemAvailable(uint64(memAvail))
	}
	if diskTotal >= 0 {
		s.SetDiskPresent(true)
		s.SetDiskTotal(uint64(diskTotal))
		s.SetDiskFree(uint64(diskFree))
	}
	s.SetUptimePresent(true)
	s.SetUptimeS(3*86400 + 4*3600)
	return &s
}

const gib = int64(1 << 30)

// withTmp adds a temp dir reading to s.
func withTmp(s *protocol.HostStats, total, free int64, ram bool) *protocol.HostStats {
	s.SetTmpPresent(true)
	s.SetTmpRam(ram)
	s.SetTmpTotal(uint64(total))
	s.SetTmpFree(uint64(free))
	return s
}

// cpuUsage is a usage over 30 s.
func cpuUsage(per ...uint8) *protocol.HostCpuUsage {
	u := &protocol.HostCpuUsage{IntervalMs: 30_000}
	u.SetPercent(per)
	return u
}

// Every form of the CPU usage: average (rounded) and busiest on a row, every
// CPU in the detail and the JSON, 0% shown as 0% and not as absent.
func TestHostCPUUsage(t *testing.T) {
	r := HostReading{Stats: hs(10, 1.2, 100, 50, 100, 50), CPU: cpuUsage(0, 5, 100, 0, 0, 0, 0, 0, 7, 100)}
	u, ok := r.CPUUsage()
	if !ok || u.Avg != 21 || u.Max != 100 || u.Busiest != 2 {
		t.Fatalf("usage %+v %v", u, ok)
	}
	if got := r.Fields(); !strings.Contains(got, "(10cpu) cpu=21%(max 100%) mem=") {
		t.Errorf("Fields %q", got)
	}
	if got := r.Cell(); got != "1.20/10 21/100% 50% 50% -" {
		t.Errorf("Cell %q", got)
	}
	d := r.DetailLines(RunnerDiskWhat)
	if d[2] != [2]string{"cpu", "21% busy on average, the busiest cpu2 at 100%, over the 30s before the reading"} ||
		d[3] != [2]string{"cpu0-7", "  0%   5% 100%   0%   0%   0%   0%   0%"} || d[4] != [2]string{"cpu8-9", "  7% 100%"} {
		t.Errorf("detail %q", d[2:5])
	}
	if l := cpuLines(make([]uint8, 9)); len(l) != 2 || l[1][0] != "cpu8" {
		t.Errorf("a last line of one CPU: %q", l)
	}
	b, _ := json.Marshal(r.JSON())
	if !strings.Contains(string(b), `"cpu_percent":21,"cpu_max_percent":100,"cpu_per_core":[0,5,100,0,0,0,0,0,7,100],"cpu_interval_ms":30000`) {
		t.Errorf("JSON %s", b)
	}
	if g := r.Gauges()[1]; g != (HostGauge{Name: "cpu", Text: "21% (max 100%)", Fill: 21, Present: true}) {
		t.Errorf("gauge %+v", g)
	}

	idle := HostReading{Stats: r.Stats, CPU: cpuUsage(0, 0)}
	if got := idle.Fields(); !strings.Contains(got, " cpu=0%(max 0%) ") {
		t.Errorf("an idle machine: %q", got)
	}
	none := HostReading{Stats: r.Stats}
	b, _ = json.Marshal(none.JSON())
	if !strings.Contains(none.Fields(), " cpu=n/a ") || !strings.Contains(string(b), `"cpu_percent":null,"cpu_max_percent":null,"cpu_per_core":null`) ||
		none.Gauges()[1].Present || !strings.HasPrefix(none.DetailLines("")[2][1], "n/a") {
		t.Errorf("not reported: %q %s", none.Fields(), b)
	}
}

// The temp dir warns under 10% free, or in memory past a quarter of the
// machine's memory; on disk, however full of the machine's memory, it does not.
func TestHostTmpHigh(t *testing.T) {
	cases := []struct {
		name string
		h    HostReading
		want bool
	}{
		{"on disk, half used", HostReading{Stats: withTmp(hs(2, 1, 4*gib, 2*gib, 100, 50), 8*gib, 4*gib, false)}, false},
		{"under 10% free", HostReading{Stats: withTmp(hs(2, 1, 100, 50, 100, 50), 100, 9, false)}, true},
		{"tmpfs at a quarter of memory", HostReading{Stats: withTmp(hs(2, 1, 4*gib, 2*gib, 100, 50), 2*gib, 1*gib, true)}, false},
		{"tmpfs past a quarter of memory", HostReading{Stats: withTmp(hs(2, 1, 4*gib, 2*gib, 100, 50), 2*gib, 1*gib-1, true)}, true},
		// A guest, 2026-12-21: 1.2G of a 1.5G tmpfs on 2.9G of memory.
		{"the guest that was slow", HostReading{Stats: withTmp(hs(2, 1, 2900<<20, 355<<20, 100, 50), 1536<<20, 321<<20, true)}, true},
		{"memory not reported", HostReading{Stats: withTmp(hs(2, 1, -1, 0, 100, 50), 2*gib, 0x1000_0000, true)}, false},
		{"not reported", HostReading{Stats: hs(2, 1, 100, 50, 100, 50)}, false},
	}
	for _, c := range cases {
		if got := c.h.TmpHigh(); got != c.want {
			t.Errorf("%s: TmpHigh=%v want %v", c.name, got, c.want)
		}
	}
}

// Each threshold fires past its line and not on it (the negative control is
// the value just inside).
func TestHostThresholds(t *testing.T) {
	cases := []struct {
		name string
		h    HostReading
		load bool
		mem  bool
		disk bool
	}{
		{"all fine", HostReading{Stats: hs(4, 8.0, 100, 10, 100, 10)}, false, false, false},
		{"load past 2x cpus", HostReading{Stats: hs(4, 8.01, 100, 50, 100, 50)}, true, false, false},
		{"memory under 10% available", HostReading{Stats: hs(4, 1, 100, 9, 100, 50)}, false, true, false},
		{"disk under 10% free", HostReading{Stats: hs(4, 1, 100, 50, 100, 9)}, false, false, true},
		// A value not reported warns of nothing.
		{"nothing reported", HostReading{Stats: hs(4, -1, -1, 0, -1, 0)}, false, false, false},
	}
	for _, c := range cases {
		if got := c.h.LoadHigh(); got != c.load {
			t.Errorf("%s: LoadHigh=%v want %v", c.name, got, c.load)
		}
		if got := c.h.MemLow(); got != c.mem {
			t.Errorf("%s: MemLow=%v want %v", c.name, got, c.mem)
		}
		if got := c.h.DiskLow(); got != c.disk {
			t.Errorf("%s: DiskLow=%v want %v", c.name, got, c.disk)
		}
	}
}

// Stale is strictly past HostStatsStaleAfter, measured on the age the server
// computed; no reading is never stale (it is unreported).
func TestHostStaleRule(t *testing.T) {
	r := HostReading{Stats: hs(4, 1, 100, 50, 100, 50)}
	r.Age = HostStatsStaleAfter
	if r.Stale() {
		t.Error("a reading exactly HostStatsStaleAfter old is stale")
	}
	r.Age = HostStatsStaleAfter + time.Millisecond
	if !r.Stale() {
		t.Error("a reading past HostStatsStaleAfter is not stale")
	}
	if !strings.Contains(r.Fields(), "(stale)") || !strings.HasPrefix(r.Cell(), "stale ") {
		t.Errorf("stale not shown: fields %q cell %q", r.Fields(), r.Cell())
	}
	if !strings.Contains(r.DetailLines(RunnerDiskWhat)[0][1], "STALE") {
		t.Errorf("detail does not say stale: %v", r.DetailLines(RunnerDiskWhat)[0])
	}
	if (HostReading{Age: time.Hour}).Stale() {
		t.Error("no reading reads as stale")
	}
}

func TestHostFieldsAndCell(t *testing.T) {
	r := HostReading{Stats: hs(8, 1.2, 16*gib, 2*gib, 500*gib, 100*gib), Age: 12 * time.Second}
	want := "load=1.20,0.50,0.25(8cpu) cpu=n/a mem=87%(14.0G/16.0G) disk=80%(400G/500G) tmp=n/a up=3d4h vm=n/a stats_age=12s"
	if got := r.Fields(); got != want {
		t.Errorf("Fields\n got %q\nwant %q", got, want)
	}
	if got := r.Cell(); got != "1.20/8 - 87% 80% -" {
		t.Errorf("Cell %q", got)
	}
	withTmp(r.Stats, 8*gib, 3*gib, true)
	want = "load=1.20,0.50,0.25(8cpu) cpu=n/a mem=87%(14.0G/16.0G) disk=80%(400G/500G) tmp=62%!(5.0G/8.0G ram) up=3d4h vm=n/a stats_age=12s"
	if got := r.Fields(); got != want {
		t.Errorf("Fields with a tmpfs\n got %q\nwant %q", got, want)
	}
	if got := r.Cell(); got != "1.20/8 - 87% 80% 62%!" {
		t.Errorf("Cell with a tmpfs %q", got)
	}
	if d := r.DetailLines(RunnerDiskWhat); d[5][0] != "tmp" || !strings.Contains(d[5][1], "in memory (tmpfs), 31% of the machine's memory") || !strings.Contains(d[5][1], "HIGH") {
		t.Errorf("tmp detail %v", d[5])
	}
	// Windows: no load average. Absent, never 0.
	w := HostReading{Stats: hs(8, -1, 16*gib, 1*gib, -1, 0)}
	if got := w.Fields(); !strings.HasPrefix(got, "load=n/a(8cpu) cpu=n/a mem=93%!(") || !strings.Contains(got, " disk=n/a ") {
		t.Errorf("absent values: %q", got)
	}
	if got := w.Cell(); got != "-/8 - 93%! - -" {
		t.Errorf("absent cell %q", got)
	}
	if got := (HostReading{}).Fields(); got != "stats=unreported" {
		t.Errorf("no reading: %q", got)
	}
	if got := (HostReading{}).Cell(); got != "unreported" {
		t.Errorf("no reading cell: %q", got)
	}
	if got := len(HostCellTitle); got < len("1.20/8 23/100% 87% 74% 64%") {
		t.Errorf("the TUI header (%d) is narrower than the common cell: the column would be cut", got)
	}
}

func TestHostJSON(t *testing.T) {
	if (HostReading{}).JSON() != nil {
		t.Fatal("no reading must be JSON null")
	}
	r := HostReading{Stats: hs(8, -1, 16*gib, 1*gib, 100, 5), Age: 1500 * time.Millisecond}
	b, err := json.Marshal(r.JSON())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["load1"] != nil || m["mem_total"] != float64(16*gib) || m["disk_free"] != float64(5) || m["age_ms"] != float64(1500) {
		t.Errorf("JSON %s", b)
	}
	if m["mem_low"] != true || m["disk_low"] != true || m["load_high"] != false || m["stale"] != false {
		t.Errorf("JSON judgements %s", b)
	}
	if m["tmp_total"] != nil || m["tmp_ram"] != nil || m["tmp_high"] != false {
		t.Errorf("JSON with no temp dir %s", b)
	}
	withTmp(r.Stats, 100, 5, true)
	b, _ = json.Marshal(r.JSON())
	m = nil
	_ = json.Unmarshal(b, &m)
	if m["tmp_total"] != float64(100) || m["tmp_free"] != float64(5) || m["tmp_ram"] != true || m["tmp_high"] != true {
		t.Errorf("JSON with a temp dir %s", b)
	}
}

func TestHostGauges(t *testing.T) {
	g := HostReading{Stats: hs(4, 10, 100, 50, 100, 5)}.Gauges()
	if len(g) != 5 || g[0].Fill != 100 || !g[0].Warn || g[1].Present || g[2].Fill != 50 || g[2].Warn || g[3].Fill != 95 || !g[3].Warn || g[4].Present {
		t.Errorf("gauges %+v", g)
	}
	g = HostReading{Stats: withTmp(hs(4, 1, 1000, 500, 100, 50), 400, 100, true)}.Gauges()
	if x := g[4]; x.Name != "tmp" || x.Fill != 75 || !x.Warn || x.Text != "75% of 400B ram" {
		t.Errorf("tmp gauge %+v", x)
	}
	a := HostReading{Stats: hs(4, -1, -1, 0, -1, 0)}.Gauges()
	for _, x := range a {
		if x.Present || x.Fill != 0 || !strings.HasPrefix(x.Text, "n/a") {
			t.Errorf("absent gauge %+v", x)
		}
	}
}

// RunnerHostReading / ServerHostReading read what the wire carried, and
// nothing when its bit is clear.
func TestHostReadingFromWire(t *testing.T) {
	var r protocol.RunnerInfo
	if RunnerHostReading(r).Reported() {
		t.Fatal("a row with no reading reported one")
	}
	r.SetHostStatsPresent(true)
	r.SetHostStats(*hs(2, 1, 10, 5, 10, 5))
	r.SetHostStatsAgeMs(91_000)
	got := RunnerHostReading(r)
	if !got.Reported() || got.Age != 91*time.Second || !got.Stale() || got.CPU != nil {
		t.Fatalf("runner reading %+v", got)
	}
	r.SetHostCpuUsagePresent(true)
	r.SetHostCpuUsage(*cpuUsage(3, 4))
	if got := RunnerHostReading(r); got.CPU == nil || got.CPU.Percent[1] != 4 {
		t.Fatalf("runner CPU usage %+v", got.CPU)
	}
	var lr protocol.ListResultBody
	if ServerHostReading(&lr).Reported() || ServerHostReading(nil).Reported() {
		t.Fatal("a body with no server reading reported one")
	}
	lr.SetServerHostStatsPresent(true)
	lr.SetServerHostStats(*hs(2, 1, 10, 5, 10, 5))
	lr.SetServerHostStatsAgeMs(1000)
	if s := ServerHostReading(&lr); !s.Reported() || s.Age != time.Second || s.CPU != nil {
		t.Fatalf("server reading %+v", s)
	}
	lr.SetServerHostCpuUsagePresent(true)
	lr.SetServerHostCpuUsage(*cpuUsage(9))
	if s := ServerHostReading(&lr); s.CPU == nil || s.CPU.Percent[0] != 9 {
		t.Fatalf("server CPU usage %+v", s.CPU)
	}
}

// Every kind the schema has is told apart in ls, JSON and the detail: a VM
// with its kind, a physical machine, one that shows no sign, and none sent.
func TestHostMachineKind(t *testing.T) {
	reading := func(k *protocol.MachineKind) HostReading {
		return HostReading{Stats: hs(2, 1, 10, 5, 10, 5), Machine: k}
	}
	check := func(k *protocol.MachineKind, word, detail, vm, kind string) {
		t.Helper()
		r := reading(k)
		if f := r.Fields(); !strings.Contains(f, " vm="+word+" ") {
			t.Errorf("%s: ls %q", word, f)
		}
		got := ""
		for _, l := range r.DetailLines("d") {
			if l[0] == "vm" {
				got = l[1]
			}
		}
		if !strings.HasPrefix(got, detail) {
			t.Errorf("%s: detail %q, want %q...", word, got, detail)
		}
		b, _ := json.Marshal(r.JSON())
		if !strings.Contains(string(b), `"vm":`+vm+`,"vm_kind":`+kind+`,`) {
			t.Errorf("%s: JSON %s", word, b)
		}
	}
	check(nil, "n/a", "n/a", "null", "null")
	for k := protocol.MachineKind(0); !strings.HasPrefix(k.String(), "MachineKind("); k++ {
		switch k {
		case protocol.MachineKind_Unknown:
			check(&k, "unknown", "unknown", "null", "null")
		case protocol.MachineKind_Physical:
			check(&k, "no", "no,", "false", "null")
		default:
			n, ok := machineNames[k]
			if !ok {
				t.Errorf("%v has no name", k)
			}
			check(&k, n.word, "yes, "+n.name, "true", `"`+n.word+`"`)
		}
	}
	// One from a newer peer.
	check(new(protocol.MachineKind(200)), "unknown", "unknown", "null", "null")
}

func TestHostMachineKindFromWire(t *testing.T) {
	var r protocol.RunnerInfo
	r.SetHostStatsPresent(true)
	r.SetHostStats(*hs(2, 1, 10, 5, 10, 5))
	r.SetHostStatsAgeMs(1)
	if RunnerHostReading(r).Machine != nil {
		t.Fatal("a runner that sent no kind has one")
	}
	r.SetMachineKindPresent(true)
	r.SetMachineKind(protocol.MachineKind_Firecracker)
	if k := RunnerHostReading(r).Machine; k == nil || *k != protocol.MachineKind_Firecracker {
		t.Fatalf("runner kind %v", k)
	}
	var lr protocol.ListResultBody
	lr.SetServerHostStatsPresent(true)
	lr.SetServerHostStats(*hs(2, 1, 10, 5, 10, 5))
	lr.SetServerHostStatsAgeMs(1)
	if ServerHostReading(&lr).Machine != nil {
		t.Fatal("a server that sent no kind has one")
	}
	lr.SetServerMachineKindPresent(true)
	lr.SetServerMachineKind(protocol.MachineKind_Physical)
	if k := ServerHostReading(&lr).Machine; k == nil || *k != protocol.MachineKind_Physical {
		t.Fatalf("server kind %v", k)
	}
}
