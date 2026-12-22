# runner_admin by scope, and a host-name grant condition — design

Date: 2026-12-21. Line references are to `main` at `7545e2ad`.

**Status: IMPLEMENTED** (plan `docs/superpowers/plans/2026-12-21-runner-admin-scope-and-host-conditions.md`). It continues
`2026-11-26-grant-conditions-and-bound-enrollment-design.md` (C1–C18) for the
second power a task-scoped runner provisioner holds, and amends that spec's C9
and C14 (§ Amendments).

## Problem

A script that rents a runner for one task (an EC2 VM made for task T, torn
down when T ends) authenticates with a credential task
(`2026-11-21-credential-tasks-design.md`). It needs two powers: enroll the VM's
key, and add the dial record the server reaches the VM through (the VM
listens; nothing on the server's side is opened). After bound enrollment the
first is narrow and the second is not.

- **P1 — `runner_admin` has no scope.** `cli/verb/caps.go:558` declares it
  `ScopeNone`; `runner dial add` / `ls` / `rm` and `server dial-runner` need the
  bit alone (`authority/need.go:220,229-231`). A credential holding it over
  `subtree`, measured by `scripts/verify_authz` group `runner-scope`
  (`7545e2ad`):
  - lists every dial record, with each record's candidates and last dial error
    (`server/runner_dial_handler.go:93-101`);
  - adds a record on any enrolled key, including an unbound one outside its
    `runner_enroll` scope: `runnerKeyForDial` resolves among all keys
    (`server/read_access.go:592-597`);
  - removes any record by id (`server/runner_dial_handler.go:104-131`).
- **P2 — the destination is unconstrained.** A record's candidates are any
  `transport:host:port-id`, host name or `ws(s)://` URL
  (`connauth/candidate.go:53-87`, `:119-136`); the server dials them for as long
  as the record exists. So a holder can make the server open connections to
  any address it can reach, its own LAN included. The handshake fails against
  anything that is not an enrolled runner, so this is not a takeover; it is the
  server's network reach handed to whoever holds the bit.
- **P3 — a single `server dial-runner` leaves no record of who asked.** Observed
  on a dummy harness (2026-12-21): the success path logs nothing and the
  failure paths log only the target (`server/dial_runner_handler.go`). Dial
  records do name their adder (`AddedBy`, `server/runnerdials.go:28`; shown as
  `by=` in `runner dial ls`, logged on add and remove).

## Intent

- A provisioner's credential reaches only the dial records of runners for its
  own tasks (P1), the same shape `runner_enroll` got from C1.
- A provisioner's credential can name only destinations under a domain the
  operator chose (P2). The VM's address is not known when the credential is
  issued; a name under the operator's zone is. Compared with today, abusing
  the server's reach then needs the credential AND write access to that zone.
  Where the destinations are known as addresses, the credential can name
  those addresses or ranges instead (R13).

## Decisions taken

**operator** = the human chose it in conversation (2026-12-21). **this spec** =
the author chose it while writing; those rows are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| R1 | **`runner_admin` becomes a scoped bit, read against the key a record is bound to**, as C1 reads `runner_enroll`. Global scope = today's behaviour. A narrower scope reaches a record whose key is bound to tasks that are all inside it; a record on an unbound key needs global | operator (scope it, as C1), this spec (the reading through the key) |
| R2 | **This changes what `runner_admin` means.** The reverse-dial spec's D11 called it "the server's network reach". A scoped grant now means "keep the server reaching the runners of these tasks". D11 was that spec's own choice, not the operator's | operator (2026-12-21, by asking for R1) |
| R3 | **A new condition kind, `host_set`, applicable to `runner_admin` only.** It bounds the host part of every candidate a record carries. Amends C9 (two kinds) and C14 (no host conditions) — § Amendments | operator (constrain by domain name) |
| R4 | **Reversed by R13.** Was: under a `host_set` condition an IP literal is never admitted; only names are compared, which removed C14's canonicalisation problem. Recorded as decided by the operator ("names, not addresses"). The operator said nothing about addresses: "names, not addresses" was this spec's own argument (one host under several spellings could slip past a comparison), carried to the operator's column | this spec (misattributed to the operator) |
| R5 | **An entry is an exact name or a domain suffix.** `vm1.runners.example.com` admits that name only. `.runners.example.com` (leading dot) admits every name strictly below it, not the apex. Matching is on whole labels. No wildcards, no patterns (C5) | this spec |
| R6 | **Canonical form, applied to entries and to candidate hosts alike:** ASCII only (a non-ASCII name is refused; write its `xn--` form); lower-cased; one trailing dot removed; 1–63 bytes per label of `[a-z0-9-]`, not starting or ending with `-`; at most 253 bytes in all. An entry or a host that fails this is refused, not coerced | this spec |
| R7 | **A `host_set` may also bound the port.** It carries optional port spans; none = every port. The deployment fixes the ports (the EC2 scripts listen on TCP 8540 and UDP 8541), so they are known when the credential is issued. When a name is pointed at an address it should not reach (R8), the spans keep the server's attempts to those ports. *Reversal*: the first draft bounded the host only, on the ground that the port is the VM's own choice and adds no protection the name does not give; both halves were wrong. A residual hole is not a reason to leave a smaller one open. The bound is joined with `+` (`hosts:…+ports:…`), not `;`: the spelling is pasted into shells, where an unquoted `;` ends the command and the grant goes out with every port (final review) | operator (2026-12-21), this spec (the separator) |
| R8 | **Resolved addresses are not checked.** Whoever can write the zone can point a name at any address, the LAN included. Checking every resolution against an address rule (no private or loopback, or an allowed CIDR) is deferred until a need is seen | operator (2026-12-21: "far better than nothing"; the address check later) |
| R9 | **`server dial-runner` (one dial, no record) needs `runner_admin` global and unconditioned.** It names a literal address (`server/dial_runner_handler.go:115`: names go through dial records only) and no key, so neither R1 nor a `host_set` can admit it. A narrower or conditioned grant is answered by a new `DialRunnerStatus.outside_reach`, whose text names what is missing. *Reversal*: the first draft answered it as a missing bit (`permission_denied`); seen on a dummy harness, that tells a holder of `runner_admin` to ask for `runner_admin`, and records a caps request for the bit it already holds | this spec (2026-12-21, while implementing) |
| R10 | **A record through a relay (`--via-record`) needs the relay's record in reach too**, by R1 on the relay record's key; otherwise a holder could route through a runner it was not given. Under a `host_set` condition no relayed record can be added: its candidates are addresses (`connauth/candidate.go:151-160`) that the relay dials from its own network, and an address entry (R14) names an address as the server reaches it, so it does not say which host the relay would reach. *Amended with R13*: the reason was that the candidates are literals, which R4 refused. Only the named relay record is checked, not the chain behind it: a record in reach that an operator built through one out of reach still carries the caller's record through it. That chain is the operator's construction | this spec |
| R11 | **Out of reach answers as unknown**, as C1 does: a key outside reach is `key_not_found`, a record outside reach is `not_found`, and `runner dial ls` omits it. Two answers still say something exists outside reach and are kept: `duplicate_candidate` (the candidate text is another record's) and `via_record_in_use` (another record relays through this one). Each needs the caller to already know the text or own the record; hiding them would need a per-caller duplicate rule or a removal that strands another record | this spec |
| R13 | **A `host_set` may list IP addresses and address ranges, and an IP-literal candidate is compared against them.** *Reversal of R4*: the operator wants an address writable where a name is (2026-12-21). C14's canonicalisation problem is met by giving addresses one canonical form of their own (R14) and by keeping the two kinds apart: a name entry never admits an address candidate and an address entry never admits a name, since a name is not resolved to be compared (R8) | operator (addresses writable), this spec (the two kinds kept apart) |
| R14 | **Address entries and their canonical form.** An entry is an address (`10.0.0.5`, `2001:db8::1`) or a range in CIDR form (`10.0.0.0/24`, `2001:db8::/32`). The text is parsed as an address (Go `net/netip`) and stored in that parser's text form: IPv6 lower-case and compressed, IPv4 dotted decimal with no leading zeros. Refused, not coerced: a range with bits set below its length (`10.0.0.1/24`), a zone (`fe80::1%eth0`), and an IPv4-mapped IPv6 address or range (`::ffff:10.0.0.5`; write `10.0.0.5`). A range of full length (`/32`, `/128`) is stored as the address, so one set has one form. A candidate's address is parsed the same way, an IPv4-mapped one is read as its IPv4 address, and one with a zone is admitted by nothing. An address entry admits that address; a range admits every address inside it. Containment: an address or range is contained by an equal or wider range of the same family | this spec |
| R15 | **A name whose last label is numeric is not a name.** All decimal digits, or `0x` followed by hex digits: refused as an entry, and a candidate host of that shape is admitted by nothing. `127.1`, `2130706433` and `0x7f000001` are not addresses to `net/netip`, so R14 would leave them to the name rules, but the C resolver (`inet_aton`) reads each as `127.0.0.1`. No DNS name ends in such a label (a top-level domain is never numeric) | this spec |
| R12 | **No re-grant migration**, as C3. Before landing, the operator lists `runner_admin` holders (`harness-cli ls --json --finished all`, `scope_by_cap`); a holder whose `runner_admin` is not global loses records on unbound keys and is re-granted by hand | this spec (the step), operator (runs it) |

## Amendments to 2026-11-26

- **C9** gains a third kind: `host_set`, applicable to `runner_admin` (R3).
- **C14** stays for forwards: a forward's host is still unbounded, and
  `PortRange` still bounds the port only. Its reason — one host under several
  spellings — is met in `host_set` by one canonical form for names (R6) and
  one for addresses (R14), never compared with each other (R13), and by
  refusing names an address parser would read as an address (R15).

## Amended 2026-12-22

`2026-11-26-grant-conditions-and-bound-enrollment-design.md`, § Amendment:
host and port conditions, changes three things said here:

- **R3, R7**: `host_set` is no longer a kind the server holds. A `hosts:`
  condition is a spelling of `host_port_set`, one pair per entry (H4 there);
  kind 3 on the wire and in a stored record is converted when read. § Condition
  below describes the wire format of kind 3 and the matching of one host entry,
  both still in force; `authority.Condition` no longer has `Hosts` and `Spans`,
  and "no spans = every port" is the span 0–65535 on each pair.
- **"C14 stays for forwards"** above: it does not. A forward's host is bounded
  by the same kind (H3 there).
- **A client from before that change** cannot decode a listing that holds any
  host and port condition, a `hosts:` one included.

## Anti-goals

- A conditioned `runner_admin` that admits a name or an address outside its
  entries, an address through a name entry or a name through an address
  entry, or a candidate it never compared (a relayed record, a single dial).
- A scoped `runner_admin` that reaches a record on an unbound key.

## Non-goals

- The address check on resolution (R8).
- Removing a record when its key's tasks all end. `runner unenroll` already
  removes a key's records (`removeDialsOfKey`, D5 of the reverse-dial spec); the
  provisioner unenrolls on teardown.
- Recording who ran a single `server dial-runner` (P3). R9 leaves that verb to
  global, unconditioned holders; a log line naming the caller is a one-line
  change outside this design.
- The provisioner itself (pillar D), and the separate repository holding the
  EC2 scripts.

## Design

### Gate (R1, R9–R11)

`runnerKeyForDial`, the `runner dial ls` rows and `runner dial rm` all resolve
through one reach, the sibling of `enrollReach`
(`server/runner_keys_handler.go:24`):

```go
// DialReach is the caller's runner_admin target set and its condition
// (server/gate/read.go): Covers(bound), Admits(obj), Conditioned(), Unrestricted().
func (p Principal) DialReach() DialReach
```

A record is in reach when `Covers(key.Bound)` holds
and, if the override carrying `runner_admin` is conditioned, every candidate of
the record is admitted (§ Condition). One predicate decides all three verbs, so
a record the caller may add is one it can list and remove.

| Verb | Unconditioned, narrower than global | Conditioned (`host_set`) |
| --- | --- | --- |
| `dial add` | key in reach (R1); with `--via-record`, the relay's record in reach too (R10) | as left, and every candidate admitted; a relayed record is refused (R10) |
| `dial ls` | rows whose record is in reach | as left |
| `dial rm` | record in reach, else `not_found` | as left |
| `server dial-runner` | `outside_reach` (R9) | `outside_reach` (R9) |

A candidate outside the condition on a key in reach answers a new
`RunnerDialStatus.outside_condition`, as forwards and actions answer theirs.

`capAuditTable` drops `ScopeNone` for `runner_admin`, and
`server/scope_percap_completeness_test.go:142` moves it to `capResolvedVia`,
as `fbfd7cb3` did for `runner_enroll`.

### Condition (R3–R7)

Wire (`runner/protocol/message.bgn`, beside `PortRangeCondition`):

```
enum ConditionKind:
    ...
    host_set = 3, "host_set"   # runner_admin: the host of every dial-record candidate

format HostEntry:              # canonical (R6); a leading '.' marks a suffix (R5)
    len   :u8                  # 1..254
    bytes :[len]u8

format HostSetCondition:       # at most 8 entries and 8 spans; the server refuses more
    entries_len :u8
    entries     :[entries_len]HostEntry
    spans_len   :u8            # 0 = every port (R7)
    spans       :[spans_len]PortSpan

format GrantCondition:
    ...
        ConditionKind.host_set => host_set :HostSetCondition
```

`authority.Condition` gains `Hosts []string` (canonical, sorted, unique); its
`Spans` (merged, as `port_range`'s) serve as the port bound, empty = every
port. `Object` gains `Host string` beside the existing `Port`. The four
operations, each the host test AND the port test:

- `Allows`: the object's host is an exact entry, or ends with `"." + s` for a
  suffix entry `.s`; and the spans are empty or one of them holds the port.
- `Contains(d)`: every host entry of `d` is admitted by `c`, where an exact
  entry is admitted as a host is, and a suffix `.t` is admitted by an equal
  suffix or by a suffix `.s` with `t` ending in `"." + s` (an exact entry never
  contains a suffix); and `c` has no spans, or every span of `d` lies inside
  one of `c`'s (`d` with no spans is contained only by `c` with none).
- `Intersect`: the host entries of each side the other contains, and the
  spans' overlap (`port_range`'s rule; no spans on one side = the other's).
  An empty overlap of spans on two sides that both had spans admits nothing,
  expressed as no host entries. A `host_set` with no entries admits nothing and
  decodes as that, as `port_range` with no spans does (the grammar refuses an
  empty list from a writer). Refusing it at decode, as the first build did, made
  a client show the body as no condition.
- `Label`: `hosts:vm1.runners.example.com,.runners.example.com` and, when
  spans are present, `+ports:8540-8541`.

The candidate's host and port come from the same parse that accepts it:
`transport:host:port-id`, or a URL's `WebSocketTarget.Host()` (its port, or
80 / 443 for `ws` / `wss` when it has none). A host that parses as an IP
address is compared against the address entries only (R13, R14); any other
host against the name entries only, after R6 and R15.

Address entries live in the same `Hosts []string` and the same `HostEntry`
bytes, in R14's text form, so neither the wire nor the WAL changes. An entry
is an address or range when it parses as one, else a name: no canonical name
parses as an address (a name holds no `:` or `/`, and R15 refuses the numeric
last label every IPv4 address ends in), so the reading is unambiguous. `Allows`, `Contains` and `Intersect` keep the
shapes above, with an address entry admitting or containing as R14 says.

Disk: `WALCondition` (`server/wal.go:43`) gains `Hosts []string \`json:"hosts,omitempty"\``;
the spans use its existing `Spans` field.
A server older than this change reads kind 3 through `conditionFromWAL`
(`server/scope.go:89`), whose `NewCondition` refuses an unknown kind, and so
holds it as kind 0, which reaches nothing (C7). No transition is needed.

CLI grammar, in `cli/verb/grant_condition.go` beside `ports:` and `actions:`:

```
--grant-condition runner_admin=hosts:<name>[,.<domain>…][+ports:<p>[-<q>][,…]]
```

### What changes on the wire and on disk

Appended only: `ConditionKind.host_set` and its body, `outside_condition` on
`RunnerDialStatus`, `outside_reach` on `DialRunnerStatus` (added while
implementing, R9), `Hosts` in the WAL's condition JSON. Every format involved
is client→server or server-stored; no runner decodes any of them, so only the
server needs a restart. Run `scripts/wire-skew-check.sh`. A client built before
this change (harness-cli, the TUI, the WebUI's wasm, on any host) cannot decode
a listing once a task it can see holds a `hosts:` condition (`GrantCondition`'s
unknown arm is an error): rebuild the clients on every host before granting one.

R13–R15 change no byte layout. A server built before them refuses an address
entry when it is granted (the old `CanonicalHost`), and reads one already
stored as a body it cannot build, so kind 0, which reaches nothing (C7). A
client built before them decodes the bytes but cannot build the condition, and
shows it as unknown. Neither case widens a grant; rebuild the server and the
clients before granting an address.

## Surfaces

Walk `surface-parity-checklist` items 1–39 for:

- `hosts:` in the `--grant-condition` grammar wherever a condition is written:
  CLI (`cli/verb/grant_condition.go`), TUI authority picker
  (`tui/authoritypicker_overrides.go`), WebUI (`webui/static/main.js`,
  `webui/static/next/manage/authority.js`, `approve_scope.js`), and the help text
  of each;
- its display wherever conditions are shown (`Label`, `webui/static/task_models.js`);
- `outside_condition` in the result text of `runner dial add` on the three
  surfaces;
- the `runner_admin` catalog text (`cli/verb/caps.go:181-182`) naming the scope
  reading and the condition.

## Testing

- `authority`: `Allows` / `Contains` / `Intersect` for exact and suffix
  entries, including the apex (`.example.com` does not admit `example.com`),
  label boundaries (`.example.com` does not admit `badexample.com`), case and a
  trailing dot (R6), a non-ASCII host; address entries and ranges (R14: the
  canonical form, the refusals, an IPv4-mapped candidate, a zone, a range
  containing a narrower one and not a wider or other-family one), a name entry
  never admitting an address nor an address entry a name (R13), and numeric
  last labels (R15); with spans, a port
  outside them, a URL with no port against spans that omit 80 / 443, and
  containment of a span-less child under a granter with spans (refused).
- Server handlers, beside `server/runner_keys_scope_test.go`: each row of the
  gate table, refused and allowed side by side; a relayed add with the relay's
  record out of reach; `outside_condition` for a name outside the set, an IP
  literal and a relayed add under a condition.
- `scripts/verify_authz` group `runner-scope`: the three `-unscoped` cases
  become refusals with an allowed case beside each, and add / ls / rm under a
  `host_set` credential with ports (an admitted name and port, a name outside,
  an admitted name on a port outside, an IP literal). The
  negative control: with the condition check removed the outside and literal
  cases go red.
- C7: a WAL record of kind 3 read by a build without `host_set` support reaches
  nothing.
- Dummy harness: a credential holding `spawn,runner_enroll,runner_admin` over
  `subtree` with `runner_admin=hosts:localhost` rents a listening runner for its
  own task end to end through the candidate `ws:localhost:<port>-*` (the name
  resolves through `/etc/hosts`, so no resolver is set up), and is refused
  `ws:127.0.0.1:<port>-*` (a name entry admits no address, R13) and a record
  on the instance's own key (R1). With `runner_admin=hosts:127.0.0.1` the same
  rental succeeds through `ws:127.0.0.1:<port>-*` (R14).
