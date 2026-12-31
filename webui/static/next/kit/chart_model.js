// The geometry of kit's column + line chart (chart.js), with no DOM: where
// each column, the line's points, the y gridlines and the x labels go for a
// given pixel size. Pure, so node tests pin the layout (chart_model_test.mjs).
//
// One y axis for every series: the columns and the line must count the same
// unit (issues per bucket and issues open, in `issue stats`), never two scales.

// niceStep(max, ticks): the smallest of 1, 2, 5 × 10^k whose `ticks` steps
// reach max; at least 1 (the counts are whole numbers).
export function niceStep(max, ticks = 4) {
  const raw = Math.max(1, max) / Math.max(1, ticks);
  const p = Math.pow(10, Math.floor(Math.log10(raw)));
  for (const m of [1, 2, 5, 10]) if (m * p >= raw) return Math.max(1, m * p);
  return Math.max(1, 10 * p);
}

// barPath: a column standing on its baseline with its data end rounded
// (radius r, at most half the width and the height).
export function barPath(x, y, w, h, r = 2) {
  if (h <= 0 || w <= 0) return "";
  const k = Math.min(r, w / 2, h);
  const b = y + h;
  return `M${x},${b}V${y + k}Q${x},${y} ${x + k},${y}H${x + w - k}Q${x + w},${y} ${x + w},${y + k}V${b}Z`;
}

// tickIndexes(n, plotW, labelPx): which of n bands get an x label, so labels
// labelPx wide never overlap: every step-th from the first.
export function tickIndexes(n, plotW, labelPx) {
  if (n <= 0) return [];
  const fit = Math.max(1, Math.floor(plotW / Math.max(1, labelPx)));
  const step = Math.ceil(n / fit);
  const out = [];
  for (let i = 0; i < n; i += step) out.push(i);
  return out;
}

const BAR_MAX = 24;
const UNIT_PX = 10; // a % or a kanji after a y tick is wider than a digit
const CHAR_PX = 6.2; // the 10px label font's average glyph width

// chartGeometry({ width, height, columns, line, labelChars }):
//   columns: arrays of values, one per column series, each n long (drawn side
//            by side in each band, a 2px gap between them when the band allows);
//   line:    n values drawn as one 2px line through the band centres, or null;
//   labelChars: the widest x label's length in characters;
//   yTop:    the axis's top when it is fixed (100 for a percentage), 0 = from
//            the values;
//   unitChars: how many characters follow each y tick's number.
// A column is at most BAR_MAX px wide; what is left of its band is space.
// Returns { plot, yMax, yTicks: [{y, value}], bands: [{x, w, cx}],
//           bars: [[{x, y, w, h, value}]] per series, points: [{x, y, value}],
//           linePath, xTicks: [index] }.
export function chartGeometry({ width, height, columns = [], line = null, labelChars = 5, yTop = 0, unitChars = 0 }) {
  const n = Math.max(0, ...columns.map((c) => c.length), line ? line.length : 0);
  const all = [...columns.flat(), ...(line || [])];
  const top = yTop || Math.max(0, ...all);
  const step = niceStep(top, 4);
  const yMax = Math.max(step, Math.ceil(top / step) * step);
  const left = 8 + Math.ceil(String(yMax).length * CHAR_PX + unitChars * UNIT_PX);
  const plot = { x: left, y: 8, w: Math.max(1, width - left - 6), h: Math.max(1, height - 8 - 20) };
  const yOf = (v) => plot.y + plot.h - (v / yMax) * plot.h;
  const yTicks = [];
  for (let v = 0; v <= yMax; v += step) yTicks.push({ y: yOf(v), value: v });

  const band = n ? plot.w / n : plot.w;
  const k = Math.max(1, columns.length);
  const gap = band >= 8 ? 2 : 0;
  const side = Math.max(band >= 4 ? 1 : 0, band * 0.15);
  const barW = Math.min(BAR_MAX, Math.max(1, (band - 2 * side - gap * (k - 1)) / k));
  const inset = (band - k * barW - gap * (k - 1)) / 2;
  const bands = [];
  for (let i = 0; i < n; i++) bands.push({ x: plot.x + i * band, w: band, cx: plot.x + (i + 0.5) * band });
  const bars = columns.map((vals, s) => vals.map((v, i) => {
    const h = Math.max(0, plot.y + plot.h - yOf(v));
    return { x: plot.x + i * band + inset + s * (barW + gap), y: plot.y + plot.h - h, w: barW, h, value: v };
  }));
  const points = (line || []).map((v, i) => ({ x: bands[i].cx, y: yOf(v), value: v }));
  const linePath = points.map((p, i) => `${i ? "L" : "M"}${p.x},${p.y}`).join("");
  const xTicks = tickIndexes(n, plot.w, labelChars * CHAR_PX + 8);
  return { plot, yMax, yTicks, bands, bars, points, linePath, xTicks };
}
