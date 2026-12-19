# A dial record that reaches its runner through another record's runner — Design

Date: 2026-12-17

Status: DECIDED (operator, 2026-12-17): a dial record may name another dial record whose
runner relays for it (`--via-record`), and this reverses D18 of
`2026-11-04-persistent-reverse-dial-and-runner-kick-design.md`, which put "a persistent
registration through a relay runner" out of scope. Not yet approved as a whole: the
operator's answers to §10 and the plan come next.

Amended 2026-12-20 (issue `via-record-depth`): decision 3, two hops only, is reversed — the
via record may itself have a via. §3's non-goal, §4.2's `ViaRecordHasVia` refusal and §4.5's
one lock per relay read as they were decided; what replaced them is A13 of
`2026-11-04-persistent-reverse-dial-and-runner-kick-design.md`.

## 1. Intent

Some runners cannot be reached by the server directly but can be by a runner that is
already registered and listening (a guest in a site whose firewall lets only that
listening runner in). `server dial-runner --via <runner id>` relays once, and the
connection lasts only as long as the relayed connection does. A dial record is the lasting
form — the server redials after every drop and after its own restart — but its candidates
must be addresses the server itself reaches. So the lasting form is unavailable exactly
where the relay is needed, and the one-shot is re-issued by hand, with a new relay identity
each time the relay runner restarts, which landing a change to the harness makes it do.

Aim: a record that keeps a runner registered through a relay, across a restart of the
relay runner, of the target and of the server.

## 2. What the code does today (read 2026-12-17 at `ab652be7`; file:line from that read)

- **The record** (`server/runnerdials.go`): `Candidates`, `Key`, `Label`; stored in
  `<data-dir>/runner-dials.json`, not the WAL and not a `.bgn` format, so an added optional
  JSON field is absent in old files. `runnerDialAdd` (`runner_dial_handler.go:44`) checks
  candidates against the **server's own** transport legs and refuses a candidate another
  record owns (exact text, `OwnerOfCandidate`, `runnerdials.go:168-180`).
- **The loop** (`runner_dialer.go`): each record has a loop; `attempt` resolves candidates
  on the server and dials them with an origin carrying the record's id, key, and the
  callbacks `OnRegistered`, `OnRefused`, `OnClosed`.
- **The one-shot relay** (`dial_runner_handler.go` `HandleWithVia`): resolves the relay by
  identity (`GetLiveByIdentity`), asks it to set up a relay to the target, then registers
  the target — with an origin it builds itself (`Link: Via`, no record id, **no
  `ExpectKey`, no callbacks**, `:375-380`).
- **Registration is origin-generic.** The Hello handler (`runner_handler.go:311-322`) copies
  whatever origin it is given, enforces `ExpectKey` and calls `OnRefused` / `OnRegistered`
  (`:352-364`, `:389-391`), and `onDialed` calls `OnClosed` after the connection ends
  (`server.go:1946-1951`). So key enforcement, the target's identity, refusal and close
  all work for a relayed connection **once the record's origin reaches that handler**; no
  new mechanism is needed, only the parameter and the wiring (§4).
- **A relayed entry's `ID` is the relay's address plus a slot, not the target's**
  (`dial_runner_handler.go:326-337`); the target's address survives only in
  `entry.ViaDialAddr`. Address-keyed rules therefore miss it: `adoptOrYield`
  (`runner_dialer.go:450`) and the address clause of `RecordsPointingAt` (`:219-227`,
  which `runner kick` uses). The identity clauses and the owner map work.
- **Only one relay setup can be in flight per relay**: a second request overwrites the
  first waiter (`server.go:2022-2046`), and every loop starts at once.
- **When the relay's connection drops**: on WebSocket the server closes every connection at
  that remote address at once (`transport/websocket.go:150-171`), the relayed entry goes with
  it and the loop's `OnClosed` fires; on UDP the objproto inactivity GC does it, about 60–70 s
  later, and a relay that only reconnects may keep forwarding so the relayed connection can
  survive. There is no dependency walk from a relay's removal to the entries through it.
- **Candidates for a relayed dial** are `transport:host:port-id` only: a named or URL
  address is refused `InvalidTarget` (`dial_runner_handler.go:202-222`); a host name is
  resolved on the **server**, not the relay. The server does not know the relay's outbound
  transport legs, so a target on a transport the relay lacks appears only as a 10 s timeout.
