// Issue 統計 (issue-tracker spec, Amendment 10): how fast issues are filed and
// closed. Reached from the Issues screen (📈 統計). The server's rows are read
// once (harness.issueStatsRows, reloaded on issue events and ↻); every select
// change re-counts them in Go (harness.issueStatsCompute — the counting
// `issue stats` prints), so a select costs no round trip. Filed and closed per
// bucket are columns, the open count at each bucket's end a line, on ONE axis
// (all three count issues). "closed" is each currently closed issue's latest
// close; the note under the chart says so. The other figures (pace, share
// closed by age, waits, ages, kinds) are issue_flow.js's, over the same rows.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Field } from "../kit/field.js";
import { ColumnLineChart } from "../kit/chart.js";
import { issueEventRefresher } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { ISSUE_STATS_SINCE, issueStatsTokens, issueStatsTickLabel, issueStatsView } from "./issue_stats_model.js";
import { IssueFigures, KindFilter, PaceTiles } from "./issue_flow.js";
import { ListHead, Loading, useLoad, useTaskLines } from "./screen.js";

function useReloadOnIssueEvents(reload) {
  const ref = useRef(reload);
  ref.current = reload;
  const refresher = useMemo(() => issueEventRefresher({ isOpen: () => true, load: async () => ref.current() }), []);
  useTaskLines((line) => refresher(line));
}

export function IssueStatsView() {
  const [bucket, setBucket] = useState("3h");
  const [since, setSince] = useState("");
  const [repo, setRepo] = useState("");
  const [off, setOff] = useState([]); // the kinds switched off
  const st = useLoad(() => harness.issueStatsRows(), []);
  useReloadOnIssueEvents(st.reload);
  const stats = useMemo(() => (st.data ? harness.issueStatsCompute(st.data.rows, issueStatsTokens({ bucket, since, repo, off }), 0) : null),
    [st.data, bucket, since, repo, off]);
  const v = issueStatsView(stats, repo, off);
  const choices = (stats && stats.bucketChoices) || [bucket];
  const repos = (stats && stats.repos) || [];
  useEffect(() => { if (repo && stats && !stats.error && !repos.includes(repo)) setRepo(""); }, [stats]);
  return html`<div class="manage-screen manage-stats">
    <${ListHead} title="Issue 統計" onReload=${st.reload} />
    <div class="manage-stats-controls">
      <${Field} label="区間">
        <select value=${bucket} aria-label="区間 (--bucket)" onChange=${(e) => setBucket(e.currentTarget.value)}>
          ${choices.map((c) => html`<option key=${c} value=${c}>${c}</option>`)}
        </select><//>
      <${Field} label="期間">
        <select value=${since} aria-label="期間 (--since)" onChange=${(e) => setSince(e.currentTarget.value)}>
          ${ISSUE_STATS_SINCE.map((c) => html`<option key=${c.value} value=${c.value}>${c.label}</option>`)}
        </select><//>
      <${Field} label="repo">
        <select value=${repo} aria-label="repo (--repo)" onChange=${(e) => setRepo(e.currentTarget.value)}>
          <option value="">すべて</option>
          ${repos.map((r) => html`<option key=${r} value=${r}>${r}</option>`)}
        </select><//>
    </div>
    <${KindFilter} kinds=${(stats && stats.kinds) || []} off=${off} onChange=${setOff} />
    <${Loading} st=${st} />
    ${v.error ? html`<p class="manage-warn" role="alert">${v.error}</p>` : null}
    ${stats && !v.error ? html`
      <p class="manage-note manage-mono">${stats.heading}</p>
      ${v.note ? html`<p class="manage-note manage-stats-empty">${v.note}</p>` : html`
        <${PaceTiles} figures=${stats.figures} />
        <p class="manage-stats-summary">${v.summary}</p>
        <${ColumnLineChart} columns=${v.columns} line=${v.line} labels=${v.labels} height=${220}
          tickLabel=${(i, prev) => issueStatsTickLabel(v.labels, i, prev)} describe=${v.describe}
          ariaLabel=${`issue の起票・解決(区間ごと)と残数: ${v.summary}`} />
        <p class="manage-note">解決 = いま closed の issue が最後に closed になった時刻(reopen されて open のものは解決に数えない)。残数 = その区間の終わりに closed でない issue(open と running)。</p>
        <details class="manage-stats-table"><summary>表で見る</summary>
          <table class="manage-stats-grid">
            <thead><tr><th>区間</th><th>起票</th><th>解決</th><th>残</th></tr></thead>
            <tbody>${v.rows.map((r) => html`<tr key=${r.key}><td>${r.label}</td><td>${r.filed}</td><td>${r.closed}</td><td>${r.open}</td></tr>`)}</tbody>
          </table>
        </details>
        <${IssueFigures} figures=${stats.figures} />`}` : null}
  </div>`;
}
