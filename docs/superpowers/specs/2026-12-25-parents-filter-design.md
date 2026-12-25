# Parents filter: the root tasks that have children

Date: 2026-12-25. Status: implemented with this document.

## Problem

A listing mixes the sessions that supervise workers with tasks nobody spawned
and that spawned nothing. In the tree view each of those is a tree of one, and
the hierarchies are hard to find among them.

## What it does

A filter, off by default, on every task listing. A **parent** is a task drawn at
a root of the creator tree that has at least one descendant.

- A flat listing shows the parents' rows alone, with how many tasks are below.
- A tree shows the parents and everything below them, so only the trees of one
  disappear (operator, 2026-12-25, over showing the parents alone there too).

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | One judgement, `cli.ParentRoots`, read by the three UIs | the page and the TUI must not restate who is a parent |
| D2 | A root whose creator is pruned or out of sight (`†`) counts | leaving it out would hide its whole subtree |
| D3 | "Has a descendant" is `TaskInfo.descendants`, the server's count over every record | a parent whose children are all among the finished tasks the listing left out is still a parent; counting listed rows would drop it. A listed child also counts, for a row older than its child |
| D4 | It is ANDed with the status chip and the search in the WebUI | same as the filters beside it. A finished parent of a running child is therefore not under Active |
| D5 | Reach mode and a what-if draw the whole tree; showing one task in the tree, and marking a capability's holders from the audit, turn the filter off | they are about tasks the filter may hide |
| D6 | The TUI's pickers keep offering every task | they choose among tasks, not among the rows shown |
| D7 | `ls --parents` is refused with `--filtered` (WebUI) | `--filtered` prints the rows the page shows, whose own filter already applies |

## Surfaces

| Surface | Form |
|---|---|
| CLI | `ls --parents`, alone or with `--tree`, `--json`, `--order`, `--finished` |
| TUI | `^`, in both the flat and the tree (`T`) order; a first row says it is on; `+n` before About when flat |
| WebUI, both pages | 親のみ beside the status chips, for the list and the tree; `ls --parents` on the command line |

No wire change.
