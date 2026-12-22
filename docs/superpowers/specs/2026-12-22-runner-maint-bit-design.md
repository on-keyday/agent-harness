# `runner_maint`: a bit for maintaining runners' machines, bounded by runner and operation — Design

Date: 2026-12-22

Status: IMPLEMENTED (2026-12-22). Answers issue c6ce5e1f, proposal [0].

## 1. Intent

`runner maint` and `runner update` were gated on `runner_enroll`, the bit that
decides which keys may register as runners. A task that should only update one
machine therefore had to be able to enroll any key, remove any key and kick any
runner. And because a runner on an unbound key is reached only by a global
scope, it had to hold all of that over every runner.

After this change an operator can say "this task may update these two machines"
and hand over nothing else:

```
caps set <task> --caps runner_maint,runner_view \
  --scope none --scope-for runner_maint=none \
  --grant-condition runner_maint=runners:gate-1:update,gate-2:update
```

### Is a new bit and a new condition the right size?

Three smaller changes were considered.

- **The bit alone.** It separates updating from enrolling, but every runner
  that serves the whole fleet is on an unbound key, so the bit would still
  need a global scope: every machine, every operation. That is the case the
  issue is about, so the bit alone does not answer it.
- **Binding the key to a task** (`runner enroll --bind`). It makes a scope
  reach the runner, but it also stops the runner from taking any other task.
- **Naming a runner in the scope.** A scope is a set of tasks on every surface
  and in every comparison; a second kind of member there touches all bits. A
  grant condition already bounds one bit by an object that is not a task.

## 2. Decisions

**operator** = the decision text of issue c6ce5e1f (2026-12-22). **this spec** =
chosen by the author while building; those rows are the ones to check.

| # | Decision | Decided by |
| --- | --- | --- |
| M1 | **New bit `runner_maint` (`0x100000000000`, the 45th).** It gates `runner maint` and `runner update`. `runner_enroll` does not imply it, and it does not imply `runner_enroll`. `runner kick` stays on `runner_enroll` | operator (the bit, no implication); this spec (kick stays) |
| M2 | **No migration.** A holder of `runner_enroll` loses both verbs until it is granted `runner_maint`. A grant stored as the previous `all` (`0xfffffffffff`) does not gain it, as with every bit added before. The operator's own connections hold every bit | operator |
| M3 | **New condition kind `runner_op_set`**, for `runner_maint` only: pairs of a runner and the operations it may be asked for. `runner_maint=runners:RUNNER:OP[,RUNNER:OP…]`. `*` as OP is every operation; `*` as RUNNER is any runner the bit's scope reaches. At most 8 runners of 8 operations | operator (bounded by runner and operation); this spec (the shape: host_port_set's, one condition per bit, pairs and not a product) |
| M4 | **The stored name of a runner is its public key.** A label or a key prefix (8–63 hex) is accepted when the grant is written, and the server replaces it with the key at that moment. No match, or more than one, is refused. A label and a prefix are looked up together: a label that reads like another key's prefix makes the text ambiguous instead of winning | operator (label or prefix); this spec (resolved once, at write) |
| M5 | **A key the condition names is reached whatever the scope**, bound or unbound. `*` names no runner and adds no reach: there the scope decides, as before | operator (unbound without global); this spec (a bound one too: naming a key and getting silence because of a binding elsewhere would be a grant that does nothing) |
| M6 | **A task may hand down a named key only if it could reach that key by itself**: its own `runner_maint` is global and admits the operation, or its own condition names the key with the operation. The same check runs on a cascade, on the delegation ceiling and on a condition written for a bit the child does not hold yet | this spec (§4) |
| M7 | **The gate does not depend on what the caller sees; the text does.** A restarting operation is refused without `--force` when any live task runs on the machine. The answer lists the tasks the caller sees and gives the number of the others | operator ("keep --force honest"); this spec (a count) |
| M8 | **The updater is looked for among all runners**, not those the caller reaches | this spec (§5) |
| M9 | An operation outside the condition answers **`outside_condition`** and lists what the condition admits there. A runner outside the reach answers `not_found`, as an unknown one | this spec |
| M10 | `runner_maint` is tier strong: it runs a command on a machine and may end every task there | this spec |

## 3. Why a key and not a label

- A label is text the enroller writes. Two keys may hold the same one, and a
  key can be removed and its label enrolled again on another key. A stored
  label would then move the grant to another machine without anyone re-granting.
- A hostname is worse: the runner itself reports it.
- The key is what the handshake proves, and a machine keeps it across restarts.
  The runner's id in `ls` changes with each process, so it cannot be stored.

A key does not have to be enrolled to be named in full. Such a grant reaches
nothing until a runner registers with it. A label or a prefix must match.

A task that writes a grant resolves names only among the keys it may name
(M6). A name outside them answers like one that does not exist, so the refusal
does not tell which labels are enrolled.

## 4. Attenuation

