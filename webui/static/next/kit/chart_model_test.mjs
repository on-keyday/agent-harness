// node --test webui/static/next/kit/chart_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { niceStep, barPath, tickIndexes, chartGeometry } from "./chart_model.js";

test("niceStep: 1, 2, 5 × 10^k, never below 1", () => {
  assert.equal(niceStep(0), 1);
  assert.equal(niceStep(3), 1);
  assert.equal(niceStep(7), 2);
  assert.equal(niceStep(19), 5);
  assert.equal(niceStep(30), 10);
  assert.equal(niceStep(180), 50);
});

test("one y axis: columns and the line share yMax, columns stand on the baseline, zero draws nothing", () => {
  const g = chartGeometry({ width: 360, height: 220, columns: [[0, 19, 4], [0, 9, 1]], line: [3, 20, 12] });
  assert.equal(g.yMax, 20);
  const base = g.plot.y + g.plot.h;
  assert.equal(g.bars[0][0].h, 0);
  assert.equal(barPath(g.bars[0][0].x, g.bars[0][0].y, g.bars[0][0].w, g.bars[0][0].h), "");
  for (const s of g.bars) for (const b of s) assert.ok(Math.abs(b.y + b.h - base) < 1e-9, "every column ends on the baseline");
  assert.ok(Math.abs(g.points[1].y - g.plot.y) < 1e-9, "the line's 20 is the top of the axis");
  const tall = g.bars[0][1], short = g.bars[1][1];
  assert.ok(Math.abs(tall.h / short.h - 19 / 9) < 1e-9, "heights are proportional on the shared scale");
  assert.deepEqual(g.yTicks.map((t) => t.value), [0, 5, 10, 15, 20]);
});

test("bands: n equal bands across the plot, columns side by side with a gap inside each, the line at the centres", () => {
  const g = chartGeometry({ width: 400, height: 200, columns: [[1, 1, 1, 1], [1, 1, 1, 1]], line: [1, 1, 1, 1] });
  assert.equal(g.bands.length, 4);
  assert.ok(Math.abs(g.bands[3].x + g.bands[3].w - (g.plot.x + g.plot.w)) < 1e-9);
  const [a, b] = [g.bars[0][2], g.bars[1][2]];
  assert.ok(Math.abs(b.x - (a.x + a.w) - 2) < 1e-9, "a 2px gap between the two columns");
  assert.ok(a.x >= g.bands[2].x && b.x + b.w <= g.bands[2].x + g.bands[2].w, "both inside their band");
  assert.equal(g.points[2].x, g.bands[2].cx);
  assert.match(g.linePath, /^M[\d.]+,[\d.]+(L[\d.]+,[\d.]+){3}$/);
});

test("x labels thin out so they never overlap: a phone shows fewer than a wide screen", () => {
  const narrow = chartGeometry({ width: 360, height: 200, columns: [new Array(24).fill(0)], labelChars: 5 });
  const wide = chartGeometry({ width: 1200, height: 200, columns: [new Array(24).fill(0)], labelChars: 5 });
  assert.ok(narrow.xTicks.length < wide.xTicks.length);
  assert.equal(narrow.xTicks[0], 0);
  const gapPx = (g) => (g.xTicks[1] - g.xTicks[0]) * g.bands[0].w;
  assert.ok(gapPx(narrow) >= 5 * 6.2 + 8, "neighbouring labels are at least a label apart");
  assert.deepEqual(tickIndexes(0, 300, 40), []);
  assert.deepEqual(tickIndexes(3, 300, 40), [0, 1, 2]);
});

test("nothing to draw: no bands, an axis of 0..1, no path", () => {
  const g = chartGeometry({ width: 300, height: 200, columns: [[], []], line: [] });
  assert.deepEqual([g.bands.length, g.yMax, g.linePath, g.xTicks.length], [0, 1, "", 0]);
});

test("a fixed axis top: a percentage is drawn against 100 whatever its largest value", () => {
  const g = chartGeometry({ width: 300, height: 200, line: [0, 40], yTop: 100 });
  assert.equal(g.yMax, 100);
  const pct = chartGeometry({ width: 300, height: 200, line: [0, 40], yTop: 100, unitChars: 1 });
  assert.ok(pct.plot.x >= g.plot.x + 8, "room for the unit after the widest tick");
  assert.ok(Math.abs(g.points[1].y - (g.plot.y + g.plot.h * 0.6)) < 1e-9);
});

test("a wide band's column stays 24px and stands in its middle", () => {
  const g = chartGeometry({ width: 1200, height: 200, columns: [[3, 1]] });
  const b = g.bars[0][1];
  assert.equal(b.w, 24);
  assert.ok(Math.abs(b.x + b.w / 2 - g.bands[1].cx) < 1e-9);
});
