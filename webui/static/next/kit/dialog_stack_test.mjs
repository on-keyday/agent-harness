// kit/dialog_stack.js: the browser's back closes the newest dialog first; a
// dialog closed by its own means takes its history entry with it; a route
// change closes them all (architecture spec §17, A24).
import { test } from "node:test";
import assert from "node:assert/strict";
import { createDialogStack } from "./dialog_stack.js";

// A session history: entries with states, a cursor, popstate fired
// asynchronously as browsers do.
function fakeHistory() {
  const entries = [{ state: null }];
  let at = 0;
  let onPop = null;
  const fire = () => setTimeout(() => onPop && onPop({ state: entries[at].state }), 0);
  const h = {
    get state() { return entries[at].state; },
    pushState(state) { entries.splice(at + 1); entries.push({ state }); at++; },
    back() { if (at > 0) { at--; fire(); } },
    navigate() { entries.splice(at + 1); entries.push({ state: null }); at++; fire(); }, // location.hash = …
    length: () => entries.length,
    at: () => at,
  };
  return { h, addEventListener: (t, fn) => { if (t === "popstate") onPop = fn; } };
}
const tick = () => new Promise((r) => setTimeout(r, 5));

test("back closes the newest dialog only, then the next", async () => {
  const { h, addEventListener } = fakeHistory();
  const s = createDialogStack({ history: h, addEventListener });
  const closed = [];
  s.opened(() => closed.push("A"));
  s.opened(() => closed.push("B"));
  assert.equal(s.depth(), 2);
  h.back(); await tick();
  assert.deepEqual(closed, ["B"]);
  h.back(); await tick();
  assert.deepEqual(closed, ["B", "A"]);
  assert.equal(s.depth(), 0);
});

test("closing by its own means (✕, Esc, an action) steps history back once and closes nothing else", async () => {
  const { h, addEventListener } = fakeHistory();
  const s = createDialogStack({ history: h, addEventListener });
  const closed = [];
  s.opened(() => closed.push("A"));
  const b = s.opened(() => closed.push("B"));
  s.closed(b);
  await tick();
  assert.deepEqual(closed, [], "B was closed by its owner, A stays");
  assert.equal(h.at(), 1, "the history entry B pushed is gone");
  assert.deepEqual(s.tokens().length, 1);
});

test("a route change (a new fragment, no token) closes every open dialog", async () => {
  const { h, addEventListener } = fakeHistory();
  const s = createDialogStack({ history: h, addEventListener });
  const closed = [];
  s.opened(() => closed.push("A"));
  s.opened(() => closed.push("B"));
  h.navigate(); await tick();
  assert.deepEqual(closed, ["B", "A"], "newest first");
});

test("a dialog closed out of order leaves the newer one to the next back", async () => {
  const { h, addEventListener } = fakeHistory();
  const s = createDialogStack({ history: h, addEventListener });
  const closed = [];
  const a = s.opened(() => closed.push("A"));
  s.opened(() => closed.push("B"));
  s.closed(a); // not the current entry: history is left alone
  assert.equal(h.at(), 2);
  h.back(); await tick();
  assert.deepEqual(closed, ["B"]);
});
