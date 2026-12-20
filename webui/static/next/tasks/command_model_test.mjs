// node --test webui/static/next/tasks/command_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { parsePaste, stripCli, shellToken, pushHistory, blocksOf } from "./command_model.js";

test("K1: a leading harness-cli is dropped and said so", () => {
  assert.deepEqual(stripCli("harness-cli ls --json"), { line: "ls --json", stripped: true });
  assert.deepEqual(stripCli("ls"), { line: "ls", stripped: false });
  assert.deepEqual(stripCli("harness-clix ls"), { line: "harness-clix ls", stripped: false });
});

test("K3: a trailing backslash continues the line; other breaks start a new command", () => {
  const one = parsePaste("harness-cli session new --repo X \\\n  --prompt hi");
  assert.deepEqual(one.map((c) => c.line), ["session new --repo X --prompt hi"]);
  const two = parsePaste("harness-cli ls\n\n# a comment\nharness-cli refresh\r\n");
  assert.deepEqual(two.map((c) => c.line), ["ls", "refresh"]);
});

test("K4: shell syntax outside quotes stops the line; inside quotes it is text", () => {
  assert.equal(shellToken("ls | jq ."), "|");
  assert.equal(shellToken("ls > out"), ">");
  assert.equal(shellToken("a && b"), "&");
  assert.equal(shellToken("echo $(id)"), "$(");
  assert.equal(shellToken('session new --prompt "a | b > c"'), "");
  assert.equal(shellToken("session new --prompt 'x; y'"), "");
  assert.equal(parsePaste("harness-cli ls | head")[0].shell, "|");
});

test("K5: history is newest first, without a repeat, bounded", () => {
  let h = [];
  for (const l of ["a", "b", "a", "c"]) h = pushHistory(h, l, 3);
  assert.deepEqual(h, ["c", "a", "b"]);
});

test("K7: task-event lines gather into blocks of their own and do not end a run", () => {
  const ev = (s) => "@ev " + s;
  const b = blocksOf(["> ls", ev("[t1] kind=TaskStatus a"), ev("[t2] kind=TaskStatus b"), "row1", "> cancel z", ev("[t3] c"), "error: no such task"], "@ev ");
  assert.deepEqual(b.map((x) => [x.line, x.out, !!x.event, x.error]), [
    ["ls", ["row1"], false, false],
    ["", ["[t1] kind=TaskStatus a", "[t2] kind=TaskStatus b"], true, false],
    ["cancel z", ["error: no such task"], false, true],
    ["", ["[t3] c"], true, false],
  ]);
});

test("K7: the output splits into one block per run, errors marked", () => {
  const b = blocksOf(["cancelled x", "> ls", "row1", "row2", "> cancel z", "error: no such task"]);
  assert.deepEqual(b.map((x) => [x.line, x.out.length, x.error]), [["", 1, false], ["ls", 2, false], ["cancel z", 1, true]]);
});
