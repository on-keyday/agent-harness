#!/usr/bin/env bash
# Build the agent sandbox image used by agent-in-podman.sh.
#
#   scripts/sandbox/build.sh                       # :latest
#   HARNESS_SANDBOX_IMAGE=foo:dev scripts/sandbox/build.sh
#   scripts/sandbox/build.sh --if-changed          # only when what it is built from changed
#
# Any other argument goes to `podman build`. --if-changed compares the image's
# harness.build-sha256 label with the same hash of this checkout's inputs. It
# does not look for a newer base image or newer packages: a build without it does.
set -euo pipefail
if_changed=0
if [ "${1:-}" = --if-changed ]; then if_changed=1; shift; fi
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$DIR/../.." && pwd)"
IMAGE="${HARNESS_SANDBOX_IMAGE:-harness-agent-sandbox:latest}"

# The CONNECT proxy is Go (cmd/sandbox-connect-proxy) so it lives under the
# repo's go vet / go test, unlike the shell and python pieces around it. Build
# it into the context here rather than in a builder stage: the toolchain is
# already a hard requirement of this repo, and a golang builder image would add
# ~800MB of pull to a build whose whole point is one 3MB static binary.
#
# CGO_ENABLED=0 because the image has no libc guarantee for the proxy's own
# uid; GOARCH is left at the host's, which is what podman builds for here.
#
# HARNESS_SANDBOX_PROXY_BIN=<file> uses a binary built elsewhere instead (a
# machine with podman and no Go toolchain, such as a guest the sandbox is being
# installed in: scripts/kvm-runner/kvm-runner.py sandbox ships it).
if [ -n "${HARNESS_SANDBOX_PROXY_BIN:-}" ]; then
  [ -f "$HARNESS_SANDBOX_PROXY_BIN" ] || {
    echo "build.sh: HARNESS_SANDBOX_PROXY_BIN=$HARNESS_SANDBOX_PROXY_BIN is not a file" >&2
    exit 2
  }
  echo "using the prebuilt sandbox-connect-proxy $HARNESS_SANDBOX_PROXY_BIN" >&2
  cp -- "$HARNESS_SANDBOX_PROXY_BIN" "$DIR/sandbox-connect-proxy"
else
  echo "building sandbox-connect-proxy for the image..." >&2
  # -buildvcs=false: the same source gives the same bytes at every commit.
  CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -trimpath -ldflags="-s -w" \
    -o "$DIR/sandbox-connect-proxy" "$REPO/cmd/sandbox-connect-proxy"
fi
trap 'rm -f "$DIR/sandbox-connect-proxy"' EXIT

# The files the image is made of, read from the Containerfile's COPY lines so
# that a new one counts without being listed here.
copied=$(awk '$1 == "COPY" { for (i = 2; i < NF; i++) if ($i !~ /^--/) print $i }' "$DIR/Containerfile")
key=$(cd "$DIR" && { sha256sum -- Containerfile build.sh $copied; printf '%s\n' "$@"; } | sha256sum | cut -d' ' -f1)
if [ "$if_changed" = 1 ]; then
  have=$(podman image inspect "$IMAGE" --format '{{index .Config.Labels "harness.build-sha256"}}' 2>/dev/null) || have=""
  if [ "$have" = "$key" ]; then
    echo "build: skipped ($IMAGE was built from these files)"
    exit 0
  fi
fi

podman build -t "$IMAGE" --label "harness.build-sha256=$key" "$@" -f "$DIR/Containerfile" "$DIR"
echo "build: done ($IMAGE)"
