package hoststats

import (
	"golang.org/x/sys/windows/registry"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// readMachine goes by the firmware's names, which Windows copies to the
// registry at boot. Not by CPUID's hypervisor bit: a physical Windows with
// Hyper-V, WSL2 or memory integrity on runs above the hypervisor itself and
// has the bit set. The cost is that a VM whose firmware names no known
// hypervisor reads as physical.
func readMachine() protocol.MachineKind {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\BIOS`, registry.QUERY_VALUE)
	if err != nil {
		return protocol.MachineKind_Unknown
	}
	defer k.Close()
	read := func(name string) string {
		s, _, err := k.GetStringValue(name)
		if err != nil {
			return ""
		}
		return s
	}
	return classifyFirmware(firmware{
		vendor:  read("SystemManufacturer"),
		product: read("SystemProductName"),
		bios:    read("BIOSVendor"),
	})
}