- A relay record id (`link=dial:<8 hex>`) names exactly the runner connected through it;
  a key does not name one runner (the `runner enroll` help: one key serves every slot of a
  user on a machine).

## 3. Goals, non-goals, anti-goals

Goals

- G1. `runner dial add --key K --via-record ID [--label L] <candidates>`: the record's loop
  reaches its candidates through the runner currently connected through record `ID`.
- G2. When that runner is not connected the loop waits and retries; when it connects (or
  reconnects with a new identity) the record's runner registers again without the operator.
- G3. The record's key is enforced for the relayed registration, as for a direct one.
- G4. `runner dial add/ls/rm` and the displays of a runner's link say it.

Non-goals: relay of more than two hops by policy (the code walks N; the check is policy);
names or URLs as via candidates; naming a relay by key, host name or a one-shot's runner id;
moving a live relayed connection to another relay; any change to a runner (target or relay).

Anti-goals: any change to what an existing record, `server dial-runner`, or an existing
relay does; a relayed registration that skips the record's key.

## 4. Design

1. **The record.** `RunnerDialRecord.ViaRecord uint32` (0 = none = dial directly); JSON
   `via_record`, omitted when 0.
2. **Add.** `RunnerDialAddRequest` gains the via record id. The server refuses, with new
   `RunnerDialStatus` values, an id that is not a record (`ViaRecordNotFound`) and a via
   record that itself has a via (`ViaRecordHasVia`, policy: two hops). A via record's
   candidates must be literal `ws`/`udp`/`vsock` addresses with a random id, `-*`
   (`ViaRecordInvalidCandidates` otherwise, with the reason in the CLI text: the id is the
   slot the target takes on the relay, which two records must not share) and are **not** checked against the server's legs, which
   are the wrong endpoint; the CLI says a transport the relay lacks shows up as a timeout.
   The duplicate-candidate rule keys on (via record, text): the same internal address behind
   two relays is allowed.
3. **`HandleWithVia` takes the origin.** A new entry point (the existing one calls it with a
   nil origin and behaves as today) accepts a caller's `DialOrigin` — `Link: DialRecord`,
   `RecordID`, `Candidate`, `ExpectKey`, the three callbacks — and sets its `Via`. It maps a
   non-Ok `DialRunnerStatus` to an error for `dialManagerConfig.Dial`. The dial manager's
   handler is built with `ResolveVia` and `ViaSendEstablishRelay` wired (today it has only
   the endpoint and `OnDialed`, which would answer `InvalidTarget`).
4. **The loop.** In `attempt`, a record with `ViaRecord != 0` takes the runner connected
   through that record (the manager already records `l.runner` per loop; resolve it with
   `GetLiveByIdentity`). None: the attempt fails with a state text "waiting for relay record
   <id>" and looks again after the INITIAL backoff (500 ms) each time: waiting for another
   record is not failing, so the wait does not double to 30 s. Present: it dials with
   the entry point of step 3. After a server restart the first attempts answer `ViaNotFound`
   until the relay has registered, which is this backoff.
5. **One setup at a time per relay.** The dial manager serialises relay setups through the
   same relay (a mutex per relay identity) so several via records do not supersede each other
   into `ViaRelayFailed`. No wire change.
6. **Adoption by the candidate's address.** A relayed entry's `ID` is the relay's address
   plus a slot, so `adoptOrYield` and `RecordsPointingAt` match by what kind of entry it is. A
   direct record matches only an entry with no `Via` (by `ID`, as before): the relay's own
   record must not take its guest for its own runner, which with a shared key it did (and
   yielded for good). A via record matches only an entry relayed through **the runner it last
   used as its relay**, by `entry.ViaDialAddr` (and the key): the same internal address
   behind another relay is another runner. A via record that has never seen its relay
   connect matches nothing. Without this a loop re-entering `attempt` — after a server
   restart, or when a one-shot connection to the same target already exists — dials again
   and displaces the live target, ending its tasks.
7. **Remove.** `runner dial rm <id>` is refused while records name `<id>` as their via,
   listing them. `runner unenroll` removes the records bound to the key as today **and, in
   cascade, the records that name any of them as their via**, and lists them: with the relay
   record gone they could never connect. (An orphan that waits for ever was considered and not
   taken.) **`runner kick` of a relay runner takes the dependents along too** (decided by the
   operator): it removes the records that would bring the runner back as before, and with them,
   in cascade, the records that reach their runners through those; they are all listed in
   `removed_dials`. The runners relayed through the kicked one end with its connection, so
   their live tasks count as the kick's own and need `--force` (D14). `rm` of one record stays
   refused while others depend on it: it removes one record and nothing else.
