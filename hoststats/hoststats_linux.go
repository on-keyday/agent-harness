package hoststats

import "os"

var current = osReader{
	load: func() ([3]float64, bool) {
		b, err := os.ReadFile("/proc/loadavg")
		if err != nil {
			return [3]float64{}, false
		}
		return parseLoadavg(string(b))
	},
	mem: func() (uint64, uint64, bool) {
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0, 0, false
		}
		return parseMeminfo(string(b))
	},
	uptime: func() (uint64, bool) {
		b, err := os.ReadFile("/proc/uptime")
		if err != nil {
			return 0, false
		}
		return parseUptime(string(b))
	},
	disk: statfsDisk,
	ram:  statfsIsRAM,
	cpu: func() ([]cpuTimes, bool) {
		b, err := os.ReadFile("/proc/stat")
		if err != nil {
			return nil, false
		}
		return parseProcStat(string(b))
	},
}
