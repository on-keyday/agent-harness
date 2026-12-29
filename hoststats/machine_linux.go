package hoststats

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// linuxHints is everything a Linux machine shows an ordinary user about being
// a VM.
type linuxHints struct {
	osRelease string // /proc/sys/kernel/osrelease
	fw        firmware
	// cpuFlags: /proc/cpuinfo has x86's flags line; hypervisorFlag: with the
	// CPUID bit a hypervisor sets for its guests.
	cpuFlags, hypervisorFlag bool
	kvmClock                 bool   // the kernel offers the kvm-clock clocksource
	vmClock                  bool   // the ACPI device AMZNC10C (VMClock)
	xen                      bool   // /sys/hypervisor/type is xen
	xenDom0                  bool   // the Xen host's own domain, which is the machine
	dtHypervisor             string // device tree /hypervisor/compatible
	dtCompatible             string // device tree /compatible
}

func readMachine() protocol.MachineKind { return classifyLinux(readLinuxHints("/")) }

func readLinuxHints(root string) linuxHints {
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			return ""
		}
		// A device-tree string ends in NUL, a list of them has one between.
		return strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", " "))
	}
	h := linuxHints{
		osRelease: read("proc/sys/kernel/osrelease"),
		fw: firmware{
			vendor:  read("sys/class/dmi/id/sys_vendor"),
			product: read("sys/class/dmi/id/product_name"),
			bios:    read("sys/class/dmi/id/bios_vendor"),
		},
		kvmClock:     strings.Contains(read("sys/devices/system/clocksource/clocksource0/available_clocksource"), "kvm-clock"),
		xen:          read("sys/hypervisor/type") == "xen",
		xenDom0:      strings.Contains(read("proc/xen/capabilities"), "control_d"),
		dtHypervisor: read("proc/device-tree/hypervisor/compatible"),
		dtCompatible: read("proc/device-tree/compatible"),
	}
	for line := range strings.Lines(read("proc/cpuinfo")) {
		if name, flags, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "flags" {
			h.cpuFlags = true
			for _, f := range strings.Fields(flags) {
				h.hypervisorFlag = h.hypervisorFlag || f == "hypervisor"
			}
			break
		}
	}
	if m, _ := filepath.Glob(filepath.Join(root, "sys/bus/acpi/devices/AMZNC10C:*")); len(m) > 0 {
		h.vmClock = true
	}
	return h
}

func classifyLinux(h linuxHints) protocol.MachineKind {
	switch {
	case strings.Contains(h.osRelease, "WSL2"), strings.Contains(h.osRelease, "microsoft-standard"):
		return protocol.MachineKind_Wsl2
	case strings.Contains(h.osRelease, "Microsoft"):
		// WSL1 is no VM and no Linux kernel: what it shows is not the machine.
		return protocol.MachineKind_Unknown
	case h.xen && h.xenDom0:
		return protocol.MachineKind_Physical
	case h.xen:
		return protocol.MachineKind_Xen
	case h.cpuFlags && !h.hypervisorFlag:
		return protocol.MachineKind_Physical
	}
	kind, named := h.fw.kind()
	switch {
	// Before the clock: VirtualBox offers its Linux guests kvm-clock too.
	case named && kind != protocol.MachineKind_Qemu:
		return kind
	case h.kvmClock && h.vmClock && h.fw.empty():
		// Measured in a Firecracker guest (2026-12-30). An older one without
		// the clock device reads as kvm, which it also is.
		return protocol.MachineKind_Firecracker
	case h.kvmClock, strings.Contains(h.dtHypervisor, "linux,kvm"):
		return protocol.MachineKind_Kvm
	case strings.Contains(h.dtHypervisor, "xen"):
		return protocol.MachineKind_Xen
	case strings.Contains(h.dtHypervisor, "vmware"):
		return protocol.MachineKind_Vmware
	case named:
		return kind
	case h.hypervisorFlag, h.dtHypervisor != "", h.fw.cloudVM(),
		strings.Contains(h.dtCompatible, "linux,dummy-virt"):
		return protocol.MachineKind_OtherVm
	case h.dtCompatible != "":
		// A board's own device tree, with none of the signs above (a
		// Raspberry Pi).
		return protocol.MachineKind_Physical
	}
	return protocol.MachineKind_Unknown
}
