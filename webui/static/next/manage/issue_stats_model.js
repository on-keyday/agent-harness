// The 統計 view's model (issue-tracker spec, Amendment 10): what the selects
// send and what the chart draws. The counting is NOT here: the selects become
// `issue stats` tokens, and harness.issueStatsCompute (cli.ComputeIssueStats
// in Go, the function the CLI prints from) turns the server's rows into
// buckets. This file only lays the answer out.

import { kindTokens } from "./issue_flow_model.js";

// The --since presets the select offers ("" = the verb's default, 24
// buckets). Each is parsed by the verb's grammar, not here.
export const ISSUE_STATS_SINCE = [
  { value: "", label: "既定" }, // 24 buckets (verb.IssueStatsDefaultBuckets)
  { value: "12h", label: "12 時間" },
  { value: "1d", label: "1 日" },
  { value: "3d", label: "3 日" },
  { value: "7d", label: "7 日" },
  { value: "14d", label: "14 日" },
  { value: "30d", label: "30 日" },
];

// issueStatsTokens: the selects, and the kinds switched off, as `issue stats` flags.
export function issueStatsTokens({ bucket = "", since = "", repo = "", off = [] } = {}) {
  const t = [];
  if (bucket) t.push("--bucket", bucket);
  if (since) t.push("--since", since);
  if (repo) t.push("--repo", repo);
  t.push(...kindTokens(off));
  return t;
}

// issueStatsTickLabel(labels, i, prev): the x label of band i when band prev
// (-1: none) is the label left of it. A label is "MM-DD HH:MM" (or "MM-DD"
// for 1d buckets); the date is printed only where it changes, so a phone's
// row of labels reads 03:00 06:00 … 12-11 00:00.
export function issueStatsTickLabel(labels, i, prev) {
  const cur = String(labels[i] || "");
  const sp = cur.indexOf(" ");
  if (sp < 0) return cur;
  const day = cur.slice(0, sp);
  const before = prev >= 0 ? String(labels[prev] || "") : "";
  return before.startsWith(day + " ") ? cur.slice(sp + 1) : cur;
}

// issueStatsView(stats, repo): the screen's parts for one compute answer.
//   error   the grammar's refusal, when the answer is {error};
//   note    the empty state's words ("" when there is something to draw);
//   summary the window's totals, every count printed (0 included);
//   columns / line / labels the chart's series, in fixed colour slots;
//   describe(i) one band in words (the chart's caption and tooltip);
//   rows    the table view, one row per bucket.
export function issueStatsView(stats, repo = "", off = []) {
  if (!stats) return { error: "", note: "", summary: "", columns: [], line: null, labels: [], rows: [], describe: () => "" };
  if (stats.error) return { error: stats.error, note: "", summary: "", columns: [], line: null, labels: [], rows: [], describe: () => "" };
  const b = stats.buckets || [];
  let note = "";
  if (!stats.issues) {
    note = stats.total && off.length
      ? `選んだ種類の issue はありません(全 ${stats.total} 件)`
      : stats.total
      ? `repo ${repo} の issue はありません(全 ${stats.total} 件)`
      : "issue はまだありません。起票されると、ここに起票・解決・残数の推移が出ます。";
  }
  const labels = b.map((x) => x.label);
  const describe = (i) => {
    const x = b[i];
    return x ? `${x.label}〜  起票 ${x.filed} · 解決 ${x.closed} · 残 ${x.open}` : "";
  };
  return {
    error: "",
    note,
    summary: `${stats.issues} 件中: 起票 ${stats.filed} · 解決 ${stats.closed}(この期間) · 残 ${stats.open}(現在)`,
    labels,
    columns: [
      { name: "起票 (filed)", values: b.map((x) => x.filed), slot: 1 },
      { name: "解決 (closed)", values: b.map((x) => x.closed), slot: 2 },
    ],
    line: { name: "残数 (open)", values: b.map((x) => x.open), slot: 3 },
    describe,
    rows: b.map((x, i) => ({ key: i, label: x.label, filed: x.filed, closed: x.closed, open: x.open })),
  };
}
