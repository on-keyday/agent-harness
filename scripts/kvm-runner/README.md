# A runner slot inside a KVM guest

For work that breaks the kernel — eBPF programs, kernel modules, anything that
attaches to the live kernel and can wedge it. The guest is an **ordinary runner
host**, the same shape as a slot on another machine, so the harness needed no
code changes: only `kvm-runner.py` is new.

The podman kit next door (`scripts/sandbox/`) cannot host this work. Loading a
BPF program needs `CAP_BPF` against a **shared** kernel, so a container can only
refuse the capability or hand over the host's own kernel. Neither is a place to
develop eBPF. Here the kernel that can be wedged is the guest's, and a guest is
cheap to reboot or roll back.

## Prerequisites

Rootless, and on this host it needed **nothing installed** (measured 2026-09-08):

- `/dev/kvm` is mode 0666, so no `kvm` group membership is required;
- `qemu-system-x86_64` 11.0.2 with `virtio-9p`, `vhost-vsock`, `-netdev stream`
  and `-machine microvm` all present;
- `passt` — **load-bearing**: libvirt implements `<portForward>` only for the
  passt backend, not for SLIRP user networking;
- `virt-install` / `libvirt` in **session mode** (`qemu:///session`), no system
  daemon and no sudo.

The runner dials out, so outbound-to-LAN is all the network the guest needs: no
bridge, no inbound rule, no port forward for the harness itself. The one forward
(`127.0.0.1:2222 → 22`) exists for this script's own ssh.

## Bring-up

```sh
scripts/kvm-runner/kvm-runner.py up          # create the guest, wait for ssh
scripts/kvm-runner/kvm-runner.py provision   # binaries + a seeded lab repo
scripts/kvm-runner/kvm-runner.py runner up   # join the server as a slot
```

The guest's slots sign with one runner key, created on first start at the
guest's `~/.config/harness/runner-key`, and the server lets them in only once
that key is enrolled. Print it and enroll it from an operator surface (or an
agent holding `runner_enroll`); a slot started before that retries until it is:

```sh
scripts/kvm-runner/kvm-runner.py ssh -- .local/bin/agent-runner --print-pubkey
harness-cli runner enroll <that key> --label kvm-guest
```

**Create and enroll the key before taking a `snapshot`.** A `revert` to a
snapshot taken without it brings the guest back keyless; its next start makes a
new key, which needs enrolling again (and `runner unenroll` the old one).

Then log the guest in once — it keeps that login, because its home is a real
disk:

```sh
scripts/kvm-runner/kvm-runner.py ssh -- claude     # /login, or `claude setup-token`
```

A second slot in the same guest, running commands in the workspace itself
instead of a per-task worktree:

```sh
scripts/kvm-runner/kvm-runner.py --agent bash runner up --no-worktree
```

`kvm-runner.py status` prints the whole picture: domain state, the ssh forward,
the guest's kernel and BTF, and every slot with its connect count and last log
lines. `down` / `destroy` and `snapshot` / `revert` do what they say.

`runner up` starts the slot under a user unit in the guest,
`agent-runner-<slot>.service`. The unit restarts the slot after a crash, logs to
the slot's `~/.run/agent-runner-<slot>.log`, and is kept alive past the login by
linger, which `runner up` turns on, so the slot comes back after the guest
reboots. `runner down` disables the unit before it stops the slot. After a
`provision` that shipped a new build, restart the slot to run it (its tasks end,
as on any runner restart):

```sh
scripts/kvm-runner/kvm-runner.py ssh -- systemctl --user restart agent-runner-<slot>.service
```

`runner update` does both: provision, then restart the slot's unit (refused
for a slot no unit runs). For a slot with a `sandbox-*` or `harness-agent` profile it also sends
the podman kit and, when what the image is built from changed, rebuilds the
image; if that fails the slot is not restarted. To do it from the TUI or the WebUI (`runner maint`,
docs/operations.md, "Maintenance operations"), give the VM host's runner an
`update` entry naming the guest's key, with that command as its argv, e.g.
`["/usr/bin/python3", "<checkout>/scripts/kvm-runner/kvm-runner.py", "--name",
"<guest>", "--port", "<port>", "--agent", "bash", "--slot", "<slot>", "runner",
"update"]` (`--agent bash` ships no agent binary; `--slot` names the running
slot). A second entry for the same guest with `"name": "helpers",
"restarts": false` and `... provision` as its argv (without `runner update`)
ships a new build of the per-request helpers without restarting the slot:
`provision` renames over the binaries, so the running runner keeps its own
and starts the new helpers on the next request.

A slot started before units existed (with `setsid nohup`, until 2026-12-19) moves
under one with `runner down`, then `runner up`. `runner up` refuses while an
`agent-runner` that no slot's pid file names runs in the guest, for example one
started by a unit written by hand: stop that one first.

## One runner, several agents

`--agent` takes a comma-separated list, as a host runner's `--agents` does: one
runner carries every named preset as a profile, the first being the default, so
the agent picker offers them all and no open is ambiguous between slots.

```sh
scripts/kvm-runner/kvm-runner.py --roots <root>[,<root>...] provision --agent claude,bash ...
scripts/kvm-runner/kvm-runner.py --agent claude,bash --roots <root>[,<root>...] runner up
```

