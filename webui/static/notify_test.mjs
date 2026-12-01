// The notifications feed's replay dedup and long-text rendering (notify
// long-text spec, L11) under `node --test`; `make js-test` runs this.
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const page = await loadPage(dir);
const ev = (epoch, seq) => ({ server_epoch: epoch, seq, text: "same" });

test("replay keeps missed: a reconnect's replay admits only what was not shown", () => {
  const t = page.notifySeenTracker();
  for (const s of [1, 2, 3]) assert.equal(t.admit(ev("1764700000000000001", s)), true);
  const admitted = [1, 2, 3, 4, 5].filter((s) => t.admit(ev("1764700000000000001", s)));
  assert.deepEqual(admitted, [4, 5]);
});

test("new epoch is shown: a restarted server's seq 1 is not below the old max", () => {
  const t = page.notifySeenTracker();
  t.admit(ev("1764700000000000001", 9));
  // One nanosecond apart: compared as strings, not rounded doubles.
  assert.equal(t.admit(ev("1764700000000000002", 1)), true);
});

test("identical texts both admitted: identity, not content", () => {
  const t = page.notifySeenTracker();
  assert.equal(t.admit(ev("7", 1)), true);
  assert.equal(t.admit(ev("7", 2)), true);
});

test("feed keeps line breaks: the body element preserves them", () => {
  const css = fs.readFileSync(path.join(dir, "style.css"), "utf8");
  const rule = css.match(/\.notify-body\s*\{[^}]*\}/);
  assert.ok(rule, ".notify-body rule missing");
  assert.match(rule[0], /white-space:\s*pre-wrap/);
});

test("identity label: the seq, with the epoch for a tooltip", () => {
  const id = page.notifyIdLabel({ server_epoch: "1764700000000000001", seq: 12 });
  assert.equal(id.text, "#12");
  assert.equal(id.title, "epoch 1764700000000000001, seq 12");
  assert.equal(page.notifyIdLabel({}), null);
});
