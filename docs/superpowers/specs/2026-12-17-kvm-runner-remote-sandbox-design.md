# kvm-runner: drive a remote VM host, isolate the guest from its LAN, carry the sandbox kit — Design

Date: 2026-12-17

Status: DECIDED (operator, 2026-12-17): the three parts below, built as one
change to `scripts/kvm-runner/kvm-runner.py`, with approach B of "Approaches"
for remote execution. The credential relay that keeps an agent's login off the
VM is a separate design (see "Not in this change").

## 1. Intent

An agent task can run on a machine that is close to the internet (a server that
also answers public traffic, a machine in another site) without that machine
holding the agent's credentials and without the agent reaching the machine's
neighbours. The shape that gets there is: a KVM guest on that machine, the
guest unable to open connections into private networks, and the podman sandbox
inside the guest. All three were first done by hand on one machine, one command
at a time. This change makes them options of a script, so a second machine is
one command line and not an afternoon.

## 2. Problem, as measured

Measured on a remote VM host (Linux, `qemu:///session`, passt networking), with
the stock `kvm-runner.py up`:

- **The guest sits on the host's LAN.** passt gives the guest the host's own
  address, and a guest user reached the ssh port of three LAN machines (a
  router, two servers) and could reach every address the host can. The same
  guest on a machine that has a VPN interface reaches the VPN's peers too, as
  the host. A guest agent that is compromised can therefore open connections
  to anything near the host.
- **The sandbox kit is not in the guest.** `podman`, `catatonit`, the kit's
  files, the image, `bin/sandbox-connect-proxy` and an agent binary were each
  installed by hand. `scripts/sandbox/build.sh` also runs `go build`, which a
  guest without a Go toolchain cannot do.
- **`kvm-runner.py` runs on the machine that owns libvirt.** Using it on a
  remote VM host meant copying the script (and `scripts/agent_presets.py`) there
  by hand, and either checking out and building the repo there or shipping
  binaries by hand.

## 3. Goals, non-goals, anti-goals

Goals

- G1. `--on HOST` runs any subcommand on a remote VM host over ssh.
- G2. `up --block-lan` makes a guest unable to open new connections into
  private and shared address ranges, surviving reboot, with an allow-list for
  the few addresses it needs.
- G3. `sandbox` makes a guest able to run the podman sandbox, repeatably, and
  proves it with a smoke run.
- G4. README section and tests for each.

Non-goals (separate changes)

- The credential relay (§8) and registering a runner that the server dials into
  (`dial_record`) instead of one that dials out.
- Router, firewall or VPN configuration on the VM host's network.
- Anything in the host's own firewall; no `sudo` on the VM host is needed.
- A general configuration-management tool.

Anti-goals — each would make the change a failure even if it "works"

