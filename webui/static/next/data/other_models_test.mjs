import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { gitTaskOptions, buildGitRows, gitSummary, parseGitTextLines } from "./git_model.js";
import { parseRawHexInput, encodeRawTextInput, formatRawChunks, parseHttpHeaders } from "./conns_model.js";
import { createLineSink, formatExecResult } from "./exec_model.js";

test("git_model keeps finished tasks and parses clickable file lines", () => {
  const opts = gitTaskOptions([{ id: "abcd1234", status: "Failed", repoPath: "/x/r" }]);
  assert.equal(opts.length, 1);
  assert.ok(opts[0].label.includes("Failed"));
  const rows = buildGitRows({ branch: "main", dirty: true, commits: [{ hash: "1234567890", subject: "fix" }] });
  assert.equal(rows.length, 3);
  const lines = parseGitTextLines(" M src/a.go\ndiff --git a/x.js b/x.js", true);
  assert.equal(lines[0].filePath, "src/a.go");
  assert.equal(lines[1].filePath, "x.js");
});

test("git_model joins the bridge's log and status answers into rows (the bridge has no summary kind)", () => {
  const log = { ok: true, commits: [{ sha: "1234567890abcdef", short: "1234567", author: "a", when: 1796800000, subject: "fix" }] };
  const clean = gitSummary(log, { ok: true, entries: [] }, "");
  assert.equal(clean.dirty, false);
  const dirty = gitSummary(log, { ok: true, entries: [{ xy: " M", path: "a.go" }] }, "abc");
  assert.equal(dirty.dirty, true);
  const rows = buildGitRows(dirty);
  assert.deepEqual(rows.map((r) => r.kind), ["status", "diff", "show"]);
  assert.equal(rows[0].subject, "dirty");
  assert.equal(rows[1].label, "Diff vs abc");
  assert.equal(rows[2].label, "1234567");
  assert.equal(rows[2].rev, "1234567890abcdef");
  assert.match(rows[2].meta, /^a \d{4}-\d{2}-\d{2}$/);
  assert.throws(() => gitSummary({ ok: false, stderr: "no such branch" }, { ok: true }), /git log: no such branch/);
});

test("conns_model parses hex, encodes text, and parses HTTP headers", () => {
  assert.deepEqual([...parseRawHexInput("48 69")], [0x48, 0x69]);
  assert.throws(() => parseRawHexInput("abc"));
  assert.equal(formatRawChunks([encodeRawTextInput("hi", "lf")], false), "hi\n");
  assert.deepEqual(parseHttpHeaders("Accept: text/plain\nX-A: 1:2"), [["Accept", "text/plain"], ["X-A", "1:2"]]);
});

test("exec_model createLineSink handles split multi-byte UTF-8 chunks and trailing partial line", () => {
  const lines = [];
  const sink = createLineSink("1| ", (l) => lines.push(l));
  const bytes = new TextEncoder().encode("あいう\r\n残り");
  sink.write(bytes.slice(0, 2)); // split inside 'あ'
  sink.write(bytes.slice(2));
  sink.flush();
  assert.deepEqual(lines, ["1| あいう", "1| 残り"]);
  assert.equal(formatExecResult("1234567890abcdef", "ls", "", { exited: true, exitCode: 0 }), "exec 1234567890ab…: ls: exit 0");
});
