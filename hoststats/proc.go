package hoststats

import (
	"bufio"
	"strconv"
	"strings"
)

// The /proc formats, parsed here rather than in the linux file so their
// tests run on every OS.

// parseLoadavg reads /proc/loadavg: "0.52 0.58 0.59 1/1234 5678".
func parseLoadavg(s string) ([3]float64, bool) {
	f := strings.Fields(s)
	if len(f) < 3 {
		return [3]float64{}, false
	}
	var out [3]float64
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil {
			return [3]float64{}, false
		}
		out[i] = v
	}
	return out, true
}

// parseMeminfo reads MemTotal and MemAvailable (kB) from /proc/meminfo.
// MemAvailable is the kernel's own estimate of what a new process can get
// without swapping; a kernel too old to report it (before 3.14) leaves memory
// absent rather than guessed from MemFree, which counts no reclaimable cache.
func parseMeminfo(s string) (total, avail uint64, ok bool) {
	var haveT, haveA bool
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		name, rest, found := strings.Cut(sc.Text(), ":")
		if !found {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			v *= 1024
		}
		switch name {
		case "MemTotal":
			total, haveT = v, true
		case "MemAvailable":
			avail, haveA = v, true
		}
	}
	return total, avail, haveT && haveA
}

// parseUptime reads /proc/uptime: "12345.67 54321.00".
func parseUptime(s string) (uint64, bool) {
	f := strings.Fields(s)
	if len(f) < 1 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return uint64(v), true
}
