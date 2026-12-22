#!/usr/bin/env bash
# exec-in-podman.sh — the exec entry of the sandbox-* agent presets
# (scripts/agent_presets.py, `execEntry`): runs one command INSIDE the podman
# container a task's agent is running in, so an `exec` admitted through
# exec_run reaches what that agent reaches and no more
# (docs/superpowers/specs/2026-12-22-exec-place-design.md, P4).
#
# The runner starts it as `exec-in-podman.sh -- <argv…>` with cwd = the task's
# working directory and HARNESS_TASK_ID set; stdio is the exec's.
#
# What "inside" means here; probe_exec.sh measures each line against a real
# container (2026-12-22: runc with the proxy firewall, runc --no-firewall and
# --runtime=gvisor all pass):
#   - the SAME container: found by the label agent-in-podman.sh puts on it
#     (harness.task=<task id>), never a second container built to look alike —
#     a task's own wrapper flags (--no-firewall, --writable, …) decide what its
#     agent reaches, and only the running container has them applied;
#   - the agent's uid and gid, not the container's start user: under a
#     firewall the container starts as root to install the rules and drops to
#     the agent's uid, and a bare `podman exec` would run as that root;
#   - the agent's environment, read from the agent process itself: the proxy
#     variables and PATH are exported inside the container after it starts,
#     so no list kept here could match them;
#   - no more privilege than the agent: the same no_new_privs and seccomp
#     mode, and capability sets that are subsets of the agent's.
#
# It REFUSES (exit 125, nothing run) when there is no such container: the
# agent has ended (the container is --rm), or the task runs under a runtime
# that has no container to enter (firecracker). It never falls back to the
# host: that is `exec --host`, which needs exec_host.
#
# Stopping: the runner stops an exec by killing this script's process group,
# which does not reach a process inside the container (podman's exec session
# outlives its client). A detached reaper waits for this script to go and then
# kills, inside the container, every process carrying this exec's
# HARNESS_EXEC_ID — the one variable this entry adds to the command's
# environment.
set -euo pipefail

me="[exec-in-podman]"
refuse() { echo "$me $*" >&2; exit 125; }

[ "${1:-}" = "--" ] && shift
[ "$#" -gt 0 ] || { echo "$me usage: exec-in-podman.sh -- <command> [args…]" >&2; exit 2; }

task="${HARNESS_TASK_ID:-}"
[ -n "$task" ] || refuse "HARNESS_TASK_ID is not set: there is no task to find the container of"
case "$task" in
  *[!0-9a-f]*) refuse "HARNESS_TASK_ID is not a task id" ;;
esac
[ "${#task}" = 32 ] || refuse "HARNESS_TASK_ID is not a task id"

cids=$(podman ps -q --no-trunc --filter "label=harness.task=$task") ||
  refuse "podman could not list containers"
count=$(printf '%s' "$cids" | grep -c . || true)
if [ "$count" = 0 ]; then
  refuse "no running sandbox container for task $task (its agent has ended, or it runs under a runtime this entry cannot enter); exec --host runs on the runner's host (needs exec_host)"
fi
[ "$count" = 1 ] || refuse "$count running containers carry task $task's label; refusing to pick one"
cid=$cids

tok=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
uidgid="$(id -u):$(id -g)"

# In the container, as the agent's uid: kill every process of this exec.
# Several passes, because a process can fork between the scan and the kill.
kill_script='
tok=$1
for _ in 1 2 3 4 5; do
  found=0
  for e in /proc/[0-9]*/environ; do
    p=${e#/proc/}; p=${p%/environ}
    [ "$p" = "$$" ] && continue
    if grep -qzxF "HARNESS_EXEC_ID=$tok" "$e" 2>/dev/null; then
      kill -KILL "$p" 2>/dev/null && found=1
    fi
  done
  [ "$found" = 1 ] || break
  sleep 0.1
done
'
setsid bash -c '
  wrapper=$1 cid=$2 uidgid=$3 tok=$4 kill_script=$5
  while kill -0 "$wrapper" 2>/dev/null; do sleep 0.5; done
  podman exec --user "$uidgid" "$cid" bash -c "$kill_script" _ "$tok"
' _ "$$" "$cid" "$uidgid" "$tok" "$kill_script" </dev/null >/dev/null 2>&1 &
reaper=$!

# In the container: take the agent's environment and run the command in it.
# The agent is the child of PID 1 (the container's init) that runs as this
# uid; the lowest pid, because a process the agent orphaned is reparented to
# PID 1 as well and was started later.
launch_script='
tok=$1 term=$2
shift 2
uid=$(id -u)
agent=""
for st in /proc/[0-9]*/stat; do
  pid=${st#/proc/}; pid=${pid%/stat}
  [ "$pid" = 1 ] && continue
  IFS= read -r line <"$st" 2>/dev/null || continue
  rest=${line##*) }          # past "pid (comm) ": comm may hold spaces
  fields=($rest)             # state ppid …
  [ "${fields[1]:-}" = 1 ] || continue
  [ "$(stat -c %u "/proc/$pid" 2>/dev/null)" = "$uid" ] || continue
  if [ -z "$agent" ] || [ "$pid" -lt "$agent" ]; then agent=$pid; fi
done
if [ -z "$agent" ]; then
  echo "[exec-in-podman] no agent process in the container to take the environment of" >&2
  exit 125
fi
envs=()
while IFS= read -r -d "" kv; do
  case "$kv" in
    [A-Za-z_]*=*) envs+=("$kv") ;;
  esac
done <"/proc/$agent/environ" || {
  echo "[exec-in-podman] cannot read the agent process environment" >&2
  exit 125
}
[ -n "$term" ] && envs+=("TERM=$term")
exec env -i "${envs[@]}" "HARNESS_EXEC_ID=$tok" "$@"
'

declare -a tty=()
term=""
if [ -t 0 ] && [ -t 1 ]; then
  tty=( -t )
  term="${TERM:-}"
fi

rc=0
podman exec -i "${tty[@]}" --user "$uidgid" -w "$PWD" "$cid" \
  bash -c "$launch_script" _ "$tok" "$term" "$@" || rc=$?
kill "$reaper" 2>/dev/null || true
exit "$rc"
