package hoststats

import (
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestClassifyFirmware(t *testing.T) {
	for _, c := range []struct {
		fw   firmware
		want protocol.MachineKind
	}{
		{firmware{}, protocol.MachineKind_Unknown},
		{firmware{vendor: "LENOVO", product: "11JN0051JP", bios: "LENOVO"}, protocol.MachineKind_Physical},
		{firmware{vendor: "Microsoft Corporation", product: "Virtual Machine"}, protocol.MachineKind_Hyperv},
		{firmware{vendor: "Microsoft Corporation", product: "Surface Pro 9"}, protocol.MachineKind_Physical},
		{firmware{vendor: "VMware, Inc.", product: "VMware Virtual Platform"}, protocol.MachineKind_Vmware},
		{firmware{vendor: "innotek GmbH", product: "VirtualBox"}, protocol.MachineKind_Virtualbox},
		{firmware{vendor: "Xen", product: "HVM domU"}, protocol.MachineKind_Xen},
		{firmware{vendor: "QEMU", product: "Standard PC (Q35 + ICH9, 2009)", bios: "SeaBIOS"}, protocol.MachineKind_Qemu},
		{firmware{vendor: "Red Hat", product: "KVM"}, protocol.MachineKind_Kvm},
		{firmware{vendor: "Amazon EC2", product: "m7i.large"}, protocol.MachineKind_OtherVm},
		{firmware{vendor: "Amazon EC2", product: "m7i.metal-24xl"}, protocol.MachineKind_Physical},
		{firmware{vendor: "Google", product: "Google Compute Engine"}, protocol.MachineKind_OtherVm},
		{firmware{vendor: "Google", product: "Pixelbook"}, protocol.MachineKind_Physical},
	} {
		if got := classifyFirmware(c.fw); got != c.want {
			t.Errorf("%+v: %v, want %v", c.fw, got, c.want)
		}
	}
}
