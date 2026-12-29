package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// A machine reading (protocol.HostStats) as every surface shows it: the `ls`
// row, `ls --json`, the TUI runners table and detail, and the WebUI through
// the wasm bridge. One set of functions, so the thresholds and the stale rule
// cannot differ between them.

// HostStatsStaleAfter is how old a reading may be before it is shown as stale.
// A runner sends one every 30 s, so this is three missed readings: the runner
// is still connected (its row is there) but has stopped reporting, or is too
// starved to.
const HostStatsStaleAfter = 90 * time.Second

// HostReading is one machine's latest reading and how long ago the server
// received it (its own clock). Stats nil: none reported -- a runner that has
// sent none yet, one older than host_stats, or a server older than it.
type HostReading struct {
	Stats *protocol.HostStats
	// CPU is how busy each logical CPU was, read with Stats; nil: not reported
	// -- the first reading of a process, an OS without the counters, or a
	// runner or server older than host_cpu_usage.
	CPU *protocol.HostCpuUsage
	// Machine is what kind of machine it is; nil: not reported (a runner or
	// server older than host_machine).
	Machine *protocol.MachineKind
	Age     time.Duration
}

// RunnerHostReading is r's reading.
func RunnerHostReading(r protocol.RunnerInfo) HostReading {
	if !r.HostStatsPresent() {
		return HostReading{}
	}
	h := HostReading{Stats: r.HostStats()}
	if r.HostCpuUsagePresent() {
		h.CPU = r.HostCpuUsage()
	}
	if r.MachineKindPresent() {
		h.Machine = r.MachineKind()
	}
	if a := r.HostStatsAgeMs(); a != nil {
		h.Age = time.Duration(*a) * time.Millisecond
	}
	return h
}

// ServerHostReading is the server's reading of its own machine.
func ServerHostReading(lr *protocol.ListResultBody) HostReading {
	if lr == nil || !lr.ServerHostStatsPresent() {
		return HostReading{}
	}
	h := HostReading{Stats: lr.ServerHostStats()}
	if lr.ServerHostCpuUsagePresent() {
		h.CPU = lr.ServerHostCpuUsage()
	}
	if lr.ServerMachineKindPresent() {
		h.Machine = lr.ServerMachineKind()
	}
	if a := lr.ServerHostStatsAgeMs(); a != nil {
		h.Age = time.Duration(*a) * time.Millisecond
	}
	return h
}

// Reported reports whether there is a reading at all.
func (h HostReading) Reported() bool { return h.Stats != nil }

// Stale reports a reading older than HostStatsStaleAfter.
func (h HostReading) Stale() bool { return h.Stats != nil && h.Age > HostStatsStaleAfter }

// Load is the three load averages, false when this machine's OS reports none
// (Windows).
func (h HostReading) Load() ([3]float64, bool) {
	if h.Stats == nil || !h.Stats.LoadPresent() {
		return [3]float64{}, false
	}
	m := func(p *uint32) float64 {
		if p == nil {
			return 0
		}
		return float64(*p) / 1000
	}
	return [3]float64{m(h.Stats.Load1Milli()), m(h.Stats.Load5Milli()), m(h.Stats.Load15Milli())}, true
}

// Mem is total and available memory in bytes, false when not reported.
func (h HostReading) Mem() (total, avail uint64, ok bool) {
	if h.Stats == nil || !h.Stats.MemPresent() {
		return 0, 0, false
	}
	return deref64(h.Stats.MemTotal()), deref64(h.Stats.MemAvailable()), true
}

// Disk is total and free bytes of the reported filesystem, false when not
// reported.
func (h HostReading) Disk() (total, free uint64, ok bool) {
	if h.Stats == nil || !h.Stats.DiskPresent() {
		return 0, 0, false
	}
	return deref64(h.Stats.DiskTotal()), deref64(h.Stats.DiskFree()), true
}

// Tmp is total and free bytes of the filesystem holding the temp dir, and
// whether it is memory (tmpfs); false when not reported (an OS or a runner or
// server that does not send it).
func (h HostReading) Tmp() (total, free uint64, ram, ok bool) {
	if h.Stats == nil || !h.Stats.TmpPresent() {
		return 0, 0, false, false
	}
	return deref64(h.Stats.TmpTotal()), deref64(h.Stats.TmpFree()), h.Stats.TmpRam(), true
}

