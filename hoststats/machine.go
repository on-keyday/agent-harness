package hoststats

import (
	"strings"
	"sync"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Machine is whether this machine is a VM and which kind, read once: it does
// not change while the process lives. It is what the OS shows an ordinary
// user, so a hypervisor that hides itself reads as physical, and
// MachineKind_Unknown is an answer of its own, never a guess.
var Machine = sync.OnceValue(readMachine)

// firmware is what the machine's firmware says it is: SMBIOS (DMI) strings, or
// the registry's copy of them on Windows. Empty where there is none.
type firmware struct {
	vendor, product, bios string
}

func (f firmware) empty() bool { return f == firmware{} }

// kind is the VM the firmware names; false when it names none. A machine made
// by Microsoft is a VM only as product "Virtual Machine" (a Surface is not).
func (f firmware) kind() (protocol.MachineKind, bool) {
	has := func(s, sub string) bool { return strings.Contains(strings.ToLower(s), sub) }
	switch {
	case has(f.vendor, "vmware"), has(f.product, "vmware"):
		return protocol.MachineKind_Vmware, true
	case has(f.vendor, "innotek"), has(f.product, "virtualbox"):
		return protocol.MachineKind_Virtualbox, true
	case has(f.vendor, "microsoft corporation") && has(f.product, "virtual machine"):
		return protocol.MachineKind_Hyperv, true
	case has(f.vendor, "xen"), has(f.product, "hvm domu"):
		return protocol.MachineKind_Xen, true
	case has(f.product, "kvm"):
		return protocol.MachineKind_Kvm, true
	case has(f.vendor, "qemu"), has(f.bios, "seabios"), has(f.bios, "bochs"):
		return protocol.MachineKind_Qemu, true
	}
	return protocol.MachineKind_Unknown, false
}

// cloudVM reports firmware of a cloud's VM, whose hypervisor it does not name.
// A bare-metal EC2 instance has the same vendor.
func (f firmware) cloudVM() bool {
	v := strings.ToLower(f.vendor)
	if strings.Contains(v, "amazon ec2") {
		return !strings.Contains(strings.ToLower(f.product), "metal")
	}
	for _, s := range []string{"google", "openstack", "alibaba cloud", "digitalocean", "parallels"} {
		if strings.Contains(v, s) {
			// Google also makes laptops; its VMs are "Google Compute Engine".
			return s != "google" || strings.Contains(strings.ToLower(f.product), "compute engine")
		}
	}
	return false
}

// classifyFirmware is the answer where the firmware is all there is (Windows).
func classifyFirmware(f firmware) protocol.MachineKind {
	if k, ok := f.kind(); ok {
		return k
	}
	switch {
	case f.cloudVM():
		return protocol.MachineKind_OtherVm
	case f.vendor == "" && f.product == "":
		return protocol.MachineKind_Unknown
	}
	return protocol.MachineKind_Physical
}
