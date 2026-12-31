// node --test webui/static/next/manage/issue_flow_model_test.mjs
// The figures are Go's; webui/static/issue_stats_test.mjs drives them through
// the real wasm. This pins the wording: unknown is never a number.
import { test } from "node:test";
import assert from "node:assert/strict";
import { closingView, duration, kindRows, kindTokens, landingKnown, newPerCloseBars, openView, paceTiles, percent, shareParts, timeRows, toggleKind } from "./issue_flow_model.js";

const span = (p50 = null, p85 = null, n = 0) => ({ p50_seconds: p50, p85_seconds: p85, n });
const reasons = { task_succeeded: 0, task_failed: 0, task_cancelled: 0, dropped: 0, unfinished: 0 };
const EMPTY = {
  pace: { days: 3, filed_per_day: 0, closed_per_day: 0, net_per_day: 0, trend: "level", days_to_empty: null, new_per_close: null },
  decision_wait: { ...span(), decided: 0, waiting: 0, closed_undecided: 0, unknown: 0, decided_only: span() },
  run: { ...span(), running: 0, unknown: 0 },
  share: { n: 0, unknown: 0, undecided: null, run: null, other: null },
  closing: { n: 0, closed: 0, days: [] },
  open_age: { n: 0, p50_seconds: null, bins: [{ from_days: 0, to_days: 1, count: 0 }, { from_days: 1, to_days: 3, count: 0 }, { from_days: 30, to_days: 0, count: 0 }], oldest: [] },
  reopened: { count: 0, of: 0, unknown: 0, rate: null },
  landing_wait: { ...span(), of: 0, known: 0, during_run: 0, unknown: 0 },
  close_reasons: reasons, kinds: [],
};

test("a value the record does not give reads 不明; a measured 0 reads 0", () => {
  assert.equal(duration(null), "不明");
  assert.equal(duration(0), "0 秒");
  assert.deepEqual([duration(90), duration(5400), duration(3 * 86400)], ["2 分", "1.5 時間", "3.0 日"]);
  assert.equal(percent(null), "不明");
  assert.deepEqual([percent(0), percent(0.035), percent(0.56), percent(1)], ["0%", "3.5%", "56%", "100%"]);
  const tiles = Object.fromEntries(paceTiles(EMPTY).map((t) => [t.key, t]));
  assert.equal(tiles.filed.value, "0.0 件/日");
  assert.equal(tiles.newper.value, "不明");
  assert.equal(tiles.reopened.value, "不明");
  assert.equal(tiles.landing.value, "不明");
  assert.equal(tiles.landing.note, "0 件中 0 件が判明 · 中央値は n=0");
  assert.deepEqual(shareParts(EMPTY), []);
  assert.match(closingView(EMPTY).summary, /7 日は不明/);
  assert.ok(timeRows(EMPTY).every((r) => r.p50 === "不明" && r.n === 0));
  assert.equal(openView(EMPTY).summary, "残っている issue はありません");
});

test("days until empty are named only while more close than are filed", () => {
  const net = (pace) => paceTiles({ ...EMPTY, pace: { ...EMPTY.pace, ...pace } }).find((t) => t.key === "net");
  assert.deepEqual([net({ trend: "growing", net_per_day: 3.3 }).value, net({ trend: "growing", net_per_day: 3.3 }).note], ["増加中", "差 +3.3 件/日"]);
  assert.match(net({ trend: "emptying", net_per_day: -2, days_to_empty: 11.2 }).note, /約 12 日で空/);
});

test("a landing wait always says how many of how many are known", () => {
  const l = { ...span(7200, 7200, 2), of: 40, known: 3, during_run: 1, unknown: 37 };
  assert.equal(landingKnown(l), "40 件中 3 件が判明");
  const f = { ...EMPTY, landing_wait: l };
  const tile = (x) => paceTiles({ ...EMPTY, landing_wait: x }).find((t) => t.key === "landing");
  assert.equal(tile(l).note, "40 件中 3 件が判明 · うち run 中 1 · 中央値は n=2");
  // All of them landed inside the run: known, with no wait to give.
  assert.equal(tile({ ...span(), of: 3, known: 3, during_run: 3, unknown: 0 }).value, "run 中");
  assert.equal(timeRows(f).find((r) => r.key === "landing").note, "40 件中 3 件が判明 · run 中に着地 1");
});

test("the curve is one point a day in percent, and says nothing past its last day", () => {
  const days = [0, 0.39, 0.45].map((closed, day) => ({ day, closed, at_risk: 9 - day }));
  const v = closingView({ ...EMPTY, closing: { n: 9, closed: 4, days } });
  assert.deepEqual(v.values, [0, 39, 45]);
  assert.equal(v.summary, "1 日で 39% · 7 日は不明 · 21 日は不明(n=9、うち解決 4)");
  assert.match(v.describe(2), /45%.*7 件/);
  assert.equal(v.describe(9), "");
  assert.equal(v.rows.length, 3);
});

test("kinds: a row each with counts, bars longest first, the filter as flags", () => {
  const kind = (k, filed, per) => ({ kind: k, issues: 4, open: 1, filed, closed: 1, new_per_close: per, closing: { n: 4, closed: 3, days: [] },
    decision_wait: { ...span(3600, null, 4) }, run: span(60, 60, 2), reopened: { count: 1, of: 3 }, close_reasons: { ...reasons, dropped: 1, task_failed: 2 } });
  const f = { ...EMPTY, kinds: [kind("bug:", 1, 0.5), kind("idea:", 4, 2), kind("-", 0, 0)] };
  assert.deepEqual(kindRows(f).map((r) => [r.name, r.week, r.reopened, r.dropped, r.other]), [["bug:", "不明", "1/3", 1, 2], ["idea:", "不明", "1/3", 1, 2], ["種類なし", "不明", "1/3", 1, 2]]);
  const lost = { ...kind("bug:", 1, 1), reopened: { count: 0, of: 0, unknown: 5 } };
  assert.equal(kindRows({ ...EMPTY, kinds: [lost] })[0].reopened, "不明");
  assert.deepEqual(newPerCloseBars(f).map((b) => [b.name, b.value, b.width]), [["idea:", "2.00", 1], ["bug:", "0.50", 0.25]]);
  assert.deepEqual(toggleKind(["bug:"], "-"), ["bug:", "-"]);
  assert.deepEqual(toggleKind(["bug:", "-"], "bug:"), ["-"]);
  assert.deepEqual(kindTokens(["bug:", "-"]), ["--exclude-key-prefix", "bug:", "--exclude-key-prefix", "-"]);
});
