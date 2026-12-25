// kit/dialog_stack.js: the browser's back closes the newest dialog first; a
// dialog closed by its own means takes its history entry with it; a route
// change closes them all (architecture spec §17, A24).
import { test } from "node:test";
import assert from "node:assert/strict";
import { createDialogStack } from "./dialog_stack.js";

// A session history: entries with states, a cursor, popstate fired
// asynchronously as browsers do. back() moves the cursor asynchronously too:
// what is pushed between the call and the landing is what it steps off.
function fakeHistory() {
  const entries = [{ state: null }];
  let at = 0;
  let onPop = null;
  const fire = () => setTimeout(() => onPop && onPop({ state: entries[at].state }), 0);
  const h = {
    get state() { return entries[at].state; },
    pushState(state) { entries.splice(at + 1); entries.push({ state }); at++; },
    back() { setTimeout(() => { if (at > 0) { at--; onPop && onPop({ state: entries[at].state }); } }, 0); },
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

test("a dialog opened as another closes stays open, and one back closes it", async () => {
  const { h, addEventListener } = fakeHistory();
  const s = createDialogStack({ history: h, addEventListener });
  const closed = [];
  const menu = s.opened(() => closed.push("menu"));
  s.closed(menu);
  s.opened(() => closed.push("editor")); // before the menu's step back lands
  await tick();
  assert.deepEqual(closed, [], "the menu's own step back does not close the editor");
  assert.equal(s.depth(), 1);
  assert.equal(h.at(), 1, "one entry: the editor's");
  h.back(); await tick();
  assert.deepEqual(closed, ["editor"]);
  assert.equal(h.at(), 0);
});

test("a dialog opened and closed before the step back lands leaves no entry", async () => {
  const { h, addEventListener } = fakeHistory();
  const s = createDialogStack({ history: h, addEventListener });
  const closed = [];
  s.opened(() => closed.push("under"));
  s.closed(s.opened(() => closed.push("menu")));
  s.closed(s.opened(() => closed.push("brief")));
  await tick();
  assert.deepEqual(closed, []);
  assert.equal(s.depth(), 1);
  assert.equal(h.at(), 1, "only the dialog underneath has an entry");
});
