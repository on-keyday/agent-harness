#!/usr/bin/env bash
# probe_exec.sh — measures what exec-in-podman.sh's header claims, on THIS
# host, against a real sandbox container. Run from a checkout (not as a task):
#
#   scripts/sandbox/probe_exec.sh [wrapper flags…]     e.g. --runtime=gvisor
#
# It starts a sandbox-bash container in a scratch directory under a made-up
# task id, runs commands through the exec entry, and prints one line per
# claim: PASS / FAIL with what was seen. Exit 1 on any FAIL. The container and
# the scratch directory are removed on the way out.
set -u
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
entry="$here/exec-in-podman.sh"
work="$(mktemp -d)"
task="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
fails=0
say() { printf '%s %s: %s\n' "$1" "$2" "$3"; [ "$1" = PASS ] || fails=$((fails + 1)); }
in_box() { (cd "$work" && HARNESS_TASK_ID="$task" "$entry" -- "$@"); }

git -C "$work" init -q
(cd "$work" && HARNESS_TASK_ID="$task" "$here/bash-in-podman.sh" "$@" -c 'sleep 600' >"$work/.agent.log" 2>&1) &
agent=$!
cleanup() {
  for c in $(podman ps -q --filter "label=harness.task=$task"); do podman kill "$c" >/dev/null 2>&1; done
  wait "$agent" 2>/dev/null
  rm -rf "$work"
}
trap cleanup EXIT
for _ in $(seq 1 120); do
  [ -n "$(podman ps -q --filter "label=harness.task=$task")" ] && break
  kill -0 "$agent" 2>/dev/null || break
  sleep 0.5
done
cid="$(podman ps -q --filter "label=harness.task=$task")"
[ -n "$cid" ] || { echo "FAIL container: none came up"; sed 's/^/  /' "$work/.agent.log"; exit 1; }
sleep 2 # the entrypoint's uid drop and exports happen after the container is listed

# The process the entry must match: the lowest-pid child of PID 1 with our uid.
agent_status='for st in /proc/[0-9]*/stat; do p=${st#/proc/}; p=${p%/stat}; [ "$p" = 1 ] && continue
  IFS= read -r l <"$st" || continue; r=${l##*) }; f=($r); [ "${f[1]}" = 1 ] || continue
  [ "$(stat -c %u /proc/$p)" = "$(id -u)" ] || continue; echo "$p"; done | sort -n | head -1'
apid="$(in_box bash -c "$agent_status")"
# That rule is the entry's own, so check what it picked independently: the
# agent this probe started is `sleep 600`, and nothing else in the box is.
acmd="$(in_box bash -c "tr '\\0' ' ' </proc/$apid/cmdline")"
case "$acmd" in *"sleep 600"*) say PASS agent-process "pid $apid is the agent ($acmd)" ;; *) say FAIL agent-process "pid $apid is '$acmd', not the agent" ;; esac
# No more than the agent: the same uid, gid, no_new_privs and seccomp mode, and
# every capability set a SUBSET of the agent's (under gVisor the exec's
# bounding set lacks net_raw, which the agent's has; nothing is in the other
# direction).
same='^(Uid|Gid|NoNewPrivs|Seccomp|Seccomp_filters):'
mine="$(in_box cat /proc/self/status)"
theirs="$(in_box cat "/proc/$apid/status")"
verdict=PASS
[ -n "$mine" ] && [ "$(echo "$mine" | grep -E "$same")" = "$(echo "$theirs" | grep -E "$same")" ] || verdict=FAIL
caps=""
for k in CapInh CapPrm CapEff CapBnd CapAmb; do
  m="$(echo "$mine" | awk -v k="$k:" '$1==k{print $2}')"; t="$(echo "$theirs" | awk -v k="$k:" '$1==k{print $2}')"
  [ -n "$m" ] && [ -n "$t" ] && [ $(( 0x$m & ~0x$t )) = 0 ] || verdict=FAIL
  caps="$caps $k=$m/$t"
done
say "$verdict" credentials "uid, gid, no_new_privs, seccomp equal the agent's (pid $apid); capability sets exec/agent:$caps"

bare="$(podman exec "$cid" id -u 2>&1)"
got="$(in_box id -u)"
[ "$got" = "$(id -u)" ] && say PASS uid "the entry runs as $got (a bare podman exec runs as $bare)" || say FAIL uid "entry uid=$got"

[ "$(in_box pwd)" = "$work" ] && say PASS cwd "the task's working directory" || say FAIL cwd "$(in_box pwd)"

# One exec prints both: the agent's environment and its own. _ and SHLVL are
# the shell's own bookkeeping in each process, not something either was given.
envdiff="$(in_box bash -c "diff <(tr '\0' '\n' </proc/$apid/environ | grep -Ev '^(_|SHLVL)=' | sort) <(env -0 | tr '\0' '\n' | grep -Ev '^(_|SHLVL|HARNESS_EXEC_ID)=' | sort)" </dev/null 2>&1)"
[ -z "$envdiff" ] && say PASS environment "equal to the agent's, plus HARNESS_EXEC_ID" || say FAIL environment "$(echo "$envdiff" | tr '\n' ';')"

in_box sh -c 'exit 7'; rc=$?
[ "$rc" = 7 ] && say PASS exit-code "7 came back as 7" || say FAIL exit-code "7 came back as $rc"

[ "$(echo hello | in_box cat)" = hello ] && say PASS stdin "a pipe reaches the command" || say FAIL stdin "lost"

other="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
out="$(cd "$work" && HARNESS_TASK_ID="$other" "$entry" -- true 2>&1)"; rc=$?
case "$rc:$out" in
  125:*"no running sandbox container"*) say PASS refusal "a task with no container: exit 125, nothing run" ;;
  *) say FAIL refusal "rc=$rc $out" ;;
esac

# Stopping: the runner SIGKILLs the entry's process group. The command inside
# must go too, which only the entry's reaper can do.
python3 - "$work" "$task" "$entry" <<'PY'
import os, signal, subprocess, sys, time
work, task, entry = sys.argv[1:]
p = subprocess.Popen([entry, "--", "sleep", "4242"], cwd=work, env=dict(os.environ, HARNESS_TASK_ID=task),
                     start_new_session=True, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
time.sleep(3)
os.killpg(p.pid, signal.SIGKILL)
p.wait()
PY
alive() { podman exec "$cid" sh -c 'for c in /proc/[0-9]*/cmdline; do tr "\0" " " <"$c" 2>/dev/null; echo; done' | grep -c 'sleep 4242'; }
gone=no
for _ in $(seq 1 20); do [ "$(alive)" = 0 ] && { gone=yes; break; }; sleep 0.5; done
[ "$gone" = yes ] && say PASS stop "killing the entry's process group ended the command in the container" || say FAIL stop "sleep 4242 is still running in the container"

exit $((fails > 0))
