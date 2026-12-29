// Package hoststats reads the machine this process runs on into a
// protocol.HostStats: what a runner reports to the server every 30 s and what
// the server reads of its own machine (issue 9907147f). Standard library,
// /proc on Linux, and golang.org/x/sys -- no other dependency.
//
// A value the OS cannot give is left absent (its present bit 0), never
// reported as 0: Windows has no load average, and a zero load is a reading.
package hoststats

import (
	"os"
	"runtime"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// osReader is what one OS supplies. Each returns ok=false when it cannot read
// the value; Sample then leaves it absent.
type osReader struct {
	load   func() ([3]float64, bool)
	mem    func() (total, avail uint64, ok bool)
	uptime func() (secs uint64, ok bool)
	// disk reads the filesystem holding path.
	disk func(path string) (total, free uint64, ok bool)
	// ram reports whether the filesystem holding path is memory (tmpfs). nil
	// where the OS cannot tell: the temp dir is then reported as not memory.
	ram func(path string) bool
	// cpu reads each logical CPU's cumulative counters (CPUSampler). nil where
	// the OS gives none.
	cpu func() ([]cpuTimes, bool)
}

// Sample reads this machine now. diskPaths are the directories whose
// filesystems matter (a runner's roots; the server's data dir): the one with
// the smallest free fraction is reported, so one nearly full root is not
// averaged away by a roomy one. A path whose filesystem cannot be read is
// skipped; none readable leaves the disk absent. The temp dir (os.TempDir())
// is read too: a tmpfs /tmp is memory the machine's agents do not get, and on
// a guest with a few GB it was most of what was missing.
func Sample(diskPaths []string) protocol.HostStats {
	return sampleWith(current, runtime.NumCPU(), diskPaths, os.TempDir())
}

func sampleWith(r osReader, cpus int, diskPaths []string, tmpDir string) protocol.HostStats {
	var hs protocol.HostStats
	if cpus > 0xffff {
		cpus = 0xffff
	}
	hs.CpuCount = uint16(cpus)
	if l, ok := r.load(); ok {
		hs.SetLoadPresent(true)
		hs.SetLoad1Milli(milli(l[0]))
		hs.SetLoad5Milli(milli(l[1]))
		hs.SetLoad15Milli(milli(l[2]))
	}
	if t, a, ok := r.mem(); ok {
		hs.SetMemPresent(true)
		hs.SetMemTotal(t)
		hs.SetMemAvailable(a)
	}
	if t, f, ok := fullestDisk(r.disk, diskPaths); ok {
		hs.SetDiskPresent(true)
		hs.SetDiskTotal(t)
		hs.SetDiskFree(f)
	}
	if s, ok := r.uptime(); ok {
		hs.SetUptimePresent(true)
		hs.SetUptimeS(s)
	}
	if t, f, ok := r.disk(tmpDir); ok && t > 0 {
		hs.SetTmpPresent(true)
		hs.SetTmpRam(r.ram != nil && r.ram(tmpDir))
		hs.SetTmpTotal(t)
		hs.SetTmpFree(f)
	}
	return hs
}

// fullestDisk is the readable filesystem among paths with the smallest free
// fraction.
func fullestDisk(disk func(string) (uint64, uint64, bool), paths []string) (total, free uint64, ok bool) {
	for _, p := range paths {
		t, f, good := disk(p)
		if !good || t == 0 {
			continue
		}
		// f/t < free/total, cross-multiplied in float to stay clear of
		// uint64 overflow on multi-terabyte filesystems.
		if !ok || float64(f)*float64(total) < float64(free)*float64(t) {
			total, free, ok = t, f, true
		}
	}
	return total, free, ok
}

// milli is a load average as the wire's x1000 integer, clamped.
func milli(v float64) uint32 {
	if v <= 0 {
		return 0
	}
	if v*1000 >= float64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(v*1000 + 0.5)
}