// Uptime is the time since the machine booted, false when not reported.
func (h HostReading) Uptime() (time.Duration, bool) {
	if h.Stats == nil || !h.Stats.UptimePresent() {
		return 0, false
	}
	return time.Duration(deref64(h.Stats.UptimeS())) * time.Second, true
}

// CPUs is the logical CPU count of the sampling process.
func (h HostReading) CPUs() int {
	if h.Stats == nil {
		return 0
	}
	return int(h.Stats.CpuCount)
}

// machineNames is each VM kind's word in `ls` and its JSON, and its name in the
// detail views.
var machineNames = map[protocol.MachineKind]struct{ word, name string }{
	protocol.MachineKind_Kvm:         {"kvm", "KVM"},
	protocol.MachineKind_Firecracker: {"firecracker", "Firecracker (KVM)"},
	protocol.MachineKind_Hyperv:      {"hyperv", "Hyper-V"},
	protocol.MachineKind_Wsl2:        {"wsl2", "WSL2 (Hyper-V)"},
	protocol.MachineKind_Vmware:      {"vmware", "VMware"},
	protocol.MachineKind_Virtualbox:  {"virtualbox", "VirtualBox"},
	protocol.MachineKind_Xen:         {"xen", "Xen"},
	protocol.MachineKind_Qemu:        {"qemu", "QEMU, no sign of KVM"},
	protocol.MachineKind_OtherVm:     {"other_vm", "of a kind it does not name"},
}

// VM is whether the machine is a VM and, for one, its kind's word; known is
// false when it was not reported or the machine shows no sign either
// way. A kind this build does not know is one of the latter.
func (h HostReading) VM() (kind string, vm, known bool) {
	if h.Machine == nil {
		return "", false, false
	}
	if *h.Machine == protocol.MachineKind_Physical {
		return "", false, true
	}
	n, ok := machineNames[*h.Machine]
	return n.word, ok, ok
}

// vmWord is the `ls` form: the kind, "no", "unknown", or "n/a" when not
// reported.
func (h HostReading) vmWord() string {
	kind, vm, known := h.VM()
	switch {
	case h.Machine == nil:
		return "n/a"
	case !known:
		return "unknown"
	case vm:
		return kind
	}
	return "no"
}

// vmDetail is the detail views' form.
func (h HostReading) vmDetail() string {
	switch h.vmWord() {
	case "n/a":
		return "n/a (a runner or server older than it)"
	case "unknown":
		return "unknown (the machine shows no sign either way)"
	case "no":
		return "no, as far as the machine shows"
	}
	return "yes, " + machineNames[*h.Machine].name
}

// CPUUsage is each logical CPU's busy percent in the OS's order, their
// average, and the busiest (its index and percent); false when not reported.
// No threshold: one CPU at 100% is a working program.
func (h HostReading) CPUUsage() (u HostCPUUsage, ok bool) {
	if h.CPU == nil || len(h.CPU.Percent) == 0 {
		return HostCPUUsage{}, false
	}
	u.PerCPU = h.CPU.Percent
	u.Interval = time.Duration(h.CPU.IntervalMs) * time.Millisecond
	sum := 0
	for i, p := range u.PerCPU {
		sum += int(p)
		if int(p) > u.Max {
			u.Max, u.Busiest = int(p), i
		}
	}
	u.Avg = (sum + len(u.PerCPU)/2) / len(u.PerCPU)
	return u, true
}

// HostCPUUsage is HostReading.CPUUsage's answer.
type HostCPUUsage struct {
	PerCPU   []uint8
	Avg      int
	Max      int
	Busiest  int           // the index of the first CPU at Max
	Interval time.Duration // what the percents are averages over
}

// The warn thresholds (issue 9907147f): load1 over twice the CPUs, under 10%
// of memory available, under 10% of the disk free. Each is false when the
// value is not reported -- a missing number warns of nothing.

// LoadHigh reports load1 > 2 x CPUs.
func (h HostReading) LoadHigh() bool {
	l, ok := h.Load()
	return ok && h.CPUs() > 0 && l[0] > 2*float64(h.CPUs())
}

// MemLow reports available memory under 10% of the total.
func (h HostReading) MemLow() bool {
	t, a, ok := h.Mem()
	return ok && t > 0 && a*10 < t
}

// DiskLow reports free disk under 10% of the total.
func (h HostReading) DiskLow() bool {
	t, f, ok := h.Disk()
	return ok && t > 0 && f*10 < t
}

