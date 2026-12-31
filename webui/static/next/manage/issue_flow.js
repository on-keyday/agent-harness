// The figures of the 統計 view under its bucket chart (issue-tracker spec,
// amendment of 2026-12-31): headline tiles, the share closed by age, where the
// time goes, the age of the open issues, and all of it by kind. The numbers
// are Go's (stats.figures); issue_flow_model.js words them.
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { ColumnLineChart } from "../kit/chart.js";
import { invoke } from "../kernel/intents.js";
import { closingView, kindName, kindRows, newPerCloseBars, openView, paceTiles, shareParts, percent, timeRows, toggleKind } from "./issue_flow_model.js";

// KindFilter: one switch per kind, in the filter row above everything it
// scopes. All on = no filter.
export function KindFilter({ kinds, off, onChange }) {
  // With one switched off it stays, or a kind that vanished could not be undone.
  if (kinds.length < 2 && !off.length) return null;
  return html`<div class="manage-stats-kinds" role="group" aria-label="種類で絞る (--exclude-key-prefix)">
    <span class="manage-stats-kinds-label">種類</span>
    <${Button} size="sm" onClick=${() => onChange(off.length ? [] : kinds)}>${off.length ? "すべて入れる" : "すべて外す"}<//>
    ${kinds.map((k) => html`<${Button} key=${k} size="sm" pressed=${!off.includes(k)} onClick=${() => onChange(toggleKind(off, k))}>${kindName(k)}<//>`)}
  </div>`;
}

export function PaceTiles({ figures }) {
  return html`<div class="manage-stats-tiles">${paceTiles(figures).map((t) => html`<div key=${t.key} class="manage-stats-tile">
    <div class="manage-stats-tile-label">${t.label}</div>
    <div class="manage-stats-tile-value">${t.value}</div>
    <div class="manage-stats-tile-note">${t.note}</div></div>`)}</div>`;
}

function Closing({ figures }) {
  const v = closingView(figures);
  return html`<section class="manage-stats-part"><h3>起票から何日で閉じるか</h3>
    <p class="manage-stats-summary">${v.summary}</p>
    <${ColumnLineChart} line=${{ name: "解決した割合", values: v.values, slot: 1 }} labels=${v.labels} height=${180} yTop=${100} unit="%"
      describe=${v.describe} ariaLabel=${`起票からの日数ごとの、解決した割合: ${v.summary}`} />
    <p class="manage-note">まだ開いている issue を「今のところ閉じていない」として数えた推定(Kaplan-Meier)。右へ行くほど根拠の件数が減る。</p>
    <details class="manage-stats-table"><summary>表で見る</summary><div class="manage-stats-scroll"><table class="manage-stats-grid">
      <thead><tr><th>日数</th><th>解決した割合</th><th>見えている件数</th></tr></thead>
      <tbody>${v.rows.map((r) => html`<tr key=${r.key}><td>${r.day}</td><td>${r.closed}</td><td>${r.atRisk}</td></tr>`)}</tbody></table></div></details>
  </section>`;
}

function Time({ figures }) {
  const parts = shareParts(figures), s = figures.share;
  const words = parts.map((p) => `${p.name} ${percent(p.share)}`).join(" · ");
  return html`<section class="manage-stats-part"><h3>時間の内訳</h3>
    ${parts.length ? html`<p class="manage-stats-summary">起票から解決まで: ${words}(n=${s.n}${s.unknown ? `、不明 ${s.unknown}` : ""})</p>
      <div class="manage-stats-share" role="img" aria-label=${`起票から解決までの時間の内訳: ${words}`}>
        ${parts.filter((p) => p.share > 0).map((p) => html`<span key=${p.key} class=${`manage-stats-share-part kit-chart-swatch kit-chart-s${p.slot}`}
          style=${`flex-grow:${p.share}`} title=${`${p.name} ${percent(p.share)}`}></span>`)}</div>
      <div class="kit-chart-legend">${parts.map((p) => html`<span key=${p.key} class="kit-chart-key"><span class=${`kit-chart-swatch kit-chart-s${p.slot}`}></span>${p.name}</span>`)}</div>`
      : html`<p class="manage-stats-summary">起票から解決までの記録がそろった issue はまだありません${s.unknown ? `(不明 ${s.unknown} 件)` : ""}</p>`}
    <div class="manage-stats-scroll"><table class="manage-stats-grid">
      <thead><tr><th></th><th>中央値</th><th>85%</th><th>n</th></tr></thead>
      <tbody>${timeRows(figures).map((r) => html`<tr key=${r.key}><td>${r.name}${r.note ? html`<div class="manage-stats-words">${r.note}</div>` : null}</td><td>${r.p50}</td><td>${r.p85}</td><td>${r.n}</td></tr>`)}</tbody>
    </table></div>
    <p class="manage-note">decide までの時間は未決定の issue も「まだ待っている」として数える。半数に届かないうちは中央値は不明。着地は push した側の自己申告(issue landed)なので参考値。</p>
  </section>`;
}

function Open({ figures }) {
  const v = openView(figures);
  return html`<section class="manage-stats-part manage-stats-open"><h3>残っている issue の年齢</h3>
    <p class="manage-stats-summary">${v.summary}</p>
    ${figures.open_age.n ? html`<${ColumnLineChart} columns=${[{ name: "件数", values: v.values, slot: 1 }]} labels=${v.labels} height=${160}
        describe=${v.describe} ariaLabel=${`残っている issue の年齢の分布: ${v.labels.map((l, i) => `${l} ${v.values[i]} 件`).join("、")}`} />
      <h4>古い順</h4>
      <ul class="manage-stats-oldest">${v.oldest.map((x) => html`<li key=${x.id}>
        <button type="button" class="manage-stats-oldest-row" onClick=${() => invoke("navigate", "issues", x.id)}>
          <span class="manage-stats-oldest-age">${x.age}</span><span class="manage-stats-oldest-title">${x.title}</span>
          <span class="manage-stats-oldest-meta">${x.state}${x.key ? ` · ${x.key}` : ""}</span></button></li>`)}</ul>` : null}
  </section>`;
}

function Kinds({ figures }) {
  const bars = newPerCloseBars(figures);
  return html`<section class="manage-stats-part"><h3>種類別</h3>
    <div class="manage-stats-scroll"><table class="manage-stats-grid">
      <thead><tr><th>種類</th><th>全部</th><th>残</th><th>起票</th><th>解決</th><th>7 日で解決 (n)</th><th>decide 中央値 (n)</th><th>run 中央値 (n)</th><th>やり直し</th><th>成功</th><th>取り下げ</th><th>他の終わり方</th></tr></thead>
      <tbody>${kindRows(figures).map((k) => html`<tr key=${k.key}><td>${k.name}</td><td>${k.issues}</td><td>${k.open}</td><td>${k.filed}</td><td>${k.closed}</td>
        <td>${k.week}</td><td>${k.decision}</td><td>${k.run}</td><td>${k.reopened}</td><td>${k.succeeded}</td><td>${k.dropped}</td><td>${k.other}</td></tr>`)}</tbody>
    </table></div>
    <p class="manage-note">種類 = key の最初の「:」まで。起票と解決は上で選んだ期間の件数、ほかは全期間。(n) は根拠の件数で、7 日の欄は 7 日目まで見えている件数。件数の少ない種類の割合は参考程度に。</p>
    <h4>1 件閉じる間に増えた件数(期間内、種類別)</h4>
    ${bars.length ? html`<div class="manage-stats-bars">${bars.map((b) => html`<div key=${b.key} class="manage-stats-bar-row" title=${`${b.name}: ${b.value}(起票 ${b.filed} 件)`}>
        <span class="manage-stats-bar-name">${b.name}</span>
        <span class="manage-stats-bar-track"><span class="manage-stats-bar" style=${`width:${b.width * 100}%`}></span><span class="manage-stats-bar-value">${b.value}</span></span></div>`)}</div>`
      : html`<p class="manage-stats-summary">${figures.pace.new_per_close === null ? "不明(期間内の解決が 0 件)" : "期間内の起票はありません"}</p>`}
  </section>`;
}

export function IssueFigures({ figures }) {
  return html`<div class="manage-stats-figures"><${Closing} figures=${figures} /><${Time} figures=${figures} /><${Open} figures=${figures} /><${Kinds} figures=${figures} /></div>`;
}
