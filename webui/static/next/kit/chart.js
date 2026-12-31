// ColumnLineChart: columns side by side per band plus one line, hand-drawn as
// SVG from chart_model.js's geometry (no chart library). One y axis: every
// series counts the same unit. The legend names each series beside its swatch
// (never colour alone), the band under the pointer (or the last tap) is
// highlighted and described in the caption under the plot — the hover layer,
// which a touch screen reaches by tapping a band — and every value is also in
// the caller's table view.
//
// One series has no legend: the heading over the chart names it.
//
// Props: columns [{name, values, slot}], line {name, values, slot} | null,
// labels [string] (one per band), tickLabel(i, prevI) → string (default
// labels[i]), describe(i) → string, height (px), ariaLabel, yTop (a fixed axis
// top, e.g. 100), unit (written after each y tick). slot is the
// categorical colour slot 1–3 (tokens.css --chart-N), fixed per series.
import { useEffect, useRef, useState } from "preact/hooks";
import { html } from "./html.js";
import { chartGeometry, barPath } from "./chart_model.js";

function useWidth(ref) {
  const [w, setW] = useState(0);
  useEffect(() => {
    const el = ref.current;
    if (!el) return undefined;
    const on = () => setW(Math.floor(el.getBoundingClientRect().width));
    on();
    if (typeof ResizeObserver === "undefined") return undefined;
    const ro = new ResizeObserver(on);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return w;
}

export function ColumnLineChart({ columns = [], line = null, labels = [], tickLabel, describe, height = 200, ariaLabel = "", yTop = 0, unit = "" }) {
  const box = useRef(null);
  const width = useWidth(box);
  const [hover, setHover] = useState(-1);
  const n = labels.length;
  const shown = hover >= 0 && hover < n ? hover : n - 1;
  const g = width ? chartGeometry({ width, height, columns: columns.map((c) => c.values), line: line ? line.values : null, yTop, unitChars: unit.length,
    labelChars: Math.max(1, ...labels.map((l, i) => (tickLabel ? tickLabel(i, i - 1) : l).length)) }) : null;
  const label = (i, prev) => (tickLabel ? tickLabel(i, prev) : labels[i]);
  const legend = [...columns, ...(line ? [line] : [])];
  return html`<div class="kit-chart" ref=${box}>
    ${legend.length > 1 ? html`<div class="kit-chart-legend">${legend.map((s) => html`<span key=${s.name} class="kit-chart-key">
      <span class=${`kit-chart-swatch kit-chart-s${s.slot}${s === line ? " kit-chart-swatch-line" : ""}`}></span>${s.name}</span>`)}</div>` : null}
    ${g ? html`<svg class="kit-chart-svg" width=${width} height=${height} role="img" aria-label=${ariaLabel}
        onPointerLeave=${() => setHover(-1)}>
      ${g.yTicks.map((t) => html`<g key=${`y${t.value}`}>
        <line class="kit-chart-grid" x1=${g.plot.x} x2=${g.plot.x + g.plot.w} y1=${t.y} y2=${t.y} />
        <text class="kit-chart-tick" x=${g.plot.x - 4} y=${t.y + 3} text-anchor="end">${t.value}${unit}</text></g>`)}
      ${shown >= 0 && g.bands[shown] ? html`<rect class="kit-chart-hover" x=${g.bands[shown].x} y=${g.plot.y}
        width=${g.bands[shown].w} height=${g.plot.h} />` : null}
      ${g.bars.map((bs, s) => bs.map((b, i) => b.h > 0 ? html`<path key=${`b${s}-${i}`}
        class=${`kit-chart-bar kit-chart-s${columns[s].slot}`} d=${barPathOf(b)} />` : null))}
      ${line && g.points.length ? html`<path class=${`kit-chart-line kit-chart-s${line.slot}`} d=${g.linePath} />` : null}
      ${line && g.bands.length && g.bands[0].w >= 10 ? g.points.map((p, i) => html`<circle key=${`p${i}`}
        class=${`kit-chart-dot kit-chart-s${line.slot}`} cx=${p.x} cy=${p.y} r="3" />`) : null}
      ${g.xTicks.map((i, k) => html`<text key=${`x${i}`} class="kit-chart-tick" x=${g.bands[i].cx}
        y=${g.plot.y + g.plot.h + 14} text-anchor="middle">${label(i, k ? g.xTicks[k - 1] : -1)}</text>`)}
      ${g.bands.map((b, i) => html`<rect key=${`h${i}`} class="kit-chart-hit" x=${b.x} y="0" width=${b.w} height=${height}
        onPointerEnter=${() => setHover(i)} onClick=${() => setHover(i)}><title>${describe ? describe(i) : labels[i]}</title></rect>`)}
    </svg>` : html`<div style=${`height:${height}px`}></div>`}
    ${describe && shown >= 0 ? html`<p class="kit-chart-caption" aria-live="polite">${describe(shown)}</p>` : null}
  </div>`;
}

const barPathOf = (b) => barPath(b.x, b.y, b.w, b.h);
