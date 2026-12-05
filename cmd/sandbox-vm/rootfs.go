//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// rootfsName is the cache file for an image and a guest helper:
// rootfs-<image ID, 12>-<sha256 of the helper, 12>.ext4.
func rootfsName(imageID, initPath string) (string, error) {
	id := strings.TrimPrefix(imageID, "sha256:")
	if len(id) < 12 {
		return "", fmt.Errorf("image ID %q is too short", imageID)
	}
	f, err := os.Open(initPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "rootfs-" + id[:12] + "-" + hex.EncodeToString(h.Sum(nil))[:12] + ".ext4", nil
}

// rootfsMain prints the path of the cached rootfs image for --image and
// --init, building it first when absent. Builders serialize on a lock file,
// so concurrent first runs build once; a build goes to <name>.tmp and is
// renamed into place, so nobody sees half an image.
func rootfsMain(args []string) error {
	fs := flag.NewFlagSet("rootfs", flag.ContinueOnError)
	image := fs.String("image", "", "podman image ID")
	initPath := fs.String("init", "", "the static guest helper (bin/sandbox-vm-init)")
	cache := fs.String("cache", "", "the cache directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *image == "" || *initPath == "" || !filepath.IsAbs(*cache) {
		return errors.New("--image, --init and an absolute --cache are required")
	}
	name, err := rootfsName(*image, *initPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*cache, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(*cache, "rootfs.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	sweepRootfsLeftovers(*cache)
	final := filepath.Join(*cache, name)
	if _, err := os.Stat(final); err == nil {
		fmt.Println(final)
		return nil
	}
	if err := buildRootfs(*image, *initPath, *cache, final); err != nil {
		return err
	}
	// Older images of the same image ID (another helper build) go.
	prefix := name[:len("rootfs-")+12]
	if old, _ := filepath.Glob(filepath.Join(*cache, prefix+"-*.ext4")); old != nil {
		for _, o := range old {
			if o != final {
				os.Remove(o)
			}
		}
	}
	fmt.Println(final)
	return nil
}

// buildRootfs unpacks the image inside podman's user namespace (so files
// stay root-owned in the image), adds the helper as /sbin/sandbox-vm-init and
// makes an ext4 image of it with mkfs.ext4 -d (spec §2, §4.4).
func buildRootfs(image, initPath, cache, final string) error {
	stage, err := os.MkdirTemp(cache, "stage-")
	if err != nil {
		return err
	}
	tmp := final + ".tmp"
	defer func() {
		exec.Command("podman", "unshare", "rm", "-rf", stage).Run()
		os.Remove(tmp)
	}()
	out, err := exec.Command("podman", "create", "--label", rootfsLabel, image, "true").Output()
	if err != nil {
		return fmt.Errorf("podman create %s: %w", image, err)
	}
	cid := strings.TrimSpace(string(out))
	defer exec.Command("podman", "rm", "-f", cid).Run()
	export := exec.Command("podman", "export", cid)
	untar := exec.Command("podman", "unshare", "tar", "-C", stage, "-xf", "-")
	pipe, err := export.StdoutPipe()
	if err != nil {
		return err
	}
	untar.Stdin = pipe
	untar.Stderr = os.Stderr
	if err := export.Start(); err != nil {
		return err
	}
	if err := untar.Run(); err != nil {
		export.Wait()
		return fmt.Errorf("unpacking the image: %w", err)
	}
	if err := export.Wait(); err != nil {
		return fmt.Errorf("podman export: %w", err)
	}
	if err := run("podman", "unshare", "sh", "-c", `mkdir -p "$1/sbin" && cp "$2" "$1/sbin/sandbox-vm-init" && chmod 0755 "$1/sbin/sandbox-vm-init"`,
		"sh", stage, initPath); err != nil {
		return err
	}
	du, err := exec.Command("podman", "unshare", "du", "-sb", stage).Output()
	if err != nil {
		return fmt.Errorf("du: %w", err)
	}
	used, err := strconv.ParseInt(strings.Fields(string(du))[0], 10, 64)
	if err != nil {
		return err
	}
	size := used*13/10 + 256<<20
	if err := os.WriteFile(tmp, nil, 0o600); err != nil {
		return err
	}
	if err := os.Truncate(tmp, size); err != nil {
		return err
	}
	if err := run("podman", "unshare", "mkfs.ext4", "-q", "-F", "-d", stage, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// rootfsLabel marks the containers a build creates, so one an interrupted
// build left is found and removed by the next.
const rootfsLabel = "harness.sandbox-vm-rootfs=1"

// sweepRootfsLeftovers removes what an interrupted build left (its defers
// never ran): stage directories (files owned inside podman's user namespace,
// hence `podman unshare rm`), half-written images and labelled containers.
// It runs under the cache lock, so no build is in progress (review 2, I4).
func sweepRootfsLeftovers(cache string) {
	stages, _ := filepath.Glob(filepath.Join(cache, "stage-*"))
	if len(stages) > 0 {
		exec.Command("podman", append([]string{"unshare", "rm", "-rf"}, stages...)...).Run()
	}
	tmps, _ := filepath.Glob(filepath.Join(cache, "*.tmp"))
	for _, t := range tmps {
		os.Remove(t)
	}
	if out, err := exec.Command("podman", "ps", "-a", "-q", "--filter", "label="+rootfsLabel).Output(); err == nil {
		if ids := strings.Fields(string(out)); len(ids) > 0 {
			exec.Command("podman", append([]string{"rm", "-f"}, ids...)...).Run()
		}
	}
}
