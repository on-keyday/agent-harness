//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// RunConfig is what the wrapper decided for one run, written as JSON and
// read by `sandbox-vm run --config FILE`. Writable is relative to Worktree.
type RunConfig struct {
	RunDir      string   `json:"run_dir"`
	Worktree    string   `json:"worktree"`
	GitCommon   string   `json:"git_common"`
	Kernel      string   `json:"kernel"`
	Firecracker string   `json:"firecracker"`
	Rootfs      string   `json:"rootfs"`
	ProxyBin    string   `json:"proxy_bin"`
	ProxyLog    string   `json:"proxy_log"`
	RescueDir   string   `json:"rescue_dir"`
	TaskID      string   `json:"task_id"`
	ProxyEnv    []string `json:"proxy_env"`
	Env         []string `json:"env"`
	Argv        []string `json:"argv"`
	Writable    []string `json:"writable"`
	UID         int      `json:"uid"`
	GID         int      `json:"gid"`
	Vcpus       int      `json:"vcpus"`
	MemMiB      int      `json:"mem_mib"`
	ProxyPort   int      `json:"proxy_port"`
	Home        string   `json:"home"`
	ByteLimit   int64    `json:"byte_limit"`
}

func loadConfig(path string) (RunConfig, error) {
	var c RunConfig
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	for name, p := range map[string]string{"run_dir": c.RunDir, "worktree": c.Worktree, "git_common": c.GitCommon,
		"kernel": c.Kernel, "firecracker": c.Firecracker, "rootfs": c.Rootfs, "proxy_bin": c.ProxyBin, "proxy_log": c.ProxyLog} {
		if !filepath.IsAbs(p) {
			return c, fmt.Errorf("%s: %s must be an absolute path", path, name)
		}
	}
	if len(c.Argv) == 0 || c.Vcpus < 1 || c.MemMiB < 128 || c.ProxyPort < 1 {
		return c, errors.New("config: argv, vcpus, mem_mib (>= 128) and proxy_port are required")
	}
	return c, nil
}

// The disks as the jailed firecracker sees them.
const (
	jailKernel   = "/kernel"
	jailRootfs   = "/disks/rootfs.ext4"
	jailWorktree = "/disks/worktree.ext4"
	jailGit      = "/disks/git.ext4"
	jailVsockDir = "/run/vsock"
)

func firecrackerConfig(c RunConfig) ([]byte, error) {
	type drive struct {
		ID   string `json:"drive_id"`
		Path string `json:"path_on_host"`
		Root bool   `json:"is_root_device"`
		RO   bool   `json:"is_read_only"`
	}
	v := map[string]any{
		"boot-source": map[string]string{
			"kernel_image_path": jailKernel,
			"boot_args":         "console=ttyS0 reboot=k panic=1 pci=off quiet init=/sbin/sandbox-vm-init",
		},
		"drives": []drive{
			{"rootfs", jailRootfs, true, true},
			{"worktree", jailWorktree, false, false},
			{"git", jailGit, false, true},
		},
		"machine-config":     map[string]int{"vcpu_count": c.Vcpus, "mem_size_mib": c.MemMiB},
		"network-interfaces": []map[string]string{{"iface_id": "eth0", "guest_mac": "06:00:AC:10:00:02", "host_dev_name": tapName}},
		"vsock":              map[string]any{"guest_cid": 3, "uds_path": jailVsockDir + "/v.sock"},
	}
	return json.MarshalIndent(v, "", "  ")
}

// manifestFor is the guest's manifest: the agent's argv and env (with the
// proxy as entrypoint.sh points the agent at it), and the disks at their
// host paths, so git's worktree links and cwd-keyed state resolve as on the
// host.
func manifestFor(c RunConfig, tty bool, rows, cols uint16) sandboxvm.Manifest {
	proxy := "http://" + tapHost + ":" + strconv.Itoa(c.ProxyPort)
	env := append(append([]string{}, c.Env...),
		"HTTPS_PROXY="+proxy, "HTTP_PROXY="+proxy, "https_proxy="+proxy, "http_proxy="+proxy, "NO_PROXY=", "no_proxy=")
	return sandboxvm.Manifest{
		UID: c.UID, GID: c.GID, Home: c.Home, Cwd: c.Worktree, Env: env, Argv: c.Argv,
		TTY: tty, Rows: rows, Cols: cols,
		Mounts: []sandboxvm.Mount{
			{Device: "/dev/vdb", Path: c.Worktree},
			{Device: "/dev/vdc", Path: c.GitCommon, ReadOnly: true},
		},
		Addr: guestAddr, Gateway: tapHost, Worktree: c.Worktree, Writable: c.Writable, SyncLimit: c.ByteLimit,
	}
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }
