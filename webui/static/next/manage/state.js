// The manage unit's shared state, and the one way its results are reported.
//
// spawnDefaults is the 新規作成 権限 panel AND the default authority of every
// session start (the command line's `session new` included, through
// ctx.sessionReq) and of an issue decision (architecture spec §4.3; manage
// §5.2's first row). compose holds the Repo / Host / Agent / args selects,
// which the command line reads too (ctx.composeRepo …).
import { defineSlice } from "../kernel/store.js";
import { echo } from "../kernel/command.js";
import { pushNotice } from "../kit/notice.js";
import { harness } from "./bridge.js";
import { newAuthority, authorityFlags, applyParsedDefaults } from "./caps_model.js";

export const spawnDefaults = defineSlice("manage", "spawnDefaults", newAuthority());
export const compose = defineSlice("manage", "compose", { repo: "", host: "", agent: "", args: "" });

// The grantable capabilities ([{name, bit}]). capList is synchronous and needs
// no connection; read once the bridge is ready.
let defs = [];
export function loadCapDefs() {
  defs = harness.capList() || [];
  return defs;
}
export function capDefs() { return defs; }

export const scopeSpec = (a) => harness.scopeSpec(a);

export function setSpawnDefaults(a) { spawnDefaults.set(a); }

// spawnFlags: the panel as sessionRequest's `panel` and the decision's
// authority (flag spellings plus the two masks).
export function spawnFlags() {
  return authorityFlags(defs, spawnDefaults.get(), scopeSpec);
}

// applyCapsSetDefaults: `caps set-defaults` from the command line drives the
// same state the panel's controls draw from (one value, two doors).
export function applyCapsSetDefaults(parsed) {
  spawnDefaults.set(applyParsedDefaults(spawnDefaults.get(), parsed));
}

// report: a result line. It goes to the command output (the history every
// button's result lands in, IA N8) and, briefly, to a notice — the output is
// another screen, so on a phone the notice is what the operator sees.
export function report(text, level = "info") {
  const t = String(text || "").trimEnd();
  if (!t) return;
  echo(t);
  const first = t.split("\n")[0];
  pushNotice({ level, text: first.length > 200 ? first.slice(0, 200) + "…" : first });
}

// errorText: a thrown value's message.
export function errorText(e) {
  return String((e && e.message) || e);
}
