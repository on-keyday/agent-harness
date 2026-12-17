package hoststats

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows has no load average, so load stays absent. Memory and uptime come
// from kernel32 calls that golang.org/x/sys/windows has no wrapper for, made
// through its lazy DLL loader; the disk from GetDiskFreeSpaceEx.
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

var current = osReader{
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
