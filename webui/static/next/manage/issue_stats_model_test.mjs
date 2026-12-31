// node --test webui/static/next/manage/issue_stats_model_test.mjs
// The counting itself is Go's and is driven through the real wasm in
// webui/static/issue_stats_test.mjs; this pins what the view does with it.
import { test } from "node:test";
import assert from "node:assert/strict";
import { ISSUE_STATS_SINCE, issueStatsTokens, issueStatsTickLabel, issueStatsView } from "./issue_stats_model.js";

const B = (label, filed, closed, open) => ({ label, filed, closed, open, start: 0, end: 0 });

test("the selects become `issue stats` flags; an empty select names nothing", () => {
  assert.deepEqual(issueStatsTokens({}), []);
  assert.deepEqual(issueStatsTokens({ bucket: "1h", since: "7d", repo: "/src/app" }), ["--bucket", "1h", "--since", "7d", "--repo", "/src/app"]);
  assert.equal(ISSUE_STATS_SINCE[0].value, "", "the first preset is the verb's default window");
});

test("x labels print the date only where it changes", () => {
  const labels = ["12-09 21:00", "12-10 00:00", "12-10 03:00", "12-10 06:00"];
  assert.equal(issueStatsTickLabel(labels, 0, -1), "12-09 21:00");
  assert.equal(issueStatsTickLabel(labels, 1, 0), "12-10 00:00");
  assert.equal(issueStatsTickLabel(labels, 3, 1), "06:00");
  assert.equal(issueStatsTickLabel(["12-09", "12-10"], 1, 0), "12-10", "a 1d label has no time to drop to");
});

test("empty: no issues at all, or none in the chosen repo, says which", () => {
  assert.match(issueStatsView({ issues: 0, total: 0, buckets: [] }).note, /issue はまだありません/);
  assert.equal(issueStatsView({ issues: 0, total: 51, buckets: [] }, "/src/x").note, "repo /src/x の issue はありません(全 51 件)");
  assert.equal(issueStatsView(null).note, "");
  assert.equal(issueStatsView({ error: "issue stats: --bucket \"2h\": one of 1h, 3h, 1d" }).error.startsWith("issue stats:"), true);
});

test("series in fixed slots, zeros printed, one row per bucket, a caption per band", () => {
  const v = issueStatsView({ issues: 51, total: 51, filed: 19, closed: 9, open: 30,
    buckets: [B("12-10 00:00", 0, 0, 20), B("12-10 03:00", 19, 9, 30)] });
  assert.equal(v.note, "");
  assert.equal(v.summary, "51 件中: 起票 19 · 解決 9(この期間) · 残 30(現在)");
  assert.deepEqual(v.columns.map((c) => [c.slot, c.values]), [[1, [0, 19]], [2, [0, 9]]]);
  assert.deepEqual([v.line.slot, v.line.values], [3, [20, 30]]);
  assert.equal(v.describe(0), "12-10 00:00〜  起票 0 · 解決 0 · 残 20");
  assert.equal(v.rows.length, 2);
  assert.equal(v.describe(5), "");
});

test("the kinds switched off are flags too, and an empty answer says it is the choice of kinds", () => {
  assert.deepEqual(issueStatsTokens({ bucket: "1d", off: ["idea:"] }), ["--bucket", "1d", "--exclude-key-prefix", "idea:"]);
  assert.match(issueStatsView({ issues: 0, total: 9, buckets: [] }, "", ["idea:"]).note, /選んだ種類の issue はありません/);
});