// TmpHigh reports a temp dir under 10% free, or one in memory whose used bytes
// are over a quarter of the machine's memory: a tmpfs fills toward its own
// limit long after it has taken the RAM the agents were short of (a guest of
// 2.9 GB held 1.2 GB there and its swap was full, 2026-12-21).
func (h HostReading) TmpHigh() bool {
	t, f, ram, ok := h.Tmp()
	if !ok || t == 0 {
		return false
	}
	if f*10 < t {
		return true
	}
	mt, _, memOK := h.Mem()
	return ram && memOK && mt > 0 && (t-min(f, t))*4 > mt
}

// usedPct is the used share of total as a whole percent.
func usedPct(total, left uint64) int {
	if total == 0 || left > total {
		return 0
	}
	return int((total - left) * 100 / total)
}

// MemUsedPct / DiskUsedPct are the used percentages the gauges fill to.
func (h HostReading) MemUsedPct() (int, bool) {
	t, a, ok := h.Mem()
	return usedPct(t, a), ok
}

func (h HostReading) DiskUsedPct() (int, bool) {
	t, f, ok := h.Disk()
	return usedPct(t, f), ok
}

func (h HostReading) TmpUsedPct() (int, bool) {
	t, f, _, ok := h.Tmp()
	return usedPct(t, f), ok
}

// ramMark is " ram" for a temp dir in memory.
func ramMark(ram bool) string {
	if ram {
		return " ram"
	}
	return ""
}

func warnMark(b bool) string {
	if b {
		return "!"
	}
	return ""
}

// Fields is the `ls` row form: every value, the thresholds crossed marked
// "!", the age always (stale marked), and "n/a" for a value this machine does
// not report. No reading at all is stats=unreported.
//
//	load=1.20,0.98,0.75(8cpu) cpu=23%(max 100%) mem=87%(13.6G/15.6G) disk=74%(348G/468G) tmp=64%!(5.0G/7.7G ram) up=3d4h vm=kvm stats_age=12s
func (h HostReading) Fields() string {
	if !h.Reported() {
		return "stats=unreported"
	}
	var b strings.Builder
	if l, ok := h.Load(); ok {
		fmt.Fprintf(&b, "load=%.2f,%.2f,%.2f(%dcpu)%s", l[0], l[1], l[2], h.CPUs(), warnMark(h.LoadHigh()))
	} else {
		fmt.Fprintf(&b, "load=n/a(%dcpu)", h.CPUs())
	}
	if u, ok := h.CPUUsage(); ok {
		fmt.Fprintf(&b, " cpu=%d%%(max %d%%)", u.Avg, u.Max)
	} else {
		b.WriteString(" cpu=n/a")
	}
	if t, a, ok := h.Mem(); ok {
		fmt.Fprintf(&b, " mem=%d%%%s(%s/%s)", usedPct(t, a), warnMark(h.MemLow()), compactBytes(t-min(a, t)), compactBytes(t))
	} else {
		b.WriteString(" mem=n/a")
	}
	if t, f, ok := h.Disk(); ok {
		fmt.Fprintf(&b, " disk=%d%%%s(%s/%s)", usedPct(t, f), warnMark(h.DiskLow()), compactBytes(t-min(f, t)), compactBytes(t))
	} else {
		b.WriteString(" disk=n/a")
	}
	if t, f, ram, ok := h.Tmp(); ok {
		fmt.Fprintf(&b, " tmp=%d%%%s(%s/%s%s)", usedPct(t, f), warnMark(h.TmpHigh()), compactBytes(t-min(f, t)), compactBytes(t), ramMark(ram))
	} else {
		b.WriteString(" tmp=n/a")
	}
	if up, ok := h.Uptime(); ok {
		b.WriteString(" up=" + compactDuration(up))
	} else {
		b.WriteString(" up=n/a")
	}
	b.WriteString(" vm=" + h.vmWord())
	fmt.Fprintf(&b, " stats_age=%s", compactDuration(h.Age))
	if h.Stale() {
		b.WriteString("(stale)")
	}
	return b.String()
}