- An agent login or API credential copied into the guest or onto the VM host
  by any step here. (The guest-access ssh key `ensure_ssh_key` makes is not one:
  it opens the guest, not an agent's account. See §4.)
- A step that touches a VM or a libvirt object the script did not create.
- A remote run that leaves anything on the VM host outside `~/vm/` and the one
  staging directory named in §4.

## 4. Remote execution: `--on HOST`

`kvm-runner.py --on HOST [other global flags] <subcommand> …` ships the files a
run needs into a staging directory on HOST and runs the same script there with
`--on` removed. HOST is anything `ssh` accepts as a destination, including an
alias from `~/.ssh/config`.

- **What is shipped:** `kvm-runner.py`, `scripts/agent_presets.py` and
  `scripts/harness_dirs.sh` at the same relative layout they have in the repo
  (so `_HERE`, `_SCRIPTS` and the sandbox wrapper's `$sandbox_dir/..` references
  resolve unchanged); for any subcommand that reads `--bin-dir` or
  `--agent-bin` (`provision`, `sandbox`), also the binaries those name, and for
  `sandbox` also `scripts/sandbox/`. One tar stream over one ssh connection.
- **Where:** `~/vm/.ship/` on HOST. `~/vm/` is where the script already keeps
  its images and disks, so `destroy`'s "outside the repo" reasoning holds and no
  other directory appears. Each run overwrites the staged files, under an
  `flock` on `~/vm/.ship/.lock` so two runs do not interleave; a staged binary
  whose size and sha256 already match is not sent again (this is what makes a
  300 MB agent binary a one-time cost; it is the builder's to size, §10).
- **The ssh key:** `--ssh-key` is a path on HOST and `ensure_ssh_key` creates it
  there if absent, as it does locally today. It is the key that opens the
  guest, which HOST can already reach through qemu itself, so a HOST holding it
  gains nothing it lacked. It is not an agent login (§3).
  **`--on HOST --ssh-agent`** keeps it off HOST altogether: the private key
  stays on the machine you ran from (generated there if absent, and loaded with
  `ssh-add`; `ssh-add -c` makes each use ask), only the `.pub` is shipped, the
  run goes over `ssh -A`, and every guest connection of the remote run is made
  with `-i <the .pub> -o IdentitiesOnly=yes`, which makes ssh sign through the
  forwarded agent. Nothing but the public half is left on HOST afterwards. While
  the run lasts, root on HOST can ask the agent to sign; that window is the cost,
  and it ends with the run. The default stays the key on HOST. `--ssh-agent`
  without `--on` is refused (a local run needs no forwarding).
- **Flags that name a path** mean the machine that uses the path: `--ssh-key`
  and `--share` are paths on HOST (the guest is reached from HOST); `--bin-dir`
  and `--agent-bin` are paths on the machine you ran from (they are the things
  shipped).
- **Pass-through:** stdout, stderr and the exit code of the remote run are the
  run's own; `ssh` (the subcommand) allocates a tty as it does locally.
- **Remote needs:** `python3` (stdlib only, as now) and the tools `up` already
  checks for.

## 5. LAN isolation: `up --block-lan`

A guest-side `nftables` output hook. cloud-init installs the package at
creation (the package list gains `nftables`); the script writes the rules and
enables the distribution's own `nftables.service` (which loads
`/etc/nftables.conf`) right after the first boot, through the admin account —
the gateway and resolvers it must name are known only inside the running guest.
The guest is open only between cloud-init and that step, while nothing of ours
runs in it. The rules:

- accept loopback and `ct state established,related` (so replies to the ssh
  forward and to a server that dials in still pass);
- accept DHCP to the default gateway (the guest's lease renewal), the address
  taken from the guest's routing table when the rules are written, not fixed in
  the script;
- accept UDP and TCP 53 to each resolver the guest is configured with that
  falls in a dropped range (read when the rules are written: `resolvectl dns`,
  else `/etc/resolv.conf`; a loopback stub needs nothing). Nothing else to the
  gateway or the resolver is accepted — a TCP connection to the gateway is
  dropped like any other private address;
- accept each `--lan-allow ADDR[,ADDR…]` (an address or CIDR, e.g. the harness
  server a dialing-out runner must reach);
- drop new connections to `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, <!-- local-identifier-ok: RFC 1918 -->  
  `100.64.0.0/10`, `169.254.0.0/16`, and IPv6 `fc00::/7`, `fe80::/10`.

On an existing guest, `up --block-lan` applies the same rules through the admin
account and enables the service. If no account that can `sudo` is reachable it
fails with a non-zero exit and says so; it never reports success for a guest it
left open. Opt-in, because the default use of this script
(a guest whose runner dials a server on the LAN) needs LAN egress; the option's
help says so.

What it is and is not (to be stated in the README): it stops an agent with the
guest's unprivileged user. It does not stop code that gets root in the guest,
who can remove the rules. `--no-agent-sudo` is the existing mitigation and the
option's help names it.

## 6. Sandbox kit in the guest: `sandbox`

`kvm-runner.py [--on HOST] --name N sandbox [--bin-dir DIR] [--agent-bin PATH]`

Every step is safe to repeat, and each reports what it did or why it skipped.
Two preconditions are checked first and refuse with a message: the guest's
`uname -m` must equal the machine type of the binaries about to be shipped
(read from their ELF header; there is no cross-build), and the guest must be
one `pacman` manages (the script's default image; another package manager is a
later change, not a silent failure).

1. As the admin account: install `podman` and `catatonit`; check
   `/etc/subuid` and `/etc/subgid` hold the agent's user.
2. Ship `scripts/sandbox/`, `scripts/harness_dirs.sh`, `scripts/agent_presets.py`
   and `bin/{sandbox-connect-proxy,agent-runner,harness-cli,harness-stream-adapter,harness-transcript}`
   to `~/harness/` in the guest, at the repo's own layout (the wrapper finds
   `bin/` relative to itself).
3. Build the image from the shipped kit with the prebuilt proxy.
   `scripts/sandbox/build.sh` gains `HARNESS_SANDBOX_PROXY_BIN=<path>`: when set,
   that file is copied in place of `go build`. One build procedure, one place.
4. Put the agent binary named by `--agent` (bridged agents only) in
   `~/.local/bin/`, copying the payload the symlink points at, as `provision`
   does. A non-bridged `--agent` (e.g. `bash`) skips this step and says so. No
   credential file, token or login is created or copied.
5. Smoke run: the bash wrapper (`--omit-harness-cli`, which needs no login, token
   or relay: measured by running it that way) in a throwaway git directory
   prints its user, writes a file, and has a request to a public name refused
   (the default allow-list is empty). Failure of any check is a failure of the
   command.

`provision` is unchanged and still the way to give a guest a runner's binaries
for the non-sandbox slot.

## 7. Approaches

Remote execution

| | A. every `virsh`/`qemu-img`/file operation through ssh | B. ship the script and re-run it there (chosen) | C. an Ansible role |
|---|---|---|---|
| change size | large: 28 `virsh` calls plus the disk, cloud-init seed and XML files, which `virsh qemu+ssh://` does not move | small: one new flag, one tar stream | a new tool and a second description of what `up` does |
| remote footprint | none | `~/vm/.ship/` | none |
| failure surface | a half-remote script has two places a path can mean different things | one execution context, as today | Ansible's |

B because the script is already a single stdlib-only file that does the right
thing when run on the machine, and what is missing is only getting it there.

LAN isolation

| | guest-side nftables (chosen) | host-side rules |
|---|---|---|
| needs root on the VM host | no | yes |
| survives guest reboot | yes (distribution service) | depends on the host |
| holds against root in the guest | no | yes |

Guest-side because the VM host's `sudo` is not available to a script run for an
unprivileged user, and the limit is stated rather than hidden.

## 8. Not in this change: where the agent's login lives

With this change the guest cannot be reached from its neighbours and can run
the sandbox, but an agent in it still needs a login. Today the sandbox's
credential injection puts a relay on the machine that runs the wrapper, which
here is the VM. Keeping the login on the operator's own machine needs the
relay there, a way for the guest's sandbox to reach it (the harness has remote
port forwarding for that), and the wrapper accepting an externally supplied
relay. That is its own design and is written after this change is in use.

## 9. Testing

- `scripts/kvm-runner/test_kvm_runner.py` (offline, run by `make scripts-test`):
  the nftables text for default, `--lan-allow` and gateway inputs; cloud-init
  carries the rules and the package only with `--block-lan`; the argv and
  staging file list of `--on` (quoting of an argument with spaces, `--on`
  removed from the remote argv, path flags per §4; with `--ssh-agent`: only the
  `.pub` is staged, `-A` is present, and every guest ssh/scp argv carries
  `-i <pub>` and `IdentitiesOnly`; `--ssh-agent` without `--on` is refused); the steps of `sandbox` as
  generated scripts (idempotent guards present, no credential path anywhere);
  `build.sh` with `HARNESS_SANDBOX_PROXY_BIN` copies and does not invoke `go`.
- A negative control for the rules: with the drop line removed the test that
  asserts a private-range drop fails.
- Live check, recorded in the README as the procedure and run once on a real
  VM host before landing: `up --block-lan` then a connection attempt to a
  private address fails and one to a public name succeeds; `sandbox`
  smoke run passes; a second `sandbox` reports every step skipped.

## 10. Left to the builder

Option spellings other than those above; how the staged-binary skip of §4 is
implemented (a manifest file, or a remote `sha256sum`); the README's layout; the
wording of the step reports.

## 11. Decisions

| # | Decision | Decided-by |
|---|---|---|
| 1 | One change, three parts, in `kvm-runner.py` | operator, 2026-12-17 |
| 2 | Remote execution by shipping and re-running (approach B) | operator, 2026-12-17 |
| 3 | The credential relay is separate | author, from §8 |
| 4 | `--block-lan` is opt-in and takes an allow-list | author: a guest whose runner dials a LAN server must keep reaching it |
| 5 | The guest-side rules, not host-side | author, §7 |
| 6 | `build.sh` takes a prebuilt proxy binary | author, §6 step 3 |
| 7 | DNS to a private resolver is allowed, nothing else to the gateway | author, after the builder check (a private resolver would otherwise break every name lookup) |
| 8 | Architecture mismatch and a non-`pacman` guest are refusals, not features | author (YAGNI; the one machine type and distribution measured) |
| 9 | Any subcommand reading `--bin-dir`/`--agent-bin` ships them under `--on` | author, after the builder check |
| 10 | With `--on` the guest-access ssh key lives on the VM host by default | author |
| 12 | `--on --ssh-agent` keeps the key on the operator's machine, signing through a forwarded agent | operator, 2026-12-17 (asked for a way to put the key elsewhere); the mechanism is the author's |
| 11 | `--block-lan` on a guest with no `sudo`-capable account is an error | author |
