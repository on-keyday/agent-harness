//go:build !linux && !windows

package hoststats

// Neither Linux nor Windows (macOS, the BSDs, js/wasm): the CPU count and,
// where statfs exists, the disk; load, memory and uptime absent.
var current = osReader{
	load:   func() ([3]float64, bool) { return [3]float64{}, false },
	mem:    func() (uint64, uint64, bool) { return 0, 0, false },
	uptime: func() (uint64, bool) { return 0, false },
	disk:   statfsDisk,
}