// Cell is the TUI table form, load1/CPUs, the CPUs' average and busiest busy
// percent, then memory, disk and temp dir USED percent, a crossed threshold
// marked "!", "-" for a value not reported, "stale " first so a narrowed
// column keeps it:
//
//	1.20/8 23/100% 87% 74% 64%!
func (h HostReading) Cell() string {
	if !h.Reported() {
		return "unreported"
	}
	var b strings.Builder
	if h.Stale() {
		b.WriteString("stale ")
	}
	if l, ok := h.Load(); ok {
		fmt.Fprintf(&b, "%.2f%s/%d", l[0], warnMark(h.LoadHigh()), h.CPUs())
	} else {
		fmt.Fprintf(&b, "-/%d", h.CPUs())
	}
	if u, ok := h.CPUUsage(); ok {
		fmt.Fprintf(&b, " %d/%d%%", u.Avg, u.Max)
	} else {
		b.WriteString(" -")
	}
	if p, ok := h.MemUsedPct(); ok {
		fmt.Fprintf(&b, " %d%%%s", p, warnMark(h.MemLow()))
	} else {
		b.WriteString(" -")
	}
	if p, ok := h.DiskUsedPct(); ok {
		fmt.Fprintf(&b, " %d%%%s", p, warnMark(h.DiskLow()))
	} else {
		b.WriteString(" -")
	}
	if p, ok := h.TmpUsedPct(); ok {
		fmt.Fprintf(&b, " %d%%%s", p, warnMark(h.TmpHigh()))
	} else {
		b.WriteString(" -")
	}
	return b.String()
}

// HostCellTitle is the TUI column header the Cell values sit under. As wide
// as the common value ("1.20/8 23/100% 87% 74% 64%" is 26), because the TUI's
// column fitting never shrinks a column below its header.
const HostCellTitle = "Load CPU/max Mem% Disk% Tmp%"

// DetailLines is the long form for a detail view, one "label: value" per
// line, labels unpadded (the caller aligns them). disk names what it measured:
// for a runner the fullest filesystem holding one of its roots, for the
// server the one holding its data dir.
func (h HostReading) DetailLines(diskWhat string) [][2]string {
	if !h.Reported() {
		return [][2]string{{"machine", "unreported (no reading yet, or a runner or server older than host_stats)"}}
	}
	age := "read " + compactDuration(h.Age) + " ago"
	if h.Stale() {
		age += fmt.Sprintf(" -- STALE: nothing newer for over %s", compactDuration(HostStatsStaleAfter))
	}
	out := [][2]string{{"machine", age}}
	if l, ok := h.Load(); ok {
		v := fmt.Sprintf("%.2f %.2f %.2f (1/5/15 min) over %d CPUs", l[0], l[1], l[2], h.CPUs())
		if h.LoadHigh() {
			v += "  HIGH: 1-min load over twice the CPUs"
		}
		out = append(out, [2]string{"load", v})
	} else {
		out = append(out, [2]string{"load", fmt.Sprintf("n/a (this OS reports no load average); %d CPUs", h.CPUs())})
	}
	if u, ok := h.CPUUsage(); ok {
		out = append(out, [2]string{"cpu", fmt.Sprintf("%d%% busy on average, the busiest cpu%d at %d%%, over the %s before the reading", u.Avg, u.Busiest, u.Max, compactDuration(u.Interval.Round(time.Second)))})
		out = append(out, cpuLines(u.PerCPU)...)
	} else {
		out = append(out, [2]string{"cpu", "n/a (none until a second reading, or not reported by this OS, runner or server)"})
	}
	if t, a, ok := h.Mem(); ok {
		v := fmt.Sprintf("%s of %s used (%d%%), %s available", compactBytes(t-min(a, t)), compactBytes(t), usedPct(t, a), compactBytes(a))
		if h.MemLow() {
			v += "  LOW: under 10% available"
		}
		out = append(out, [2]string{"memory", v})
	} else {
		out = append(out, [2]string{"memory", "n/a"})
	}
	if t, f, ok := h.Disk(); ok {
		v := fmt.Sprintf("%s of %s used (%d%%), %s free -- %s", compactBytes(t-min(f, t)), compactBytes(t), usedPct(t, f), compactBytes(f), diskWhat)
		if h.DiskLow() {
			v += "  LOW: under 10% free"
		}
		out = append(out, [2]string{"disk", v})
	} else {
		out = append(out, [2]string{"disk", "n/a"})
	}
	if t, f, ram, ok := h.Tmp(); ok {
		where := "on disk"
		if ram {
			where = "in memory (tmpfs)"
			if mt, _, memOK := h.Mem(); memOK && mt > 0 {
				where += fmt.Sprintf(", %d%% of the machine's memory", (t-min(f, t))*100/mt)
			}
		}
		v := fmt.Sprintf("%s of %s used (%d%%), %s free -- the temp dir, %s", compactBytes(t-min(f, t)), compactBytes(t), usedPct(t, f), compactBytes(f), where)
		if h.TmpHigh() {
			v += "  HIGH: under 10% free, or in memory and over a quarter of it"
		}
		out = append(out, [2]string{"tmp", v})
	} else {
		out = append(out, [2]string{"tmp", "n/a"})
	}
	if up, ok := h.Uptime(); ok {
		out = append(out, [2]string{"uptime", compactDuration(up)})
	} else {
		out = append(out, [2]string{"uptime", "n/a"})
	}
	out = append(out, [2]string{"vm", h.vmDetail()})
	return out
}

