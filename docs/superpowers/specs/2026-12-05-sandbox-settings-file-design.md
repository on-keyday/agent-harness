# Sandbox settings file — Design (short)

Date: 2026-12-05.

**Why.** Every sandbox setting (`HARNESS_SANDBOX_*`, `SANDBOX_PROXY_ALLOW`) was read
from the runner's environment only, so adding or changing one meant restarting
the runner, which stops its running agents (operator, 2026-12-05, on enabling
`--runtime=firecracker`). The wrapper is a fresh process per task: if it reads
a file, a change applies to the next task with no restart.

**Design (approved by the operator 2026-12-05).**
- `~/.config/harness/sandbox.conf` (`harness_config_dir`), read by
  `agent-in-podman.sh` first thing on every start.
- `KEY=VALUE` lines, `#` comments, blank lines. Never sourced; values literal
  except a leading `~/`.
- Only the wrapper's settings (a list in the wrapper, kept complete by a test)
  and `HARNESS_SANDBOX_AGENT_DOMAINS_<AGENT>`; other keys warn and are ignored.
- The runner's environment wins, set-but-empty included.
- Malformed line or unreadable file: exit 2 naming the line. No file: nothing.
- Values stay unexported shell variables: the wrapper forwards `HARNESS_*`
  into the container by prefix from `env`.
- Summary line `conf=<n>`.

**Approaches considered.** (a) this file — chosen. (b) per-root settings in the
runner's roots file, which it already rereads — needs runner (Go) changes and
mixes "where tasks run" with "how they are sandboxed". (c) a fixed lookup
place for Firecracker's binary and kernel — helps one setting only.

**Left to the builder.** Message wording; where in the wrapper the loader sits
(before the first setting is read).

Tests: `scripts/sandbox/test_sandbox_conf.py`.
