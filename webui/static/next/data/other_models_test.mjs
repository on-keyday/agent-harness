import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  parseRawHexInput, encodeRawTextInput, formatExecSummary, formatForwardSummary, formatWatcherSummary, ageLabel,
  newRawPane, rawAppend, formatRawPane, rawCounters, rawTarget, httpRequestSpec, RAW_HEAD_KEEP_BYTES,
} from "./conns_model.js";
import { createLineSink, formatExecResult } from "./exec_model.js";

test("conns_model parses hex, encodes text, and builds the request the bridge reads", () => {
  assert.deepEqual([...parseRawHexInput("48 69")], [0x48, 0x69]);
  assert.throws(() => parseRawHexInput("abc"));
  assert.equal(new TextDecoder().decode(encodeRawTextInput("hi", "crlf")), "hi\r\n");
  // Strings only: the bridge reads any other headers / body as nothing there.
  assert.deepEqual(httpRequestSpec({ method: "PATCH", path: "", headers: "Accept: text/plain\nX-A: 1:2", body: "b" }),
    { method: "PATCH", path: "/", headers: "Accept: text/plain\nX-A: 1:2", body: "b" });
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

const TASK = "7ab82e66f6bee986dc5400944ae7c3b3";

test("an exec row: whose, how long, by whom, what it carries, and its whole command", () => {
  const row = { exec_id: 7, task: TASK, command: "sleep 30", action: "", origin: "cli ws:x", started_unix_ms: 10_000, traffic: "stdin=0", place: "host" };
  const m = formatExecSummary(row, 15_400);
  assert.deepEqual([m.id, m.title, m.command, m.taskShort, m.place], [7, "#7", "sleep 30", "7ab82e66", "host"]);
  assert.deepEqual(m.meta, ["5s", "cli ws:x", "stdin=0"]);
  assert.match(m.confirm, /#7 \(sleep 30、task 7ab82e66\)/);
  assert.equal(formatExecSummary({ ...row, action: "action=build@r1" }).command, "sleep 30  action=build@r1");
  assert.equal(ageLabel(0, 5), "-");
});

test("a forward row: direction, whose, by whom, its traffic line", () => {
  const m = formatForwardSummary({ forward_id: 3, dir: "-L", task: TASK, spec: "127.0.0.1:80 -> h:80", origin: "tui ws:y", traffic: "conns=0/0", place: "task" });
  assert.equal(m.title, "#3 -L 127.0.0.1:80 -> h:80");
  assert.deepEqual([m.taskShort, m.place, ...m.meta], ["7ab82e66", "task", "tui ws:y", "conns=0/0"]);
  assert.match(m.confirm, /127\.0\.0\.1:80 -> h:80、task 7ab82e66/);
});

test("a watcher row: whose, where it reports, how long, armed by whom", () => {
  const w = { watcher_id: 2, task: TASK, sink: "board", topic: "chat.x", condition: "progress", waits_for: "progress", armed_unix_ms: 1000, by: "task 12345678" };
  const m = formatWatcherSummary(w, 3000);
  assert.equal(m.title, "#2 7ab82e66");
  assert.equal(m.waitsFor, "progress");
  assert.deepEqual(m.meta, ["board chat.x", "2s", "by task 12345678"]);
  assert.match(m.confirm, /^await-progress の watcher #2 \(task 7ab82e66\)/);
});

test("a raw connection keeps its first bytes, says what it dropped, and shows no control byte", () => {
  const p = newRawPane({ key: "raw:1", task: TASK, host: "h", port: 1, onHost: false });
  assert.match(rawCounters(p), /closed.*接続中/);
  rawAppend(p, new TextEncoder().encode("HTTP/1.1 200\r\n\u001b[31m"));
  for (let i = 0; i < 20; i++) rawAppend(p, new Uint8Array(32 * 1024).fill(65 + i));
  const text = formatRawPane(p);
  assert.ok(text.startsWith("HTTP/1.1 200\r\n.[31m"));
  assert.match(text, /… \d+ bytes elided …/);
  assert.ok(text.endsWith("TTTT"));
  assert.equal(p.head.reduce((n, c) => n + c.length, 0), RAW_HEAD_KEEP_BYTES);
  assert.equal(p.received, 19 + 20 * 32 * 1024);
  const small = newRawPane({ key: "raw:2", task: TASK, host: "h", port: 1, onHost: true });
  rawAppend(small, new TextEncoder().encode("abc"));
  assert.equal(formatRawPane(small), "abc");
  assert.match(formatRawPane(small, true), /^00000000 {2}61 62 63/);
});

test("rawTarget takes a task, a host and a port in range", () => {
  assert.deepEqual(rawTarget(TASK, " h ", "80"), { task: TASK, host: "h", port: 80 });
  for (const bad of [["", "h", "80"], [TASK, "", "80"], [TASK, "h", "0"], [TASK, "h", "65536"], [TASK, "h", "8x"]]) assert.equal(rawTarget(...bad), null);
});