// cpusPerLine keeps a detail line inside a narrow popup.
const cpusPerLine = 8

// cpuLines is every CPU's percent, cpusPerLine to a line labelled with the
// range it covers: {"cpu0-7", "  5%  12% 100% ..."}.
func cpuLines(per []uint8) [][2]string {
	var out [][2]string
	for from := 0; from < len(per); from += cpusPerLine {
		to := min(from+cpusPerLine, len(per))
		label := fmt.Sprintf("cpu%d-%d", from, to-1)
		if to-1 == from {
			label = fmt.Sprintf("cpu%d", from)
		}
		cells := make([]string, 0, cpusPerLine)
		for _, p := range per[from:to] {
			cells = append(cells, fmt.Sprintf("%3d%%", p))
		}
		out = append(out, [2]string{label, strings.Join(cells, " ")})
	}
	return out
}

// What a reading's disk figure measured, per kind of machine.
const (
	RunnerDiskWhat = "the fullest filesystem holding one of its roots"
	ServerDiskWhat = "the filesystem holding the server's data dir"
)

func deref64(p *uint64) uint64 {
	if p == nil {
		return 0
	}
	return *p
}

// compactBytes is n in binary units with one decimal below 100: 15.6G, 468G,
// 512M. Units are powers of 1024, spelled without the "i" to stay short; the
// detail views and the JSON carry the exact byte counts.
func compactBytes(n uint64) string {
	units := []string{"B", "K", "M", "G", "T", "P"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%dB", n)
	}
	if v < 100 {
		return fmt.Sprintf("%.1f%s", v, units[i])
	}
	return fmt.Sprintf("%.0f%s", v, units[i])
}

// compactDuration is d as its two largest units: 12s, 4m30s, 3h5m, 3d4h.
func compactDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int64(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm%ds", s/60, s%60)
	case s < 86400:
		return fmt.Sprintf("%dh%dm", s/3600, (s%3600)/60)
	}
	return fmt.Sprintf("%dd%dh", s/86400, (s%86400)/3600)
}

// HostStatsJSON is a reading in `ls --json` (runners[].host_stats and
// server_host_stats): exact numbers, null for a value not reported, the age
// and the thresholds as the human forms judge them. The whole object is null
// when there is no reading.
type HostStatsJSON struct {
	CPUCount int      `json:"cpu_count"`
	Load1    *float64 `json:"load1"`
	Load5    *float64 `json:"load5"`
	Load15   *float64 `json:"load15"`
	// Whole percents, busy over cpu_interval_ms: the average, the busiest and
	// each logical CPU.
	CPUPercent    *int    `json:"cpu_percent"`
	CPUMaxPercent *int    `json:"cpu_max_percent"`
	CPUPerCore    []int   `json:"cpu_per_core"`
	CPUIntervalMs *int64  `json:"cpu_interval_ms"`
	MemTotal      *uint64 `json:"mem_total"`
	MemAvailable  *uint64 `json:"mem_available"`
	DiskTotal     *uint64 `json:"disk_total"`
	DiskFree      *uint64 `json:"disk_free"`
	TmpTotal      *uint64 `json:"tmp_total"`
	TmpFree       *uint64 `json:"tmp_free"`
	TmpRAM        *bool   `json:"tmp_ram"`
	UptimeS       *uint64 `json:"uptime_s"`
	// VM: is the machine a VM; null when not reported or not known. VMKind is
	// its kind (kvm, firecracker, hyperv, wsl2, vmware, virtualbox, xen, qemu,
	// other_vm), null unless vm is true.
	VM       *bool   `json:"vm"`
	VMKind   *string `json:"vm_kind"`
	AgeMs    int64   `json:"age_ms"`
	Stale    bool    `json:"stale"`
	LoadHigh bool    `json:"load_high"`
	MemLow   bool    `json:"mem_low"`
	DiskLow  bool    `json:"disk_low"`
	TmpHigh  bool    `json:"tmp_high"`
}

