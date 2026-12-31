// `issue stats` on the WebUI, under `node --test` with the real wasm bridge
// (harness_env.mjs): harness.issueStatsCompute is cli.ComputeIssueStats, the
// counting the CLI prints from, so these drive the real thing — bucket edges,
// a reopened issue, the empty list — not a JS copy of it. `make js-test` runs
// this. The buckets are cut on this process's clock (Go's js/wasm Local is the
// offset Date reports), so every expectation is read off the answer's own
// bucket starts rather than written as a wall-clock time.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage, recordingCtx } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const plain = (v) => JSON.parse(JSON.stringify(v ?? null));
const page = await loadPage(dir);
const H = page.bridge;

const NOW = Date.UTC(2026, 11, 10, 4, 30); // a fixed now
const ns = (ms, plus = 0n) => String(BigInt(ms) * 1000000n + plus);
const row = (filedNs, closedNs = "0", repo = "/r") => ({ filedNs, closedNs, repo });
const compute = (rows, tokens) => plain(H.issueStatsCompute(rows, tokens, NOW));

test("empty: every bucket is there, each zero; the default window is 24 buckets of 3h", () => {
  const s = compute([], []);
  assert.equal(s.error, undefined);
  assert.equal(s.bucket, "3h");
  assert.equal(s.buckets.length, 24);
  assert.ok(s.buckets.every((b) => b.filed === 0 && b.closed === 0 && b.open === 0));
  assert.deepEqual([s.issues, s.total, s.filed, s.closed, s.open], [0, 0, 0, 0, 0]);
  assert.ok(s.buckets[23].start <= NOW && NOW < s.buckets[23].end, "the last bucket holds now");
  assert.deepEqual(s.bucketChoices, ["1h", "3h", "1d"]);
});

test("bucket edges: a time on a bucket's start is in it, one nanosecond before is in the one before", () => {
  const probe = compute([], ["--bucket", "1h", "--since", "3h"]);
  const k = probe.buckets.length - 1;
  const edge = probe.buckets[k].start;
  const s = compute([row(ns(edge)), row(ns(edge, -1n), ns(probe.buckets[k].end))], ["--bucket", "1h", "--since", "3h"]);
  assert.equal(s.buckets[k].filed, 1, "filed on the edge");
  assert.equal(s.buckets[k - 1].filed, 1, "filed one ns before the edge");
  assert.equal(s.buckets[k - 1].open, 1);
  assert.equal(s.buckets[k].open, 2, "closed on the next edge: still open at this bucket's end");
  assert.equal(s.closed, 0, "a close on the end of the last bucket is outside the window");
});

test("reopen: a row the server sends with no close time is never counted closed; a close counts once, where it is", () => {
  const probe = compute([], ["--bucket", "1h", "--since", "5h"]);
  const b = probe.buckets;
  const mid = (i) => b[i].start + 60000;
  const s = compute([
    row(ns(mid(0))),                // closed, then reopened: the server answers closed_at 0
    row(ns(mid(0)), ns(mid(2))),    // closed (perhaps again, after a reopen): its latest close only
    row(ns(mid(0) - 86400000)),     // filed before the window: open throughout it
  ], ["--bucket", "1h", "--since", "5h"]);
  assert.deepEqual(s.buckets.map((x) => x.closed), b.map((_, i) => (i === 2 ? 1 : 0)));
  assert.deepEqual([s.filed, s.closed, s.open], [2, 1, 2]);
  assert.equal(s.buckets[0].open, 3);
  assert.equal(s.buckets[2].open, 2);
});

test("--repo is exact, - is no repo; repos lists every row's word in issue ls --group order, - last", () => {
  const t = ns(NOW - 60000);
  const rows = [row(t, "0", "/src/app"), row(t, "0", "/src/app/sub"), row(t, "0", "")];
  assert.equal(compute(rows, ["--repo", "/src/app"]).issues, 1);
  assert.equal(compute(rows, ["--repo", "-"]).issues, 1);
  const all = compute(rows, []);
  assert.deepEqual([all.issues, all.total], [3, 3]);
  assert.deepEqual(all.repos, ["/src/app", "/src/app/sub", "-"]);
});

test("1d buckets start at local midnight and are labelled MM-DD; a bad token is the grammar's refusal", () => {
  const s = compute([], ["--bucket", "1d", "--since", "2d"]);
  assert.equal(s.buckets.length, 3);
  assert.match(s.buckets[0].label, /^\d\d-\d\d$/);
  const d = new Date(s.buckets[0].start);
  assert.deepEqual([d.getHours(), d.getMinutes()], [0, 0]);
  assert.match(compute([], ["--bucket", "2h"]).error, /--bucket/);
  assert.match(compute([], ["--since", "soon"]).error, /--since/);
});

test("the command line routes `issue stats` to the bridge with the typed tokens", async () => {
  const ctx = recordingCtx(page, { issueStats: { text: "the stats text" } });
  const out = await page.runVerbCommand(page.tokenize("issue stats --bucket 1d --since 7d"), ctx);
  assert.match(String(out), /the stats text/);
  const call = plain(ctx.calls.find((c) => c[0] === "issueStats"));
  assert.deepEqual(call, ["issueStats", ["--bucket", "1d", "--since", "7d"]]);
});

test("the figures are over each row's history; what it does not say is null, and --exclude-key-prefix leaves a kind out", () => {
  const h = (n) => NOW - 10 * 3600000 + n * 3600000;
  const at = (n) => ns(h(n));
  const ran = { ...row(at(0), at(3)), key: "bug:x", closeReason: "task_succeeded", deliver: "commit",
    events: [["filed", at(0)], ["decided", at(1)], ["started", at(1)], ["ended", at(3)], ["landed", at(5)]] };
  const silent = { ...ran, events: ran.events.slice(0, 4) };
  const open = { ...row(at(0)), id: "ab".repeat(16), state: "open", key: "idea:y", title: "an idea", events: [["filed", at(0)]] };
  const f = compute([ran, silent, open], []).figures;
  assert.equal(f.decision_wait.p50_seconds, 3600);
  assert.deepEqual([f.decision_wait.decided, f.decision_wait.waiting], [2, 1]);
  assert.equal(f.decision_wait.p85_seconds, null, "a third is still waiting");
  assert.equal(f.run.p50_seconds, 7200);
  assert.deepEqual([f.landing_wait.of, f.landing_wait.known, f.landing_wait.unknown, f.landing_wait.p50_seconds], [2, 1, 1, 7200]);
  assert.deepEqual(f.kinds.map((k) => k.kind), ["bug:", "idea:"]);
  assert.deepEqual([f.open_age.oldest[0].id, f.open_age.oldest[0].title], ["ab".repeat(16), "an idea"]);
  const less = compute([ran, silent, open], ["--exclude-key-prefix", "idea:"]);
  assert.deepEqual([less.issues, less.total, less.figures.decision_wait.waiting], [2, 3, 0]);
  assert.deepEqual(less.kinds, ["bug:", "idea:"], "the choices are every row's kinds, the excluded one included");
  assert.equal(compute([], []).figures.landing_wait.p50_seconds, null);
});
