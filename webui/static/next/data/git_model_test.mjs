// node --test webui/static/next/data/git_model_test.mjs
// The Git view's model, held to the old page's Git tab (webui/static/main.js):
// its rows, its line classes (cli.ClassifyGitLine), its file path resolution
// (cli.DiffFilePathAt) and the side the whole-file view reads.
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  buildGitRows, gitSummary, gitStatusSummary, gitRowKey, gitRowQuery, gitFileQuery,
  classifyGitLine, diffFilePathAt, gitDiffLines, gitStatusText, gitEmptyText, gitInitialKey, gitFindRow, whenLabel,
  gitTargetQuery, gitTargetLabel, gitNoDiffText, gitRowFromKey, gitPartialSummary,
} from "./git_model.js";

const plain = (v) => JSON.parse(JSON.stringify(v));

test("the rows are the old page's: working tree, staged, status, commits, nested repositories", () => {
  const log = { ok: true, commits: [{ sha: "1234567890abcdef", short: "1234567", author: "a", when: 1796800000, subject: "fix" }] };
  const status = { ok: true, entries: [{ xy: " M", path: "a.go" }, { xy: "??", path: "n.go" }] };
  const sum = gitSummary(log, status, "", { ok: true, subrepos: ["pkg/inner"] });
  const rows = buildGitRows(sum);
  assert.deepEqual(rows.map((r) => r.kind), ["worktree", "index", "status", "show", "subrepo"]);
  assert.equal(rows[0].subject, "1 changed, 1 untracked");
  assert.equal(rows[3].label, "1234567");
  assert.equal(rows[3].rev, "1234567890abcdef");
  assert.match(rows[3].meta, /^a \d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
  assert.equal(rows[4].subrepo, "pkg/inner");
  assert.deepEqual(rows.map(gitRowKey), ["worktree", "index", "status", "show:1234567890abcdef", "subrepo:pkg/inner"]);
  assert.equal(buildGitRows(gitSummary(log, status, "abcdef0123456789"))[0].meta, "vs abcdef012345");
  assert.throws(() => gitSummary({ ok: false, stderr: "no such branch" }, { ok: true }), /git log: no such branch/);
  assert.deepEqual(gitSummary(log, status, "", null).subrepos, [], "a failed subrepos walk is no rows, not an error");
});

test("the status summary is the old page's words", () => {
  assert.equal(gitStatusSummary([]), "clean");
  assert.equal(gitStatusSummary([{ xy: " M" }, { xy: "A " }]), "2 changed");
  assert.equal(gitStatusSummary([{ xy: "??" }]), "0 changed, 1 untracked");
});

test("a commit's time is the browser's local time", () => {
  const when = 1796800000;
  const d = new Date(when * 1000);
  assert.ok(whenLabel(when).startsWith(`${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`));
  assert.equal(whenLabel(0), "");
});

test("each row asks what the old page asked: the working tree vs the base, staged, status, show of THAT commit", () => {
  assert.deepEqual(plain(gitRowQuery({ kind: "worktree" }, "")), { kind: "diff", opts: { baseRev: "HEAD", target: "worktree" } });
  assert.deepEqual(plain(gitRowQuery({ kind: "index" }, "abc")), { kind: "diff", opts: { baseRev: "abc", target: "index" } });
  assert.deepEqual(plain(gitRowQuery({ kind: "status" }, "")), { kind: "status", opts: {} });
  // show reads baseRev; a targetRev here showed HEAD for every commit row.
  assert.deepEqual(plain(gitRowQuery({ kind: "show", rev: "1234" }, "abc")), { kind: "show", opts: { baseRev: "1234" } });
  assert.equal(gitRowQuery({ kind: "subrepo", subrepo: "x" }, ""), null);
});

test("a file header opens the whole file from the side the diff shows", () => {
  const f = (row, base) => plain(gitFileQuery(gitRowQuery(row, base), "a.go"));
  assert.deepEqual(f({ kind: "worktree" }, ""), { kind: "file", opts: { path: "a.go", target: "worktree" } });
  assert.deepEqual(f({ kind: "index" }, ""), { kind: "file", opts: { path: "a.go", target: "index" } });
  assert.deepEqual(f({ kind: "show", rev: "1234" }, ""), { kind: "file", opts: { path: "a.go", target: "rev", targetRev: "1234" } });
});

test("line classes are cli.ClassifyGitLine's, headers before +/-", () => {
  const cases = {
    "diff --git a/x b/x": "file", "--- a/x": "meta", "+++ b/x": "meta", "index 1..2 100644": "meta",
    "new file mode 100644": "meta", "rename from a": "meta", "Binary files a and b differ": "meta",
    "@@ -1 +1 @@": "hunk", "+added": "add", "-removed": "del", " context": "", "\\ No newline at end of file": "",
  };
  for (const [line, want] of Object.entries(cases)) assert.equal(classifyGitLine(line), want, line);
});

const DIFF = [
  "diff --git a/kept.txt b/kept.txt", "--- a/kept.txt", "+++ b/kept.txt", "@@ -1 +1 @@", "-a", "+b",
  "diff --git a/gone.txt b/gone.txt", "deleted file mode 100644", "--- a/gone.txt", "+++ /dev/null", "@@ -1 +0,0 @@", "-x",
  "diff --git a/a b/c b/a b/c", "--- a/a b/c", "+++ b/a b/c", "@@ -1 +1 @@", "-1", "+2",
].join("\n") + "\n";

test("a file header's path is read from its +++ line; a deleted file opens nothing", () => {
  const lines = DIFF.replace(/\n$/, "").split("\n");
  assert.equal(diffFilePathAt(lines, 0), "kept.txt");
  assert.equal(diffFilePathAt(lines, 6), "");
  // "diff --git a/a b/c b/a b/c" has no unambiguous parse; +++ names "a b/c".
  assert.equal(diffFilePathAt(lines, 12), "a b/c");
});

test("gitDiffLines classes every line, links file headers only when clickable, and drops the trailing newline", () => {
  const ls = gitDiffLines(DIFF, true);
  assert.equal(ls.length, 18);
  assert.deepEqual(ls.slice(0, 6).map((l) => l.cls), ["file", "meta", "meta", "hunk", "del", "add"]);
  assert.deepEqual(ls.filter((l) => l.filePath).map((l) => l.filePath), ["kept.txt", "a b/c"]);
  assert.equal(gitDiffLines(DIFF, false).filter((l) => l.filePath).length, 0);
  // A tab and a long line pass through untouched: the box does not wrap them.
  const long = "+" + "x".repeat(400) + "\tEND";
  assert.equal(gitDiffLines(long, true)[0].line, long);
});

test("empty answers read as text, and the status listing is XY path", () => {
  assert.equal(gitEmptyText("diff"), "(no difference)");
  assert.equal(gitEmptyText("show"), "(no difference)");
  assert.equal(gitEmptyText("status"), "(nothing uncommitted)");
  assert.equal(gitEmptyText("file"), "(empty file)");
  assert.equal(gitStatusText([{ xy: " M", path: "a" }, { xy: "??", path: "b" }]), " M a\n?? b");
});

test("opening the view on a sub-verb starts on its row; a refresh finds the row again", () => {
  assert.equal(gitInitialKey("", {}), "worktree");
  assert.equal(gitInitialKey("status", {}), "status");
  assert.equal(gitInitialKey("diff", { staged: true }), "index");
  assert.equal(gitInitialKey("show", { baseRev: "1234" }), "show:1234");
  const rows = buildGitRows(gitSummary({ ok: true, commits: [{ sha: "1234567890" }] }, { ok: true, entries: [] }));
  assert.equal(gitFindRow(rows, "index"), 1);
  assert.equal(gitFindRow(rows, "show:1234"), 3, "a short rev finds its commit");
  assert.equal(gitFindRow(rows, "show:ffff"), -1);
});

test("what the view is opened with beyond a row is asked: a path, two revisions, a file, the nested repositories", () => {
  assert.deepEqual(gitTargetQuery("diff", { path: "a.txt" }).opts, { baseRev: "", targetRev: "", path: "a.txt", target: "worktree" });
  assert.equal(gitTargetQuery("diff", { baseRev: "v1", targetRev: "v2" }).opts.target, "rev");
  assert.equal(gitTargetQuery("diff", { staged: true, maxBytes: 9 }).opts.target, "index");
  assert.deepEqual(gitTargetQuery("file", { path: "a", rev: "v1" }), { kind: "file", opts: { path: "a", target: "rev", targetRev: "v1" } });
  assert.deepEqual(gitTargetQuery("subrepos", { maxBytes: 5 }), { kind: "subrepos", opts: { maxBytes: 5 } });
  assert.deepEqual(gitTargetQuery("show", { baseRev: "v1", path: "a" }).opts, { baseRev: "v1", path: "a" });
  for (const [sub, o] of [["diff", {}], ["diff", { staged: true }], ["show", { baseRev: "v1" }], ["status", {}], ["log", { max: 3 }], ["", {}]]) assert.equal(gitTargetQuery(sub, o), null);
  assert.equal(gitTargetLabel(gitTargetQuery("diff", { path: "a.txt" })), "git diff a.txt");
});

test("an empty narrowed diff names the path, and its status when it is untracked", () => {
  assert.equal(gitNoDiffText("a", []), "(no difference in a)");
  assert.match(gitNoDiffText("a", [{ xy: "??", path: "a" }]), /no diff for a — status:\)\n\?\? a/);
});

test("the content and the rows do not wait for the slowest answer", () => {
  assert.deepEqual(gitRowFromKey("show:abc"), { kind: "show", rev: "abc" });
  assert.equal(gitRowFromKey("index").kind, "index");
  const rows = buildGitRows(gitPartialSummary({ log: { ok: true, commits: [{ sha: "1234567890" }] } }, ""));
  assert.deepEqual(rows.map((r) => r.kind), ["worktree", "index", "status", "show"]);
  assert.equal(rows[0].subject, "…", "not \"clean\" before the status has come");
});
