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
#
# Sending and running is scripts/remote-run.sh; its exit statuses are this
# script's: go test's own, or 255 when the tests did not run to their end.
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

echo "remote-test: go test ${args[*]} on $host" >&2
exec bash "$here/remote-run.sh" --host "$host" \
  --dir "remote-test/$(basename "$(git rev-parse --show-toplevel)")" \
  --prepare 'go version' -- go test "${args[@]}"
