import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { parseRawHexInput, encodeRawTextInput, formatRawChunks, parseHttpHeaders, formatExecSummary, formatForwardSummary } from "./conns_model.js";
import { createLineSink, formatExecResult } from "./exec_model.js";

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

test("conns_model formatExecSummary carries the exec's place", () => {
  const row = { exec_id: 7, task_id: "7ab82e66f6bee986dc5400944ae7c3b3", command: "sleep 30" };
  assert.deepEqual(formatExecSummary({ ...row, place: "host" }),
    { id: 7, title: "#7 sleep 30", taskShort: "7ab82e66", place: "host" });
  assert.equal(formatExecSummary({ ...row, place: "task" }).place, "task");
  // A row from a build before the field: no badge, not a guessed place.
  assert.equal(formatExecSummary(row).place, "");
});

test("conns_model formatForwardSummary carries the forward's place", () => {
  const row = { forward_id: 3, spec: "127.0.0.1:80 -> h:80", traffic: "place=host  conns=0/0" };
  assert.equal(formatForwardSummary({ ...row, place: "host" }).place, "host");
  assert.equal(formatForwardSummary({ ...row, place: "task" }).place, "task");
  // A row from a build before the field: no badge, not a guessed place.
  assert.equal(formatForwardSummary(row).place, "");
});
