#!/usr/bin/env bash
# Set up the Firecracker runtime (--agent-arg --runtime=firecracker) on this
# host, and say what is still missing.
#
#   scripts/sandbox/firecracker-setup.sh            install, configure, check
#   scripts/sandbox/firecracker-setup.sh --check    check only; change nothing
#   scripts/sandbox/firecracker-setup.sh --force    also replace settings that
#                                                   point at another existing file
#
# Install: the Firecracker release binary (checksum from the release) and the
# Firecracker CI's guest kernel (checksum pinned here) into
# <state>/harness/sandbox/firecracker/<version>/, then HARNESS_SANDBOX_FIRECRACKER
# and HARNESS_SANDBOX_FC_KERNEL in ~/.config/harness/sandbox.conf (read on every
# start: no runner restart). Check: everything the wrapper refuses to start
# without, all listed at once. It installs no package. Exit 0 when nothing is
# missing, 1 when something is, 2 on a usage error or an unsupported machine.
#
# The kernel comes from the bucket Firecracker's own CI uses, not a release:
# its URL may change. Pinned: a different file is refused, never used.
set -euo pipefail

check_only=0 force=0
for a in "$@"; do
  case "$a" in
    --check) check_only=1 ;;
    --force) force=1 ;;
    -h|--help) sed -n '2,19p' "$0"; exit 0 ;;
    *) echo "firecracker-setup: unknown argument $a (see --help)" >&2; exit 2 ;;
  esac
done

sandbox_dir=$(cd "$(dirname "$(readlink -f "$0")")" && pwd)
repo=$(cd "$sandbox_dir/../.." && pwd)
# shellcheck source=../harness_dirs.sh
. "$repo/scripts/harness_dirs.sh"
harness_dirs "$HOME"

fc_version=v1.18.0
kernel_name=vmlinux-6.1.155
kernel_base=https://s3.amazonaws.com/spec.ccfc.min/firecracker-ci/v1.15
release_base=https://github.com/firecracker-microvm/firecracker/releases/download/$fc_version
arch=$(uname -m)
case "$arch" in
  x86_64)  kernel_sha=e20e46d0c36c55c0d1014eb20576171b3f3d922260d9f792017aeff53af3d4f2 ;;
  aarch64) kernel_sha=e3544b10603acbf3db492cb52e000d22ba202cb4b63b9add027565683e11c591 ;;
  *) echo "firecracker-setup: no Firecracker build for $arch" >&2; exit 2 ;;
esac
kernel_sha=${SANDBOX_FC_SETUP_TEST_KERNEL_SHA256:-$kernel_sha} # test seam

dest="$harness_state_dir/sandbox/firecracker/$fc_version"
fc_path="$dest/firecracker"
kernel_path="$dest/$kernel_name"
conf="$harness_config_dir/sandbox.conf"

