// The task picker's model (kit/task_pick.js): which tasks a search and a
// state chip leave on screen, and which picked ids the listing no longer has.
// No DOM, no Preact: node --test drives it.
import { isTerminal, searchTerms, termsHit } from "./task_row_model.js";

// The state chips. "active" is every task that has not ended (Queued and Held
// included), the task tab's 「Active」; "finished" is its 「Finished」.
export const PICK_CHIPS = ["all", "active", "finished"];
export const PICK_CHIP_LABEL = { all: "All", active: "Active", finished: "Finished" };

const chipHit = (t, chip) => chip === "active" ? !isTerminal(t) : chip === "finished" ? isTerminal(t) : true;

// pickModel answers what the picker draws.
//   tasks   — the listing, in the order to draw it
//   value   — the picked ids
//   text    — the search box (whitespace-separated terms, all must hit; an id
//             matches by any part of it, its prefix included)
//   chip    — one of PICK_CHIPS
//   exclude — an id never offered (the task the dialog is about)
//   filter  — optional predicate: the tasks this place offers at all
// A picked task is listed whatever the search and the chip say, so a pick
// never hides behind them. A picked id the listing does not have is answered
// in unknown (sorted): dropping it silently would narrow what is applied
// (main.js:6294-6328).
export function pickModel({ tasks, value, text = "", chip = "all", exclude = "", filter = null }) {
  const picked = new Set(value || []);
  const terms = searchTerms(text);
  const listed = (tasks || []).filter((t) => t.id !== exclude);
  const offered = filter ? listed.filter(filter) : listed;
  const rows = listed.filter((t) => picked.has(t.id)
    || ((!filter || filter(t)) && chipHit(t, chip) && termsHit(t, terms)));
  const known = new Set(listed.map((t) => t.id));
  const unknown = [...picked].filter((id) => id !== exclude && !known.has(id)).sort();
  const finished = offered.filter(isTerminal).length;
  return {
    rows,
    unknown,
    counts: { all: offered.length, active: offered.length - finished, finished },
    narrowed: terms.length > 0 || chip !== "all",
    // The ids 「表示中をすべて選ぶ」 adds: what is on screen.
    shownIds: rows.map((t) => t.id),
  };
}

// togglePick: the picked ids after one row's control changes. radio replaces
// the pick; check adds or removes one id and keeps the order picked.
export function togglePick(value, id, on, mode) {
  if (mode === "radio") return on ? [id] : [];
  const rest = (value || []).filter((x) => x !== id);
  return on ? [...rest, id] : rest;
}

// addPicks: value plus ids, each once, in that order.
export function addPicks(value, ids) {
  const out = [...(value || [])];
  const seen = new Set(out);
  for (const id of ids || []) if (!seen.has(id)) { seen.add(id); out.push(id); }
  return out;
}