The other conditions only remove objects from what a scope reaches, so
"the child's condition is inside the parent's" was enough. This one also adds
reach (M5), and containment alone would let a task widen itself through a
child: a holder of `runner_maint` over its own subtree has no condition, an
absent condition contains every condition, and the child it creates could name
an unbound key the parent cannot reach.

Two conditions are therefore always compared together with the scope beside
each (`Scope.coversCond`, `meetRunnerOps` in `authority/runner_ops.go`):

| granter's `runner_maint` | may hand a child |
| --- | --- |
| global, no condition | any condition |
| global, `*:update` | `update` on any key or on `*` |
| narrower scope, no condition | `*:OP`, no named key |
| narrower scope, `*:update` | `*:update`, no named key |
| any scope, `K:update` | `K:update` only |

- A child that names no condition inherits its granter's, as with every kind.
- Adding the bit later without a scope (`caps set --caps`, a re-granting
  resume, `caps approve`) keeps the task's recorded scope, which was written
  without the bit and so without the condition. That grant is refused when the
  granter holds the bit under a condition the recorded scope does not carry.
  This holds for every kind of condition (`Granter.RefuseKeptScope`).
- A cascade (`caps set --cascade`) keeps a named key only where both sides
  reach it, and never turns a scoped entry into a named one. Runners and
  operations over the limits of M3 are dropped.
- Under a delegation ceiling (`--delegate-scope`) that is not global, a task
  hands down only the keys its own condition names. A ceiling bounds tasks and
  has no way to name a runner.
- A narrowing (which closes live connections) counts a named key that is no
  longer reached.

## 5. The request

`runnerMaint` (`server/runner_update_handler.go`):

1. The runners the caller reaches: every connected runner whose key the
   condition names, and, when the condition is absent or holds a `*` pair, every
   one whose binding the scope covers. The id prefix is matched among those.
2. The operation: admitted by the pair naming the key, or by the `*` pair when
   the scope covers the runner. Otherwise `outside_condition`. An empty name
   asks what is offered and gets the operations the condition admits.
3. The updater, among all connected runners (M8). The caller cannot choose it:
   it is whichever runner has the machine in its roots file, on a machine the
   caller usually does not reach. Looking among the reached ones would answer
   `no_updater` to every holder that is limited to the target. The updater's
   name, and advertised names that match no key, are shown only to a caller that
   holds `runner_view` or reaches every runner.
4. The live tasks: those of every runner on the key and of the runners relayed
   through them (M7).

The screens (TUI, WebUI) ask once and then send the request with force. Their
question is therefore built from the runner rows, which count every task whatever
the reader's task scope: the TUI lists their ids; the WebUI lists the ids its
task list holds and gives the number of the others. Both follow a relay chain
over any number of hops, as the server does.

`ls` is where a runner's id is read, and it needs `runner_view`. A task that is
to run the verb by itself is granted both bits.

## 6. Wire and disk

- `Capability.runner_maint`; `ConditionKind.runner_op_set` and its body;
  `MaintStatus.outside_condition`, `RunnerUpdateStatus.outside_condition`;
  `hidden_tasks` at the end of `RunnerMaintBody` and `RunnerUpdateBody`.
- No format a runner decodes changes. Only the server is restarted, and the
  clients are rebuilt. A client from before cannot read the answer body of the
  two verbs, nor a listing that holds a task with the new condition.
- Disk: `WALCondition.runners` (the schedule store uses the same form). A server
  from before reads kind 5 as an unknown condition, which reaches nothing. So
  after a rollback the grant is narrower, not wider.

## 7. Surfaces

| Surface | What it has |
| --- | --- |
| CLI flags | `--grant-condition runner_maint=runners:…` on every verb that has the flag |
| CLI / TUI / WebUI command line | the same parser |
| TUI authority picker | an override on `runner_maint` alone: a checklist of operations per connected runner, per operation; entries the list does not hold are kept |
| WebUI new page | the same checklist, in every authority block and in the approve dialog |
| WebUI old page | one text field with the items |
| `ls`, `whoami`, task details | the condition with each key cut to 16 hex, which the flag reads back; JSON the same text; the forms load whole keys |
| caps catalog, `caps audit` | the bit, its tier and scope, the condition's form |
| answers | `outside_condition`; the number of hidden tasks |

Checked live on a dummy harness with three runners (2026-12-23), every row
above: the verbs from inside a task holding the grant of §1 with scope none;
the TUI checklist and its operation list in a terminal; the re-grant dialog of
both WebUI pages and the scoped approval of a refused request, each applied and
read back from `ls --json`. The refusals and their controls are the
`runner-maint` group of `scripts/verify_authz`.

## 8. Not done

- No purpose preset in the WebUI for the bit.
- `runner kick` cannot be bounded by a condition.
- `server maint` has no condition by operation.
- The recorded ranks and ids stay kept on a caps-only grant (delegated-regrant
  spec R11, the operator's). A task whose `runner_maint` is narrower than its
  base scope can so give a child, in two steps, the bit over the wider base
  scope. That is true of every bit and older than this one.