sha_of() { sha256sum "$1" | cut -d' ' -f1; }
tilde() { case "$1" in "$HOME"/*) printf '~/%s' "${1#"$HOME"/}" ;; *) printf %s "$1" ;; esac; }
untilde() { case "$1" in "~/"*) printf '%s/%s' "$HOME" "${1#\~/}" ;; *) printf %s "$1" ;; esac; }

# conf_get KEY: the last KEY=VALUE of sandbox.conf, as the wrapper reads it.
conf_get() {
  [ -f "$conf" ] || return 0
  sed -n "s/^[[:space:]]*$1=//p" "$conf" | tail -n1
}

# conf_set KEY PATH: replace KEY's line, or append it; other lines kept.
conf_set() {
  local key=$1 value tmp
  value=$(tilde "$2")
  mkdir -p "$harness_config_dir"
  tmp=$(mktemp "$conf.XXXXXX")
  if [ -f "$conf" ] && grep -q "^[[:space:]]*$key=" "$conf"; then
    awk -v k="$key" -v v="$value" '
      $0 ~ "^[[:space:]]*" k "=" { if (!done) print k "=" v; done = 1; next }
      { print }' "$conf" >"$tmp"
  else
    { [ -f "$conf" ] && cat "$conf"; echo "$key=$value"; } >"$tmp"
  fi
  chmod 600 "$tmp"
  mv -- "$tmp" "$conf"
  echo "set $key=$value in $(tilde "$conf")"
}

# configure KEY PATH: point KEY at PATH unless it already names another
# existing file (kept without --force); the runner's environment still wins.
configure() {
  local key=$1 want=$2 cur
  cur=$(untilde "$(conf_get "$key")")
  if [ -n "$cur" ] && [ "$cur" != "$want" ] && [ -e "$cur" ] && [ "$force" != 1 ]; then
    echo "kept $key=$(tilde "$cur") (an existing file; --force replaces it)"
  elif [ "$cur" != "$want" ]; then
    conf_set "$key" "$want"
  fi
  if [ -n "${!key+x}" ]; then
    echo "note: $key is set in this environment ($(tilde "${!key}")); a runner's environment wins over the settings file"
  fi
}

install_firecracker() {
  if [ -x "$fc_path" ] && "$fc_path" --version 2>/dev/null | grep -q "Firecracker $fc_version"; then
    echo "firecracker $fc_version: already at $(tilde "$fc_path")"
    return
  fi
  local tmp name="firecracker-$fc_version-$arch"
  tmp=$(mktemp -d "$dest/.download.XXXXXX")
  trap 'rm -rf -- "$tmp"' RETURN
  echo "downloading $name.tgz"
  curl -fsSL -o "$tmp/fc.tgz" "$release_base/$name.tgz"
  curl -fsSL -o "$tmp/fc.tgz.sha256.txt" "$release_base/$name.tgz.sha256.txt"
  local want got
  want=$(cut -d' ' -f1 "$tmp/fc.tgz.sha256.txt")
  got=$(sha_of "$tmp/fc.tgz")
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    echo "firecracker-setup: $name.tgz checksum mismatch (release says ${want:-nothing}, got $got); nothing installed" >&2
    exit 1
  fi
  tar -xzf "$tmp/fc.tgz" -C "$tmp"
  install -m 0755 "$tmp/release-$fc_version-$arch/$name" "$fc_path"
  echo "firecracker $fc_version: installed at $(tilde "$fc_path") (checksum verified)"
}

install_kernel() {
  if [ -f "$kernel_path" ] && [ "$(sha_of "$kernel_path")" = "$kernel_sha" ]; then
    echo "guest kernel $kernel_name: already at $(tilde "$kernel_path")"
    return
  fi
  local tmp
  tmp=$(mktemp -d "$dest/.download.XXXXXX")
  trap 'rm -rf -- "$tmp"' RETURN
  echo "downloading $kernel_name ($arch)"
  curl -fsSL -o "$tmp/kernel" "$kernel_base/$arch/$kernel_name"
  local got
  got=$(sha_of "$tmp/kernel")
  if [ "$got" != "$kernel_sha" ]; then
    echo "firecracker-setup: $kernel_name checksum mismatch (pinned $kernel_sha, got $got); nothing installed" >&2
    exit 1
  fi
  mv -- "$tmp/kernel" "$kernel_path"
  chmod 0644 "$kernel_path"
  echo "guest kernel $kernel_name: installed at $(tilde "$kernel_path") (checksum verified)"
}

if [ "$check_only" != 1 ]; then
  for t in curl tar sha256sum install; do
    command -v "$t" >/dev/null 2>&1 || { echo "firecracker-setup: $t is not on PATH" >&2; exit 1; }
  done
  mkdir -p "$dest"
  install_firecracker
  install_kernel
  configure HARNESS_SANDBOX_FIRECRACKER "$fc_path"
  configure HARNESS_SANDBOX_FC_KERNEL "$kernel_path"
fi

# The check: what the wrapper's firecracker branch refuses to start without.
missing=()
miss() { missing+=("$1"); }
setting() { # the value the wrapper would see: the environment, else the file
  local key=$1
  if [ -n "${!key+x}" ]; then untilde "${!key}"; else untilde "$(conf_get "$key")"; fi
}
v=$(setting HARNESS_SANDBOX_FIRECRACKER)
[ -n "$v" ] || v=$(command -v firecracker 2>/dev/null || true)
{ [ -n "$v" ] && [ -x "$v" ]; } || miss "firecracker: HARNESS_SANDBOX_FIRECRACKER names no executable (${v:-unset}); run this without --check"
v=$(setting HARNESS_SANDBOX_FC_KERNEL)
{ [ -n "$v" ] && [ -f "$v" ] && [ -r "$v" ]; } || miss "guest kernel: HARNESS_SANDBOX_FC_KERNEL names no readable file (${v:-unset}); run this without --check"
kvm=$(setting HARNESS_SANDBOX_KVM); kvm=${kvm:-/dev/kvm}
{ [ -r "$kvm" ] && [ -w "$kvm" ]; } || miss "$kvm: not readable and writable by $(id -un) (the kvm group, or a udev rule)"
for t in pasta nft unshare nsenter ip mkfs.ext4 debugfs e2fsck dumpe2fs podman; do
  command -v "$t" >/dev/null 2>&1 || miss "$t: not on PATH (install it with the system's package manager)"
done
lsm=${SANDBOX_FC_SETUP_TEST_LSM:-/sys/kernel/security/lsm} # test seam
if [ -r "$lsm" ]; then
  grep -q landlock "$lsm" || miss "Landlock: not among the kernel's active LSMs ($lsm); the proxy's and firecracker's jails need it"
else
  miss "Landlock: cannot read $lsm to tell whether it is active"
fi
image=$(setting HARNESS_SANDBOX_IMAGE); image=${image:-harness-agent-sandbox:latest}
if command -v podman >/dev/null 2>&1 && ! podman image exists "$image" 2>/dev/null; then
  miss "image $image: not built (scripts/sandbox/build.sh); the guest's root is made from it"
fi
for b in "$(setting HARNESS_SANDBOX_VM_BIN):$repo/bin/sandbox-vm" "$(setting HARNESS_SANDBOX_VM_INIT):$repo/bin/sandbox-vm-init" \
         "$(setting HARNESS_SANDBOX_RELAY_BIN):$repo/bin/sandbox-connect-proxy"; do
  p=${b%%:*}; p=${p:-${b#*:}}
  [ -x "$p" ] || miss "$(tilde "$p"): missing (make build)"
done

if [ "${#missing[@]}" -eq 0 ]; then
  echo "ready: --agent-arg --runtime=firecracker can start on this host"
  exit 0
fi
echo "missing (${#missing[@]}):"
printf '  - %s\n' "${missing[@]}"
exit 1