`provision` ships the binary of every named agent that is bridged in (`claude`,
`codex`, `agy`, `opencode`; `--agent-bin` names the first one's); `bash` is the
guest image's own. What goes along with an agent's
binary (codex's helpers) is `scripts/agent_binaries.py`'s to say, as it is for the
podman sandbox; a codex without `codex-code-mode-host` is refused. The paths a host preset carries become the guest's for every
profile, not only the default. `all` is refused: it names what the HOST can
launch. A guest's RAM bounds how many agents run at once whatever the list is,
which is what `--max-tasks` is for.

The next section is the older shape, one slot per agent, which is still the way
to give two agents different roots or a different worktree mode.

## The slot's roots and concurrency live in a file

`runner up` writes `~/.config/harness/roots/<slot>.json` in the guest from
`--roots` and `--max-tasks`, and starts the runner with `--roots-file`. The runner
rereads that file while it runs, so changing the roots or the concurrency is an
edit, not a restart, and no task is stopped:

```sh
kvm-runner.py ssh -- 'vi ~/.config/harness/roots/<slot>.json'   # "max_tasks": 4
```

A file that already exists is **kept** by `runner up` (it may have been edited
since); `--rewrite-roots` replaces it from the flags. `--max-tasks` is a number
for the whole runner, not per agent: a claude in the guest can take 2.5 GB, so
with a few GB of RAM keep several slots for light agents (bash) and at most one
claude at a time. Lowering `max_tasks` stops no running task; new work waits.

## Two slots, one hostname

| slot | profile | worktree | root it serves |
|---|---|---|---|
| claude | `claude` | per task | `~/workspace/ebpf-lab` |
| bash | `bash` | **none** — tasks run in the root | `~/workspace` |

They report the **same hostname**, and that is fine: they are addressed by
profile, not by host. A runner names its default profile after its
`--agent-bin` basename, so these advertise `claude` and `bash`, and
`session new --agent bash` narrows the candidates before the ambiguity check.
An open naming no profile lists one row per *(runner, profile)* combo, so the
picker separates them.

```sh
harness-cli session new -d --oneshot --host <name> --agent bash   --repo ~/workspace          --prompt '...'
harness-cli session new -d --oneshot --host <name> --agent claude --repo ~/workspace/ebpf-lab --prompt '...'
```

A task's repo must **equal** one of a runner's roots (`protocol.RootMatches`; a
root that merely contains the repo does not match), so each `--repo` resolves to
exactly one slot and the two never make each other ambiguous. **The corollary is
worth knowing before you meet it:** `--repo ~/workspace/ebpf-lab --agent bash`
answers `ProfileUnavailable`, not a fallback to the broader slot — the lab path
belongs to the worktree slot, which does not advertise `bash`.

## Reaching a server on this host over vsock

A slot can dial a `harness-server` running on **this** host with no network in
the path: give the domain a vsock device and the server a vsock listener. CID 2
is always the host.

```sh
printf "<vsock model='virtio'><cid auto='yes'/></vsock>\n" > vsock.xml
virsh -c qemu:///session attach-device <name> vsock.xml --config   # applies at next boot
harness-server ... --vsock-listen 5000                              # on the host
scripts/kvm-runner/kvm-runner.py runner up --server-cid 'vsock:2:5000-*'
```

- The device needs `/dev/vhost-vsock` openable by the user running libvirt; it
  is mode 0666 here (measured 2026-10-29).
- Agents on the slot get `HARNESS_SERVER_CID=vsock:2:5000-<id>`, so their
  `harness-cli` goes over vsock as well. `harness-cli ls` shows the slot as
  `cid=vsock:<guest cid>:<port>-<id>`.
- vsock reaches only the guest's own host. A server on another machine is not
  reachable this way without a forwarder on this host.
- The guest keeps its passt NIC: vsock replaces the harness's path, not the
  agent's network.

## Work that is not about the kernel: `up --no-agent-sudo`

The guest's agent user has passwordless sudo by default, because loading BPF
needs root. For work that does not, create the guest with `--no-agent-sudo`:

```sh
scripts/kvm-runner/kvm-runner.py --name work up --no-agent-sudo --packages git,python,ripgrep
```

The agent's own user then holds no sudo and is not in `wheel`. A second account,
`hadmin`, holds it instead, and this script runs its privileged steps as that
account: waiting on cloud-init, and the `fstab` entry and mount of a `--share`.
`hadmin` is reached with the same host-side key; the guest only has the public
half, so an agent in the guest has nothing to log in to it with.

- **It is chosen when the guest is created.** The choice is recorded in
  `<state>/harness/kvm-runner/<name>/admin-user`, which `provision` and a later `up --share` read. `up
  --no-agent-sudo` on a guest that already exists is refused rather than
  half-applied: destroy it and `up` again.
- **The agent can no longer install packages.** Put what the work needs in
  `--packages` (pacman names) at creation, or install later from the host:
  `kvm-runner.py --name work ssh --admin -- sudo pacman -S <package>`.
- **claude may refuse to start for want of `bubblewrap` and `socat`** ("sandbox
  required but unavailable … Refusing to start without a working sandbox"). The
  default package list does not carry them (it is the eBPF set). Add them at
  creation (`--packages …,bubblewrap,socat`, with the rest of the list, since
  `--packages` replaces it) or later: `kvm-runner.py ssh --admin -- sudo pacman -S
  bubblewrap socat`. Measured on a guest made with this flag: after that,
  `bwrap` runs as the agent's user (unprivileged user namespaces are on).
- **It does not isolate the agent from the guest's own files.** It still owns its
  home, its login and whatever it was given in a `--share`; only root in the guest
  is taken away. Not measured: how the guest behaves for a tool that expects root.

## A VM host that is not this machine: `--on HOST`

`kvm-runner.py` runs on the machine that owns libvirt. For a machine you only
reach over ssh, put `--on HOST` first (`HOST` is anything `ssh` takes, so an alias
from `~/.ssh/config` works):

```sh
scripts/kvm-runner/kvm-runner.py --on host-b --name lab --port 2233 --ssh-key '~/.config/harness/kvm-runner/lab_ed25519' up --block-lan
```

The script and the few `scripts/` files it reads (`SHIPPED_SCRIPTS`) (and, for `provision` and
`sandbox`, the binaries and the kit) are sent to `<state>/harness/kvm-runner/.ship` on HOST
(HOST's own `<state>`, see "Where the guest's files are") as one tar
stream, a file HOST already holds byte for byte is skipped, and the same script
runs there with `--on` removed. Nothing is installed on HOST beyond `<state>/harness/kvm-runner/` and the
guest-access key `--ssh-key` names (`~/.config/harness/kvm-runner/guest_ed25519` by
default, made there if absent, its directory `0700`; see `--ssh-agent` below and "The
key's old place" under it), and `python3` plus what `up` already needs
(`virt-install`, `virsh`, `qemu-img`, `curl`, `passt`, `/dev/kvm`) is enough. Flags
are matched by their full spelling (an abbreviation such as `--o` is refused: the
paths below are rewritten by name). Quote a `~` you mean for HOST (`--ssh-key
'~/.config/harness/kvm-runner/lab_ed25519'`), or your own shell expands it first. Which machine a path means:

- `--ssh-key` and `--share` name paths **on HOST**: the guest is reached from there;
- `--bin-dir` and `--agent-bin` name files on the machine you ran from: they are
  what gets shipped (and a bridged agent's binary is found on your `PATH` as usual).

`ssh` allocates a terminal as it does locally; stdout, stderr and the exit code
are the remote run's own. Anything the script reads from its environment or git
config is **HOST's** under `--on`, not yours: `HARNESS_SERVER_CID` (so `runner up`
there needs `--server-cid`), `--token-file`, and `git config user.*` for `provision`.

**Where the guest's ssh key lives.** By default `--ssh-key` is created on HOST
and stays there. That key opens the guest (and `hadmin`, which can sudo in it),
not an agent's account, and HOST already reaches the guest through qemu itself.
To keep it off HOST anyway, add `--ssh-agent`: the key is made on your machine,
`ssh-add` it (`ssh-add -c` asks on every use), only the `.pub` is shipped, and
the run is made with `ssh -A` so HOST signs through your agent. Afterwards HOST
holds the public half only. **While the run lasts, root on HOST can ask your
agent to sign — for **every key in that agent**, not only this one, so run it from an
agent that holds nothing else you care about (`ssh-agent` started for the purpose);
that window is the price. `--ssh-agent` without `--on` is refused.

**The key's old place.** Until 2026-12-18 the default was `~/.ssh/id_ed25519_kvm_guest`,
beside the user's own ssh keys. A guest made then trusts that key, and nothing looks for
it there now: a command without `--ssh-key` makes a new key and fails to log in. Move the
pair once, on the machine that holds it (HOST under `--on`), keeping the mode:

```sh
d=~/.config/harness/kvm-runner; mkdir -p -m 700 "$d"
mv -n ~/.ssh/id_ed25519_kvm_guest "$d/guest_ed25519" && mv -n ~/.ssh/id_ed25519_kvm_guest.pub "$d/guest_ed25519.pub"
```

or keep passing `--ssh-key` with the path it has. `~/.ssh/config` entries with an
`IdentityFile` for the guest (see "Getting work out") name the key too.

## Keeping the guest off its LAN: `up --block-lan`

passt gives the guest **its host's own address**, so by default the guest can open
connections to whatever the host can: the LAN's routers and servers, and the peers
of a VPN the host is on. Measured on a host in a server rack: a guest user reached
the ssh port of three LAN machines. `up --block-lan` closes that:

```sh
scripts/kvm-runner/kvm-runner.py up --block-lan                       # new guest, or an existing one
scripts/kvm-runner/kvm-runner.py up --block-lan --lan-allow 192.0.2.7 # still reach the harness server
```

It installs `nftables` in the guest and writes `/etc/nftables.conf` right after
the first boot (the gateway and resolvers it names are known only inside the
running guest), enabled as the distribution's own service so it survives reboots.
Replies to connections that came in (the ssh forward, a server that dials the
runner) pass; new connections to `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, <!-- local-identifier-ok: RFC 1918 -->  
`100.64.0.0/10`, `169.254.0.0/16` and IPv6 `fc00::/7`, `fe80::/10` are dropped.
DHCP to the gateway and DNS to a resolver that sits in one of those ranges are let
through, and nothing else to them. The original file is kept as
`/etc/nftables.conf.orig`.

- **The default gateway is dropped too** (after its DHCP, and DNS when it is the
  resolver): passt can map the gateway's address to HOST's own loopback, and on a host
  whose gateway is a public address the ranges above would not have covered it. That
  mapping is passt's documented default and was **not measured here**.
- **Opt-in**, because the default use of this script is a runner that dials a
  server on the LAN: add that server with `--lan-allow` (addresses or CIDRs).
- **It stops the agent's own user, not root.** Root in the guest can delete the
  rules. `--no-agent-sudo` is what keeps root out; without it the agent has
  passwordless sudo and these rules are a speed bump.
- On a guest with no account that can `sudo` the command **fails**; it never
  reports success for a guest it left open.

## The podman sandbox inside the guest: `sandbox`

```sh
scripts/kvm-runner/kvm-runner.py --name lab sandbox        # on HOST, or with --on HOST
```

Makes the guest able to run the podman kit (`scripts/sandbox/`), step by step,
each safe to repeat and each reporting what it did or why it skipped:

1. refuses first if the guest's machine type differs from the shipped binaries'
   (no cross-build) or the guest has no `pacman` (the default image's);
2. as the admin account: `podman` and `catatonit`, and a subordinate id range for
   the agent's user;
3. sends the kit (`scripts/sandbox/`, the helper scripts, `bin/`) to `~/harness/`;
4. builds the image from the shipped, **prebuilt** `sandbox-connect-proxy` (the guest
   needs no Go toolchain: `build.sh` takes `HARNESS_SANDBOX_PROXY_BIN`);
5. copies the agent binary the wrapper bind-mounts (`--agent`, default `claude`;
   `bash` needs none);
6. a smoke run: a `bash` task in the sandbox must run as a non-root user, write its
   worktree and be **refused** a public name (the allow-list is empty by default).

To run a slot's tasks in the sandbox, name a `sandbox-*` preset in `--agent`, e.g.
`--agent bash,sandbox-claude --slot bash runner up`: the profile's bin is the wrapper
`sandbox` put in `~/harness/scripts/sandbox/`, so run `sandbox` first. `runner update`
keeps the kit and the image current after that.

`harness-agent` can be named there too. Its model loop then runs in the guest
beside the runner, with its config and provider key in the guest's
`~/.config/harness/` (`docs/sandbox-agents.md`, "harness-agent"): put them there
yourself, any time, no restart. The key is then as safe as the guest: an agent
the slot runs outside the podman sandbox (`bash`) can read it.

**No login, token or credential is created or copied.** An agent in the sandbox still
needs its own way to a credential (`relay` below). Together with
`--block-lan` the guest is a place whose neighbours cannot be reached and whose
tasks run confined, which is the point of both.

### Checking it on a real VM host

Run these once after a change here; they need a machine with libvirt:

1. `up --block-lan`, then in the guest `curl -m5 https://example.com` answers and
   `timeout 3 bash -c 'echo > /dev/tcp/<a LAN address>/22'` fails.
2. `--on HOST --ssh-agent` with a key loaded only in your agent: `status` works and
   `ls <state>/harness/kvm-runner/.ship/keys` on HOST shows a `.pub` and nothing else.
3. `sandbox` ends with `smoke: passed`.
4. `sandbox` again: every step says `skipped`.

## Keeping the login on your machine: `relay`

The sandbox in the guest needs a way to the model API. `--auth none` leaves that to
a login in the guest, and a guest on a lab machine is not where the login should be.
`relay` makes the guest answer through the **operator's own** machine instead, so
the login (and the refresh token) never leaves it:

```sh
scripts/kvm-runner/kvm-runner.py --on host-b --name guest-1 --port 2233 --ssh-key '~/.config/harness/kvm-runner/lab_ed25519' sandbox
scripts/kvm-runner/kvm-runner.py --on host-b --name guest-1 --port 2233 --ssh-key '~/.config/harness/kvm-runner/lab_ed25519' relay up
scripts/kvm-runner/kvm-runner.py --on host-b --name guest-1 --port 2233 --ssh-key '~/.config/harness/kvm-runner/lab_ed25519' relay status
scripts/kvm-runner/kvm-runner.py --on host-b --name guest-1 --port 2233 --ssh-key '~/.config/harness/kvm-runner/lab_ed25519' relay down
```

`relay` runs on **your** machine, the one that holds the login, and is not re-run on
HOST (so `--on HOST` is required: a guest on this machine has no hop to make).
`--dry-run` prints every command and file and changes nothing. `up` is safe to
repeat. What it puts where:

| where | what |
|---|---|
| your machine | a key per guest, made for this and nothing else (`~/.config/harness/kvm-runner/relay_ed25519-<name>`, or `--relay-key`; one key per guest because sshd applies the first `authorized_keys` line a key matches, so two guests sharing one key would share the first line's `permitopen`); two user units, `kvm-runner-relay.service` (the existing credential relay, serving a socket in a `0700` directory under `$XDG_RUNTIME_DIR`) and `kvm-runner-tunnel-<name>.service` (an `ssh -N -R`, one per guest). The login stays in `~/.claude/.credentials.json`; the unit names its path and nothing of its content. |
| HOST | one line in `~/.ssh/authorized_keys`: `restrict,port-forwarding,command="false",permitopen="127.0.0.1:<the guest's ssh port>",permitlisten="127.0.0.1:1"` and the key. A later `up` with another port replaces that guest's line (the marker comment `kvm-runner-relay:<name>`). HOST is only a hop. |
| the guest | the same key with `restrict,port-forwarding,command="false",permitopen="127.0.0.1:1",permitlisten="127.0.0.1:1"`; an sshd drop-in `StreamLocalBindUnlink yes` (so a socket a killed tunnel left does not block the next one); `~/.config/harness/relay-claude.env` (the two non-secret variables `CLAUDE_CODE_SUBSCRIPTION_TYPE` and `CLAUDE_CODE_RATE_LIMIT_TIER`); and `HARNESS_SANDBOX_RELAY_SOCKET=<socket>` in `~/.config/harness/sandbox.conf`. |

With that setting the sandbox wrapper starts no relay and reads no login. It asks
the tunnel's socket for `/__relay/health` through a link it makes per container,
and **refuses to start the container (exit 2) when nothing answers**, saying the
tunnel is down and that the guest holds no login. It never offers `--mount-auth` in
that case. The link opens the tunnel's socket afresh for every connection, so a
container started before a tunnel restart answers again after it.

- **The tunnel key opens nothing else.** A command run with it prints nothing and
  exits 1; a terminal is refused; neither line allows a connection to anything
  but the one port named above (the guest's own loopback services are out of
  reach even with the key). A TCP listen (`-R` on a port) is refused on both
  lines (measured). What the key *can* still do is listen on a unix socket: sshd's
  `permitlisten` cannot pin one (measured: a path makes it refuse the whole key
  line), so on the guest that is any path the agent user may write and on HOST any
  path the HOST account may write. A key that leaks therefore lets someone listen on
  the relay's socket path in the guest and answer the health check, which
  hands them the requests the sandbox sends (prompts, not your login: the
  sandbox holds only a placeholder). Keep the key on your machine only;
  `relay down` removes the lines.
- **No `-A` and no agent** anywhere: the tunnel unit's command line carries no
  agent forwarding and `--ssh-agent` serves only the steps that already used it.
- **`relay down`** stops and disables the tunnel (and the relay when no other guest's
  tunnel is left), removes the lines it added on HOST and the guest's files and puts
  each file back to what it was before `up`, with two exceptions: a file with no
  final newline gains one, and an earlier `HARNESS_SANDBOX_RELAY_SOCKET=` line of
  your own in the guest's `sandbox.conf` is replaced by `up` and not restored; a step that fails is reported and the
  rest still run (exit non-zero). It also removes the socket the tunnel left in the guest
  (sshd does not unlink it when the tunnel closes), and only if it is a socket. Your
  machine keeps the relay key (`relay_ed25519-<name>` and its `.pub`) and
  `relay_known_hosts`, which a later `up` reuses; delete them by hand to forget the guest.
  With the setting gone the guest refuses as any guest without a login does
  (`cannot read claude's login`, with the usual `--mount-auth` hint).
- **The units live as long as your login session.** User units stop at logout and
  after a reboot unless `loginctl enable-linger` is on for your account; the guest then
  refuses (the safe side) until the tunnel is back.
- **A re-created guest has a new host key**, and the tunnel keeps its first one
  (`accept-new`, per guest): it then fails with "host key changed" every few seconds.
  Remove that guest's entry from `~/.config/harness/kvm-runner/relay_known_hosts`.
- **What the guest can still spend.** The relay adds your credential only to the
  requests its rules name (`POST /v1/messages`, which covers `count_tokens`); any
  other is answered `403` and logged `DENY` in its journal. So an agent in a sandbox in
  the guest can spend your subscription on those while the tunnel is up; it cannot take
  it away. When a new claude calls another endpoint (`DENY` lines, the agent failing),
  `relay up --allow 'METHOD /PREFIX[,...]'` adds it to the unit, after the relay binary
  has checked the rules (a malformed one, or a binary built before them, stops `up`
  before anything is written). The relay unit is one for every guest, so the latest
  `relay up` decides its rules: one without `--allow` drops them and says so; pass the
  same `--allow` each time. The guest's own
  `HARNESS_SANDBOX_INJECT_ALLOW_CLAUDE` does not reach this relay, and the wrapper
  warns when it is set. Docs: `docs/sandbox-features.md`, "Credential injection".
- **It also refuses requests whose body has the provider contact others** (a web
  fetch, an MCP server, an image by URL; same section), and so does the sandbox in
  the guest, which is where a task's `--no-web-search` takes effect. `relay up`
  refuses a relay binary without that check. A relay that is already running keeps
  the build it started with: after `make helpers` on your machine, run `systemctl
  --user restart kvm-runner-relay.service`. The guest needs the new kit and image
  (`sandbox`, or `runner update`); the wrapper there refuses an image without it.

Measured 2026-12-18 on two throwaway `sshd` (OpenSSH 10.6) standing in for HOST and
the guest, with the unit's own command line: the tunnel comes up and answers
`/__relay/health`; a killed tunnel (`kill -9`) leaves its socket and the next one
replaces it; a `relay-link` started before that answers again after it; a command
or a terminal with the key is refused; a connection to any port but the named one
is refused on HOST's line (and a port nothing listens on is the only one the
guest's line names). `ssh -J` is not used: `ssh -vv -J` builds its own hop command
and passes on none of `-i` or `-o`, so the tunnel's hop is an explicit
`ProxyCommand` carrying the key.

Measured 2026-12-18 against a real HOST and an Arch guest (OpenSSH 10.6, claude
2.1.352), with the operator present: after `sandbox` (the guest's kit predated the
relay and had to be sent again), `relay up` exited 0 and `status` showed both units
active and both sockets answering. The guest held no `~/.claude*`. A sandboxed claude
one-shot answered, and the relay's journal on the operator's machine logged its `INJECT
POST api.anthropic.com /v1/messages -> 200`. With the tunnel stopped the same one-shot
exited 2 with the tunnel-down message and no `--mount-auth`, though the old socket file
was still in the guest. Started again, it answered. A `kill -9` of the tunnel's ssh was
followed by one restart of the unit and an answer. **A claude whose first request went
before a tunnel restart made its second request after it, in the same container, and
answered.** On HOST's line and on the guest's, a command exits 1, a terminal is refused,
a TCP `-R` is refused (port 18080 as well as 1), and a `-W` to any port but the named
one is `administratively prohibited`. An interactive claude opened at the prompt as
`Opus 5.5 · Claude Max` with no login, trust or onboarding screen, and answered a typed
prompt. `relay down` left HOST's `authorized_keys`, the guest's `authorized_keys` and
its (absent) `sandbox.conf` byte for byte as before `up`.

## A guest the server dials into: `up --forward-runner`, `runner up --listen`

`runner up` dials the server (`--server-cid`). A site that lets nothing back out to the
server, a guest-LAN rule from `--block-lan` aside, cannot do that, so the guest's runner
can instead **listen** and the server dial it (`agent-runner --listen`).

```sh
scripts/kvm-runner/kvm-runner.py up --forward-runner 192.0.2.5:7541     # one LAN address of the guest's host -> the guest's 7541
scripts/kvm-runner/kvm-runner.py runner up --listen 7541 --server-pubkey-file server.pub
```

- `--forward-runner ADDR:PORT` is a passt forward from **one** address of the guest's
  host (never every interface: a host can carry a public address on its loopback) to
  the guest's port. On an existing guest the domain is redefined and the guest
  restarted, which is refused while a task runs.
- `--listen PORT` replaces `--server-cid`; the two are exclusive. The runner refuses
  `--listen` without the server's **public** key, so the file is required: the flag,
  else `$HARNESS_SERVER_PUBKEY_FILE`, else `$HARNESS_SERVER_PUBKEY` (a value, written
  to a file under `<state>/harness/kvm-runner/<name>/`). It is copied into the guest and, under `--on`,
  shipped.
- The tool then prints what the operator runs, and runs none of it (they need
  `runner_enroll` and `runner_admin`):
  `harness-cli runner enroll --label NAME <pubkey>` and `harness-cli server dial-runner
  --via <a registered listening runner's id> ws:ADDR:PORT-*`.
- **`server dial-runner` is one-shot**: it is not repeated when the guest, the relaying
  runner or the server restarts, and a runner's id changes when it restarts, so run it
  again each time (`docs/operations.md`). The lasting form is a dial record that goes
  through the relay runner's own record:
  `harness-cli runner dial add ws:ADDR:PORT-* --key <the guest's key prefix> --label NAME
  --via-record <the relay runner's record id>`. The relay runner is registered by a
  dial record itself (`runner dial ls` prints its id), `ADDR:PORT` is the
  forwarded address as the relay runner reaches it (a literal address ending in `-*`,
  not a host name), and the guest's key is the one enrolled above. The server then needs
  no route to the forwarded port, so no router rule: it asks the relay runner to open
  the connection, and does so again after any restart. While the relay's record has no
  runner the guest's record waits (`runner dial ls`: `waiting for relay record <id>`).
- Measured here: a registered listening runner on the same LAN as the guest's host
  reached the forwarded port, and a one-shot `--via` registered a guest through it
  (`link=via:<relay>` in `ls`). The lasting form was measured on a dummy harness with
  three runners on one machine: the target returned by itself after the relay runner was
  restarted (its new identity) and after the server was restarted. Not measured here:
  the lasting form on a real VM host.

## What this does NOT give you

- **Isolation from the host's LAN, unless you ask for it** (`up --block-lan`
  above): the guest shares its host's address and reaches whatever the host does.
- **A fresh kernel per task.** The guest kernel outlives every task on the slot.
  Pinned programs in bpffs, attached tc/XDP/kprobe hooks and changed sysctls
  carry into the next one. `snapshot` / `revert` is the cleanup — and a revert
  takes every task on the guest with it.
- **A blast radius of one task.** When the guest panics, the runner's connection
  drops and the server marks **every** task active on that runner Failed, each of
  which a human then resumes. That is why `--max-tasks` defaults to 1 here
  instead of the 4–8 a busy slot carries. Keep unrelated work on another slot.
- **Any isolation inside the guest.** BPF needs root, so the agent has
  passwordless sudo (unless the guest was made with `--no-agent-sudo`, above): it
  can destroy its checkout and its credentials. Put
  nothing in the guest you cannot re-create. The VM is the wall; inside it,
  everything is trusted.

## Getting work out

Two shapes, and which one you want depends on where the code lives.

**Work created in the guest** — nothing to set up. The host reads the guest's
repo over the ssh forward that already exists, so no credential ever goes into
the guest:

```sh
# ~/.ssh/config: Host <name> / HostName 127.0.0.1 / Port 2222 / IdentityFile …
git remote add kvm <name>:workspace/<repo>
git fetch kvm 'refs/heads/harness/*:refs/remotes/kvm/harness/*'   # task branches too
git push origin <branch>
```

**A host repo you want the guest to work on** — share it, and the transfer step
disappears: the agent's commits land in the host's own `.git`, so all that is
left for you is `git push`.

```sh
scripts/kvm-runner/kvm-runner.py up --share ~/workspace/<repo>   # also adds it to an existing guest
scripts/kvm-runner/kvm-runner.py provision                       # mounts it, with an fstab entry
```

The share is mounted at the **same absolute path** in the guest, so a path means
the same thing on both sides.

Three things about it are worth knowing:

- **The guest needs an idmap, and libvirt's default is the wrong way round.**
  For a rootless virtiofsd libvirt maps guest *root* to the host user and guest
  1000 into the subuid range, so the agent cannot write the share at all —
  host files read as root-owned inside the guest, and git adds "dubious
  ownership" on top. `up --share` installs the keep-id equivalent instead (the
  agent's own uid maps through unchanged, everything else to subuids) and
  bounces the guest once, because a filesystem device and its shared memory
  backing are both boot-time.
- **An agent with root in the guest can write whatever you export.** Export one
  repo, not `$HOME` — the same trade the podman kit makes with its bind mounts.
- **Do not give a guest slot the same `--roots` entry as a host slot.**
  That is the one configuration where the server cannot tell the two runners
  apart. A share alone does not cause it: a task's repo must equal one of a
  runner's roots, so a host slot serving `~/workspace/<repo>` and a guest slot
  serving `~/workspace` never both match the same repo, and the guest's
  no-worktree slot never creates worktrees anyway.

Landing to a trunk still works the way it does from any other separate runner
host: push, then fast-forward the trunk-authoritative checkout.

## Authentication

`--auth none` is the default: the guest holds its own login. `--auth token`
installs a revocable token file and exports it to the slot instead.

Both halves of the podman kit's argument for token auth were checked here and
**neither transfers to a VM** (measured 2026-09-08):

- *"token auth costs you resume"* is a property of the container's **ephemeral
  HOME**, not of token auth. A guest's home is a real disk, so `~/.claude` keeps
  the session store across tasks and slot restarts — a real transcript was found
  at `~/.claude/projects/<cwd-hash>/<uuid>.jsonl` after a run.
- *"token auth keeps the refresh token out of the sandbox"* is false here.
  After one run under `CLAUDE_CODE_OAUTH_TOKEN`, the guest's
  `~/.claude/.credentials.json` held a full `claudeAiOauth` blob **including a
  refreshToken**, plus a trustedDeviceToken. The token is exchanged for exactly
  what it was meant to avoid.

Copying the host's `~/.claude` in — the VM analogue of the kit's mount auth — is
**not offered**: that directory is hundreds of MB of host transcripts, while the
credential inside it is a single small file.

## Time zone

The image is UTC, so a guest on a non-UTC host would show every `date` and file
time offset from the host's. `up` writes the host's time zone into the guest's
cloud-config (`timedatectl show -p Timezone`, else `/etc/localtime`);
`--timezone NAME` overrides it (`--timezone UTC` keeps the image's). It applies at
creation. A guest that already exists is changed by hand:
`kvm-runner.py ssh --admin -- sudo timedatectl set-timezone <name>`, which takes
effect for new processes at once (a runner already running keeps the zone it
started with, in its own log lines, until it is restarted).

## Where the guest's files are

Everything this script keeps on the machine that owns libvirt is under
`<state>/harness/kvm-runner/`, `<state>` being `$XDG_STATE_HOME`, else
`~/.local/state` (`scripts/harness_dirs.sh` decides; on HOST under `--on`, HOST's
own): the downloaded images, `<name>/` per guest (its disk, `admin-user`,
`known_hosts`, the domain XML this script defined) and, on a HOST used with
`--on`, `.ship/`.

These lived in `~/vm/` before. Nothing moves them: a guest made then keeps
booting, because its libvirt domain names the old disk path, but this script looks
for its files in the new place. A guest made with `--no-agent-sudo` then loses its
`admin-user` marker, and every privileged step runs as the agent's user and fails.
To move one guest (on HOST, for a guest there):

```sh
export LIBVIRT_DEFAULT_URI=qemu:///session
old=~/vm new=~/.local/state/harness/kvm-runner      # or $XDG_STATE_HOME/harness/kvm-runner
n=<name>
scripts/kvm-runner/kvm-runner.py --name $n down     # refused while a task runs
mkdir -p "$new" && mv "$old/$n" "$new/"             # and the images: mv "$old"/*.qcow2 "$new/"
virsh dumpxml --inactive $n | sed "s#$old/#$new/#g" > "$new/$n/domain-moved.xml"
virsh define "$new/$n/domain-moved.xml"
virsh domblklist $n                                 # the disk is under $new now
```

- **Snapshots carry the old path too.** Each one keeps a copy of the domain XML,
  and `revert` restores it, disk path included. Redefine each the same way:
  `virsh snapshot-dumpxml $n <tag> | sed "s#$old/#$new/#g" > f.xml`, then
  `virsh snapshot-create $n f.xml --redefine`; `snapshot-dumpxml` shows the new
  path afterwards.
- **`<state>` follows `XDG_STATE_HOME` in the environment the script runs in.**
  `ssh HOST cmd`, which `--on` uses, reads no login profile, so if HOST exports
  the variable only there, `--on HOST` and the same command typed on HOST look
  in two directories. Set it in both or in neither.
- `~/vm/.ship` on a HOST used with `--on` is not needed: the next run ships again.
- Not run here: these steps were written without a guest to move. Check
  `domblklist` and `snapshot-dumpxml` before deleting anything under `~/vm`.

## The image

The default is the Arch cloud image, overridable with `--image-url`. Know what
the default URL's `/latest/` means for the cache: the file it downloads to is
named from the URL and carries **no version**, so once `<state>/harness/kvm-runner/<basename>` exists
nothing re-fetches it and the guest is pinned to whenever `up` first ran,
silently, while the URL keeps claiming to be current. `up` prints the cached
image's fetch date for that reason; `--refresh-image` re-fetches.

Changing distro is more than the URL: `--osinfo` must match the image, and the
cloud-init package list is **pacman names**, so a non-Arch image needs
`--packages` too or it comes up with no toolchain.

What the default gave on 2026-09-08: kernel 7.2.2 (newer than the host's),
`/sys/kernel/btf/vmlinux` present, `bpftool` / `bpftrace` / `clang` /
`linux-headers` installed, `bpf() syscall is available`, kprobe and xdp program
types available.

## Checking the claims instead of trusting them

| claim | how to check |
|---|---|
| the guest can load BPF | `ssh -- sudo bpftool feature probe \| grep -E 'syscall is available\|BTF'` |
| BTF is there for CO-RE | `status` prints `btf present`; else `ls /sys/kernel/btf/vmlinux` |
| the slot is connected | `status` prints each slot's `connect(s)` count and log tail |
| the slot runs the build you shipped | `readlink /proc/<pid>/exe` — no `(deleted)`, and its inode equals the on-disk one |
| agents get colour | `tr '\0' '\n' < /proc/<slot-pid>/environ \| grep TERM` |
| no stale credential in the env | the same, grepping the token variable — it must be **absent**, not empty |

## Traps this cost, so you do not pay them again

- **The runner sets no `TERM` on the PTY it opens**, so the agent inherits the
  runner's, and a slot started from a TTY-less context (`ssh host cmd`, nohup
  from a script, a unit) has none at all — the agent then renders monochrome. A
  slot started from a terminal picks up `xterm-256color` by accident. This script
  exports it explicitly (`runner up --term`).
- **An empty token variable is worse than an absent one.** `$(cat missing-file)`
  exports it set-and-empty, and the agent can then take the token path with
  nothing in it instead of reading the credentials the guest holds.
- **Re-provisioning a live guest hits `ETXTBSY`**: you cannot write over a binary
  a running slot is executing. `provision` stages and renames instead — the
  running process keeps the old inode, so restart the slot to pick up the new
  one (`systemctl --user restart agent-runner-<slot>.service` in the guest).
- **`bin/` in a task worktree is not the fleet's build.** `provision` ships the
  **main checkout's** `bin/` on purpose (`--bin-dir` to override): a worktree
  build is refreshed by nothing, so the guest would drift into the one slot
  running a private build.
- **Firewall rules loaded by the ssh session that is running them cut that session
  off.** The session began before connection tracking did, so its replies read as new
  connections to a private range and are dropped; the command hangs. `--block-lan`
  therefore installs the rules and lets a timer load them 3 s later, then checks over
  a fresh connection. A script that feeds a program to `bash -s` on stdin has a cousin
  of this trap: anything it starts that reads stdin eats the rest of the script
  (`sandbox` runs its wrapper with `< /dev/null` for that reason).
- **`provision`'s seed commit needs a git identity, and a machine you run it from
  (any remote VM host under `--on`) may have none.** The commit used to fail after
  `git init` and the next run saw a repository and did nothing, leaving one with no commit
  for `git worktree` to branch from. It now carries an identity of its own when there is
  none, and a repository with no commit is repaired.
- **The Arch cloud image has no `hostname` binary.** Under `set -e` that aborts a
  provisioning script with 127; `uname -n` is always there.
- **`virsh domstate` is translated.** On a non-English host it answers something
  other than `running`, and a naive comparison reads a live guest as off. This
  script runs virsh under `LC_ALL=C`.