// JSON is h as HostStatsJSON; nil when there is no reading.
func (h HostReading) JSON() *HostStatsJSON {
	if !h.Reported() {
		return nil
	}
	j := &HostStatsJSON{
		CPUCount: h.CPUs(),
		AgeMs:    h.Age.Milliseconds(),
		Stale:    h.Stale(),
		LoadHigh: h.LoadHigh(),
		MemLow:   h.MemLow(),
		DiskLow:  h.DiskLow(),
		TmpHigh:  h.TmpHigh(),
	}
	if l, ok := h.Load(); ok {
		j.Load1, j.Load5, j.Load15 = &l[0], &l[1], &l[2]
	}
	if u, ok := h.CPUUsage(); ok {
		// []int: encoding/json writes a []uint8 as base64.
		per := make([]int, len(u.PerCPU))
		for i, p := range u.PerCPU {
			per[i] = int(p)
		}
		ms := u.Interval.Milliseconds()
		j.CPUPercent, j.CPUMaxPercent, j.CPUPerCore, j.CPUIntervalMs = &u.Avg, &u.Max, per, &ms
	}
	if t, a, ok := h.Mem(); ok {
		j.MemTotal, j.MemAvailable = &t, &a
	}
	if t, f, ok := h.Disk(); ok {
		j.DiskTotal, j.DiskFree = &t, &f
	}
	if t, f, ram, ok := h.Tmp(); ok {
		j.TmpTotal, j.TmpFree, j.TmpRAM = &t, &f, &ram
	}
	if up, ok := h.Uptime(); ok {
		s := uint64(up / time.Second)
		j.UptimeS = &s
	}
	if kind, vm, known := h.VM(); known {
		j.VM = &vm
		if vm {
			j.VMKind = &kind
		}
	}
	return j
}

// HostGauge is one bar of a graphical machine reading (the WebUI's runners
// rows): Fill is how full the bar is, 0..100, Text the number beside it, Warn
// a crossed threshold. Present false: the value is not reported, Text says so
// and Fill is 0.
type HostGauge struct {
	Name    string
	Text    string
	Fill    int
	Warn    bool
	Present bool
}

// Gauges is load, CPU, memory, disk and the temp dir as bars. Load fills
// against twice the CPUs, the point where it warns; CPU to the average over
// the logical CPUs, with the busiest in its text, and never warns; memory, disk and the temp dir fill
// to their used share and warn past 90% (the temp dir also when it is memory
// holding over a quarter of the machine's, TmpHigh).
func (h HostReading) Gauges() []HostGauge {
	out := make([]HostGauge, 0, 5)
	if l, ok := h.Load(); ok && h.CPUs() > 0 {
		fill := int(l[0] * 100 / (2 * float64(h.CPUs())))
		out = append(out, HostGauge{Name: "load", Text: fmt.Sprintf("%.2f/%d cpu", l[0], h.CPUs()), Fill: min(fill, 100), Warn: h.LoadHigh(), Present: true})
	} else {
		out = append(out, HostGauge{Name: "load", Text: fmt.Sprintf("n/a (%d cpu)", h.CPUs())})
	}
	if u, ok := h.CPUUsage(); ok {
		out = append(out, HostGauge{Name: "cpu", Text: fmt.Sprintf("%d%% (max %d%%)", u.Avg, u.Max), Fill: u.Avg, Present: true})
	} else {
		out = append(out, HostGauge{Name: "cpu", Text: "n/a"})
	}
	if t, a, ok := h.Mem(); ok {
		p := usedPct(t, a)
		out = append(out, HostGauge{Name: "mem", Text: fmt.Sprintf("%d%% of %s", p, compactBytes(t)), Fill: p, Warn: h.MemLow(), Present: true})
	} else {
		out = append(out, HostGauge{Name: "mem", Text: "n/a"})
	}
	if t, f, ok := h.Disk(); ok {
		p := usedPct(t, f)
		out = append(out, HostGauge{Name: "disk", Text: fmt.Sprintf("%d%% of %s", p, compactBytes(t)), Fill: p, Warn: h.DiskLow(), Present: true})
	} else {
		out = append(out, HostGauge{Name: "disk", Text: "n/a"})
	}
	if t, f, ram, ok := h.Tmp(); ok {
		p := usedPct(t, f)
		out = append(out, HostGauge{Name: "tmp", Text: fmt.Sprintf("%d%% of %s%s", p, compactBytes(t), ramMark(ram)), Fill: p, Warn: h.TmpHigh(), Present: true})
	} else {
		out = append(out, HostGauge{Name: "tmp", Text: "n/a"})
	}
	return out
}
