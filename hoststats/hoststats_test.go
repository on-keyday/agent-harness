package hoststats

import (
	"runtime"
	"testing"
)

func TestParseProc(t *testing.T) {
	l, ok := parseLoadavg("0.52 1.58 12.59 1/1234 5678\n")
	if !ok || l != [3]float64{0.52, 1.58, 12.59} {
		t.Fatalf("loadavg %v %v", l, ok)
	}
	if _, ok := parseLoadavg("garbage"); ok {
		t.Fatal("garbage loadavg parsed")
	}
	tot, av, ok := parseMeminfo("MemTotal:       16000000 kB\nMemFree:  100 kB\nMemAvailable:    2000000 kB\n")
	if !ok || tot != 16000000*1024 || av != 2000000*1024 {
		t.Fatalf("meminfo %d %d %v", tot, av, ok)
	}
	// A kernel without MemAvailable: memory absent, not guessed from MemFree.
	if _, _, ok := parseMeminfo("MemTotal: 16000000 kB\nMemFree: 100 kB\n"); ok {
		t.Fatal("meminfo without MemAvailable reported memory")
	}
	if s, ok := parseUptime("12345.67 54321.00\n"); !ok || s != 12345 {
		t.Fatalf("uptime %d %v", s, ok)
	}
	if _, ok := parseUptime(""); ok {
		t.Fatal("empty uptime parsed")
	}
}

// What an OS cannot read stays absent on the wire.
func TestSampleLeavesUnreadableAbsent(t *testing.T) {
	none := osReader{
		load:   func() ([3]float64, bool) { return [3]float64{}, false },
		mem:    func() (uint64, uint64, bool) { return 0, 0, false },
		uptime: func() (uint64, bool) { return 0, false },
		disk:   func(string) (uint64, uint64, bool) { return 0, 0, false },
	}
	hs := sampleWith(none, 4, []string{"/x"}, "/tmp")
	if hs.CpuCount != 4 || hs.LoadPresent() || hs.MemPresent() || hs.DiskPresent() || hs.UptimePresent() || hs.TmpPresent() {
		t.Fatalf("absent values reported: %+v", hs)
	}
	all := osReader{
		load:   func() ([3]float64, bool) { return [3]float64{1.5, 0, 99999999}, true },
		mem:    func() (uint64, uint64, bool) { return 100, 40, true },
		uptime: func() (uint64, bool) { return 7, true },
		disk:   func(string) (uint64, uint64, bool) { return 10, 1, true },
	}
	hs = sampleWith(all, 70000, nil, "/tmp")
	if hs.CpuCount != 0xffff || *hs.Load1Milli() != 1500 || *hs.Load5Milli() != 0 || *hs.Load15Milli() != ^uint32(0) {
		t.Fatalf("clamping: %+v", hs)
	}
	if !hs.MemPresent() || *hs.MemAvailable() != 40 || !hs.UptimePresent() || hs.DiskPresent() {
		t.Fatalf("values: %+v (no disk path: disk absent)", hs)
	}
	// The temp dir is read through disk; ram is nil here, so not memory.
	if !hs.TmpPresent() || hs.TmpRam() || *hs.TmpTotal() != 10 || *hs.TmpFree() != 1 {
		t.Fatalf("tmp: %+v", hs)
	}
	all.ram = func(p string) bool { return p == "/tmp" }
	if hs = sampleWith(all, 1, nil, "/tmp"); !hs.TmpRam() {
		t.Fatalf("tmp on a memory filesystem not marked: %+v", hs)
	}
}

// The disk reported is the readable filesystem with the smallest free
// fraction; unreadable paths are skipped.
func TestFullestDisk(t *testing.T) {
	fs := map[string][2]uint64{"/roomy": {1000, 900}, "/full": {100, 5}, "/half": {10_000, 5_000}}
	disk := func(p string) (uint64, uint64, bool) {
		v, ok := fs[p]
		return v[0], v[1], ok
	}
	if tot, free, ok := fullestDisk(disk, []string{"/roomy", "/gone", "/full", "/half"}); !ok || tot != 100 || free != 5 {
		t.Fatalf("fullest %d %d %v", tot, free, ok)
	}
	if _, _, ok := fullestDisk(disk, []string{"/gone"}); ok {
		t.Fatal("no readable path reported a disk")
	}
}

// The real reader on this machine reports what its OS gives.
func TestSampleThisMachine(t *testing.T) {
	hs := Sample([]string{t.TempDir()})
	if hs.CpuCount == 0 {
		t.Fatal("no CPU count")
	}
	if !hs.DiskPresent() || *hs.DiskTotal() == 0 {
		t.Errorf("the temp dir's filesystem not read: %+v", hs)
	}
	if !hs.TmpPresent() || *hs.TmpTotal() == 0 {
		t.Errorf("the temp dir's filesystem not read as tmp: %+v", hs)
	}
	switch runtime.GOOS {
	case "linux":
		if !hs.LoadPresent() || !hs.MemPresent() || !hs.UptimePresent() {
			t.Errorf("linux reading incomplete: %+v", hs)
		}
	case "windows":
		if hs.LoadPresent() || !hs.MemPresent() || !hs.UptimePresent() {
			t.Errorf("windows reading: load must be absent, memory and uptime present: %+v", hs)
		}
	}
}
