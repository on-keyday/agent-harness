#!/usr/bin/env bash
# probe_forward.sh — which side a forward's runner end is on, measured against
# real sandbox containers. The probe is probe_forward.py; its docstring says
# what it starts and what it checks.
#
#   scripts/sandbox/probe_forward.sh [firewall] [no-firewall] [gvisor]
set -euo pipefail
exec python3 "$(dirname "$(readlink -f "$0")")/probe_forward.py" "$@"