8. **Display.** `link=dial:<record>` stays what a record's runner reads. A relayed one
   also shows its via: the clients' rule that `link_via` is shown only when `Link == Via` is
   relaxed to "when set", and `Registry.SetLink` is made to rewrite `LinkVia` with the rest
   (today it does not, so a stopped record's row would keep a stale via). `runner dial ls`
   rows carry the via record id and, while waiting, say so. No new `Link` value, so no wire
   change for the runner rows.
9. **Authority.** `runner_admin`, as `runner dial add`.

Known limit, stated not fixed: on UDP a relay that reconnects without restarting can keep
forwarding, so a relayed connection can outlive the relay's registration; and an entry's
`Via` pointer is the relay's entry at registration time, so chain walks use the old one
after the relay reconnects (the one-shot has the same behaviour).

## 5. Surfaces (the surface-parity walk is part of the plan)

`cli/verb/table.go` (one row gives the CLI, the TUI command line and the WebUI command
input their grammar: a `--via-record` flag with its per-path meaning), the `runner dial add`
request and its wasm bridge, `runner dial ls` rows (`RunnerDialRow` is `.bgn`) and the link
text in `cli/list.go` and `cli/runner_dials.go`, `tui/detail.go`, the WebUI runner row,
`docs/operations.md`, and the skill text under `runner/agentskills/` with its two mirrors.
`RunnerDialAddRequest` and `RunnerDialRow` are client–server formats, not runner-decoded;
`scripts/wire-skew-check.sh` runs at landing. Runners are not touched.

## 6. Approaches

| | A. a via on the record (chosen) | B. relay named by key | C. re-issue on a timer |
|---|---|---|---|
| lasts across a relay restart | yes | yes if one runner holds the key | only while the timer runs and holds `runner_admin` |
| ambiguity | none: one record, one runner | a key serves several slots/machines | none |
| change | wire + server + three surfaces | the same plus a non-unique resolution | none; a secret on an unattended machine |

## 7. Testing

- Store: with and without `via_record`; an old file reads as 0.
- Handler: add with an unknown record, a record that has a via, a non-literal candidate;
  `rm` refused while depended on; `unenroll` cascade lists the dependents.
- Dialer, with fake relay hooks: waits while the relay record has no runner; registers
  through it when it appears; the record's key is enforced (a runner on another key through
  the relay is refused and the loop says so); the loop sees the relayed connection close and
  waits again; a new relay identity on the same relay record works; two via records through
  one relay both register (serialisation); with the via ignored the same test dials
  directly and fails (negative control).
- Adoption: a target already registered through the relay is adopted, not redialled, after
  a loop restart; its tasks are untouched.
- A direct record's existing tests pass unmodified.
- Live, with the dummy harness (a listening relay, a listening target, a dialing control),
  then once on the real fleet.

## 8. Left to the builder

Wire field names and numbering; the exact texts of the states and statuses; how the manager
reports "waiting"; the mutex's key.

## 9. Decisions

| # | Decision | Decided-by |
|---|---|---|
| 1 | A record may name another record as its relay (reverses D18) | operator, 2026-12-17 |
| 2 | Named by record id, not by key | operator, 2026-12-17, after the question of what a key identifies |
| 3 | (Reversed 2026-12-20, issue `via-record-depth`: no depth limit.) Two hops only (one number, `maxViaDepth`; widening it is tracked in an issue); the via record must be direct | author, policy; deferral by the operator. Reversal: the issue's decision |
| 4 | `rm` of a depended-on record is refused; `unenroll` and `kick` cascade to dependents | author for `rm`/`unenroll`; operator for `kick` ("take the dependents along") |
| 5 | Literal `transport:host:port-id` candidates only | author: names would resolve on the server, URLs are refused by the relay path |
| 6 | Relay setups are serialised per relay in the manager | author: a second request overwrites the first waiter |
| 7 | Display shows the via whenever set; no new `Link` value | author: avoids a wire change |
| 8 | `runner_admin` | author |

## 10. For the operator

D18 is reversed by this change, which the 2026-11-04 design put out of scope on purpose
(its text is quoted in §2's source). Everything else here follows from reading the code.
