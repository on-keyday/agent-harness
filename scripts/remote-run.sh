#!/usr/bin/env bash
# remote-run.sh — send a tree to another machine and run a command in it, over ssh.
#
#   scripts/remote-run.sh --host HOST [--rev REV] [--dir NAME] [--prepare SCRIPT] -- COMMAND [ARG...]
#
# HOST needs ssh access without a prompt (BatchMode), a POSIX sh, tar, and
# whatever COMMAND runs. Nothing of ours is needed there beforehand, and nothing
# about HOST is kept in the repository.
#
#   --rev REV         send that commit or tree object (git archive). Without it,
#                     the working tree's TRACKED files are sent, uncommitted
#                     edits included, untracked files not. Never .git.
#   --dir NAME        keep the tree in <cache>/harness/NAME on HOST, replacing
#                     what is there. Without it the tree is in a directory of
#                     its own under <cache>/harness/remote-run/, removed after
#                     COMMAND. <cache> is HOST's own (scripts/harness_dirs.sh).
#   --prepare SCRIPT  sh text run in the tree before COMMAND: what COMMAND needs
#                     from HOST (a toolchain, downloaded modules). When it fails,
#                     COMMAND is not run and the exit status is 255.
#
# Exit status: COMMAND's own when it ran to its end, 51 and above reported as 50;
# 255 when it did not (HOST unreachable or lost on the way, the tree not sent
# whole, --prepare failed, COMMAND killed by a signal, wrong usage here). A
# caller can therefore tell "the check failed" from "the check was not made".
#
# ssh's status alone cannot say that: 255 is ssh's own error but also a status a
# command may end with, and a host that refuses the login shell ends with 1. So
# HOST answers with 200 + COMMAND's status, and only 200..250 is read as
# COMMAND's; a 0 that is not a 200 is not a success.
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
not_run() { echo "remote-run: $1" >&2; exit 255; }

host="" rev="" dir="" prepare=":"
while [ $# -gt 0 ]; do
  case "$1" in
    --host|--rev|--dir|--prepare)
      [ $# -ge 2 ] || not_run "$1 needs a value"
      case "$1" in
        --host) host=$2 ;; --rev) rev=$2 ;; --dir) dir=$2 ;; --prepare) prepare=$2 ;;
      esac
      shift 2 ;;
    --) shift; break ;;
    *) not_run "unknown argument: $1" ;;
  esac
done
case "$host" in
  "") not_run "no host (--host HOST)" ;;
  -*) not_run "not a host: $host" ;;
esac
[ $# -gt 0 ] || not_run "no command after --"

root="$(git rev-parse --show-toplevel)" || not_run "not in a git repository"
cd "$root" || not_run "cannot enter $root"

# $1 as one word for sh, bash, zsh and fish. A backslash goes outside the single
# quotes like a quote does: fish reads \\ and \' as escapes inside them.
sq() { printf "'%s'" "$(printf %s "$1" | sed "s/['\\\\]/'\\\\&'/g")"; }

command=""
for a in "$@"; do command="$command $(sq "$a")"; done
if [ -n "$dir" ]; then
  where="$(sq "$dir")" cleanup=:
else
  where="remote-run/$(sq "$(basename "$root")").\$\$" cleanup='cd / && rm -rf "$d"'
fi

# What HOST runs, one `exec sh -c '<one word>'` for its login shell to parse. The
# helper's text (comment lines dropped) finds HOST's cache directory. tar may
# stop at the archive's end mark, so the rest of the stream is read off.
# shellcheck disable=SC2016
script="$(grep -v '^[[:space:]]*#' "$here/harness_dirs.sh")
harness_dirs \"\$HOME\"
d=\"\$harness_cache_dir\"/$where
rm -rf \"\$d\" && mkdir -p \"\$d\" && tar -xf - -C \"\$d\" && cat >/dev/null && cd \"\$d\" || { $cleanup; exit 1; }
exec </dev/null
( $prepare
) >&2 || { echo 'remote-run: this host could not prepare for the command' >&2; $cleanup; exit 1; }
($command
); s=\$?
$cleanup
case \$s in 129|1[3-8]?|19[0-2]) exit 1 ;; esac  # 128 + a signal
[ \$s -le 50 ] || s=50
exit \$((200 + s))"

# What would make the archive incomplete is refused before COMMAND can run on it.
if [ -n "$rev" ]; then
  git rev-parse -q --verify "$rev^{tree}" >/dev/null || not_run "no such commit or tree: $rev"
elif [ -n "$(git ls-files -d)" ]; then
  not_run "tracked files are missing from the working tree (git ls-files -d)"
fi

send() {
  if [ -n "$rev" ]; then
    git archive --format=tar "$rev"
  else
    git ls-files -z | tar --null -T - -cf -
  fi
}

echo "remote-run: sending $(basename "$root")${rev:+ at ${rev:0:12}} to $host" >&2
send | ssh -o BatchMode=yes -o Compression=yes -o ConnectTimeout=10 -o ServerAliveInterval=20 "$host" "exec sh -c $(sq "$script")"
st=("${PIPESTATUS[@]}")
if [ "${st[1]}" -lt 200 ] || [ "${st[1]}" -gt 250 ]; then
  not_run "the command did not run to its end on $host (ssh exit ${st[1]})"
fi
[ "${st[0]}" -eq 0 ] || not_run "the tree was not sent whole (exit ${st[0]})"
exit $((st[1] - 200))
