#!/usr/bin/env bash
# remote-test.sh — run the Go tests on another machine, over ssh.
#
#   scripts/remote-test.sh [--host HOST] [go test args...]      (default: ./...)
#
# `make test` on a busy workstation starves everything else on it (a TUI that
# stops answering, an OOM kill): the tests start servers and runners and build
# a large tree. This sends the working tree's TRACKED files to HOST
# (uncommitted edits included, untracked files not) and runs `go test` there,
# so the local machine only tars and streams.
#
# HOST is an ssh destination, or $HARNESS_REMOTE_TEST_HOST. It needs go and tar
# on HOST and ssh access without a prompt (BatchMode). Nothing about the host
# is kept in the repository.
#
# What it does not run: `make js-test` (needs node) and `make scripts-test`.
# Run those locally; they are light. The tree lands in
# <cache>/harness/remote-test/<name> on HOST, <cache> being HOST's own as
# scripts/harness_dirs.sh resolves it there and <name> this directory's name,
# so concurrent worktrees do not overwrite each other.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

host="${HARNESS_REMOTE_TEST_HOST:-}"
if [ "${1:-}" = "--host" ]; then
  host="${2:-}"
  shift 2 || true
fi
[ -n "$host" ] || { echo "remote-test.sh: no host (--host H or \$HARNESS_REMOTE_TEST_HOST)" >&2; exit 2; }
args=("$@")
[ "${#args[@]}" -gt 0 ] || args=(./...)

root="$(git rev-parse --show-toplevel)"
name="$(basename "$root")"
cd "$root"

# $1 as one single-quoted word, which sh, bash, zsh, fish and csh all read alike.
sq() { printf "'%s'" "$(printf %s "$1" | sed "s/'/'\\\\''/g")"; }

# A command for HOST: the helper's text (comment lines dropped) sets $d to HOST's
# directory, then $1 runs, all under sh. HOST needs nothing of ours beforehand,
# and its login shell only parses `exec sh -c '<one word>'`.
on_host() {
  printf 'exec sh -c %s' "$(sq "$(grep -v '^[[:space:]]*#' "$here/harness_dirs.sh")
harness_dirs \"\$HOME\"
d=\"\$harness_cache_dir/remote-test\"/$(sq "$name")
$1")"
}

echo "remote-test: sending $name to $host:<cache>/harness/remote-test/$name" >&2
git ls-files -z | tar --null -T - -cf - |
  ssh -o BatchMode=yes "$host" "$(on_host 'rm -rf "$d" && mkdir -p "$d" && tar -xf - -C "$d"')"

echo "remote-test: go test ${args[*]} on $host" >&2
ssh -o BatchMode=yes -o ServerAliveInterval=20 "$host" \
  "$(on_host 'cd "$d" && go test '"${args[*]}")"
