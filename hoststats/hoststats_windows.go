package hoststats

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows has no load average, so load stays absent. Memory and uptime come
// from kernel32 calls that golang.org/x/sys/windows has no wrapper for, made
// through its lazy DLL loader; the disk from GetDiskFreeSpaceEx; the CPU times
// from NtQuerySystemInformation.
var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetTickCount64       = kernel32.NewProc("GetTickCount64")
)

// memoryStatusEx is MEMORYSTATUSEX.
type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

// systemProcessorPerformanceInformation is
// SYSTEM_PROCESSOR_PERFORMANCE_INFORMATION: one logical CPU's cumulative times
// in 100 ns. KernelTime includes IdleTime.
type systemProcessorPerformanceInformation struct {
	idleTime       int64
	kernelTime     int64
	userTime       int64
	dpcTime        int64
	interruptTime  int64
	interruptCount uint32
}

// processorTimes reads every logical CPU. On a machine with more than one
// processor group (over 64 logical CPUs) it may be those of one group only:
// the documentation does not say, and no such machine was tried. Checked
// against Get-Counter on 16 logical CPUs (2026-12-29): within 0.3 points on
// each, without administrator rights.
func processorTimes() ([]cpuTimes, bool) {
	buf := make([]systemProcessorPerformanceInformation, MaxCPUs)
	size := uint32(unsafe.Sizeof(buf[0]))
	var got uint32
	if err := windows.NtQuerySystemInformation(windows.SystemProcessorPerformanceInformation,
		unsafe.Pointer(&buf[0]), size*uint32(len(buf)), &got); err != nil {
		return nil, false
	}
	n := min(int(got/size), len(buf))
	out := make([]cpuTimes, n)
	for i, p := range buf[:n] {
		total := uint64(p.kernelTime + p.userTime)
		out[i] = cpuTimes{id: i, busy: total - uint64(p.idleTime), total: total}
	}
	return out, n > 0
}

var current = osReader{
	cpu:  processorTimes,
	load: func() ([3]float64, bool) { return [3]float64{}, false },
	mem: func() (uint64, uint64, bool) {
		if procGlobalMemoryStatusEx.Find() != nil {
			return 0, 0, false
		}
		m := memoryStatusEx{length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
		r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m)))
		if r == 0 {
			return 0, 0, false
		}
		return m.totalPhys, m.availPhys, true
	},
	uptime: func() (uint64, bool) {
		if procGetTickCount64.Find() != nil {
			return 0, false
		}
		ms, _, _ := procGetTickCount64.Call()
		return uint64(ms) / 1000, true
	},
	disk: func(path string) (uint64, uint64, bool) {
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return 0, 0, false
		}
		var avail, total, totalFree uint64
		if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &totalFree); err != nil {
			return 0, 0, false
		}
		return total, avail, true
	},
}
