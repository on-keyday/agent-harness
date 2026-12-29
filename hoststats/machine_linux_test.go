package hoststats

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Each machine is the files it shows. physical, kvm guest and firecracker are
// as read on real ones (2026-12-30); the others are written from what their
// hypervisors document.
func TestMachineFromLinuxFiles(t *testing.T) {
	const (
		dmi    = "sys/class/dmi/id/"
		clocks = "sys/devices/system/clocksource/clocksource0/available_clocksource"
		guest  = "processor\t: 0\nflags\t\t: fpu vme hypervisor lahf_lm\n"
		host   = "processor\t: 0\nflags\t\t: fpu vme lahf_lm\n"
		arm    = "processor\t: 0\nFeatures\t: fp asimd\n"
	)
	for _, c := range []struct {
		name  string
		files map[string]string
		want  protocol.MachineKind
	}{
		{"nothing readable", nil, protocol.MachineKind_Unknown},
		{"physical", map[string]string{"proc/cpuinfo": host, dmi + "sys_vendor": "LENOVO\n", dmi + "product_name": "11JN0051JP\n", clocks: "hpet acpi_pm \n"}, protocol.MachineKind_Physical},
		{"kvm guest", map[string]string{"proc/cpuinfo": guest, dmi + "sys_vendor": "QEMU\n", dmi + "product_name": "Standard PC (Q35 + ICH9, 2009)\n", dmi + "bios_vendor": "SeaBIOS\n", clocks: "kvm-clock acpi_pm \n"}, protocol.MachineKind_Kvm},
		{"firecracker", map[string]string{"proc/cpuinfo": guest, clocks: "tsc kvm-clock \n", "sys/bus/acpi/devices/AMZNC10C:00/hid": "AMZNC10C\n"}, protocol.MachineKind_Firecracker},
		{"kvm with no firmware and no VMClock", map[string]string{"proc/cpuinfo": guest, clocks: "kvm-clock \n"}, protocol.MachineKind_Kvm},
		{"EC2, which has the VMClock too", map[string]string{"proc/cpuinfo": guest, dmi + "sys_vendor": "Amazon EC2\n", dmi + "product_name": "m7i.large\n", clocks: "tsc kvm-clock \n", "sys/bus/acpi/devices/AMZNC10C:00/hid": "AMZNC10C\n"}, protocol.MachineKind_Kvm},
		{"qemu without kvm", map[string]string{"proc/cpuinfo": guest, dmi + "sys_vendor": "QEMU\n", clocks: "tsc \n"}, protocol.MachineKind_Qemu},
		{"virtualbox offering kvm-clock", map[string]string{"proc/cpuinfo": guest, dmi + "sys_vendor": "innotek GmbH\n", dmi + "product_name": "VirtualBox\n", clocks: "kvm-clock tsc \n"}, protocol.MachineKind_Virtualbox},
		{"wsl2", map[string]string{"proc/cpuinfo": guest, "proc/sys/kernel/osrelease": "5.15.153.1-microsoft-standard-WSL2\n"}, protocol.MachineKind_Wsl2},
		{"wsl1", map[string]string{"proc/cpuinfo": host, "proc/sys/kernel/osrelease": "4.4.0-19041-Microsoft\n"}, protocol.MachineKind_Unknown},
		{"xen guest", map[string]string{"proc/cpuinfo": host, "sys/hypervisor/type": "xen\n"}, protocol.MachineKind_Xen},
		{"xen dom0", map[string]string{"proc/cpuinfo": guest, "sys/hypervisor/type": "xen\n", "proc/xen/capabilities": "control_d\n"}, protocol.MachineKind_Physical},
		{"a hypervisor nobody names", map[string]string{"proc/cpuinfo": guest, clocks: "tsc \n"}, protocol.MachineKind_OtherVm},
		{"raspberry pi", map[string]string{"proc/cpuinfo": arm, "proc/device-tree/compatible": "raspberrypi,4-model-b\x00brcm,bcm2711\x00"}, protocol.MachineKind_Physical},
		{"arm kvm guest", map[string]string{"proc/cpuinfo": arm, "proc/device-tree/compatible": "linux,dummy-virt\x00", "proc/device-tree/hypervisor/compatible": "linux,kvm\x00"}, protocol.MachineKind_Kvm},
		{"arm guest that names none", map[string]string{"proc/cpuinfo": arm, "proc/device-tree/compatible": "linux,dummy-virt\x00"}, protocol.MachineKind_OtherVm},
		{"arm server", map[string]string{"proc/cpuinfo": arm, dmi + "sys_vendor": "Ampere\n"}, protocol.MachineKind_Unknown},
	} {
		root := t.TempDir()
		for p, body := range c.files {
			f := filepath.Join(root, p)
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got := classifyLinux(readLinuxHints(root)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
