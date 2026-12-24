// node --test webui/static/next/tasks/command_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { parsePaste, stripCli, shellToken, historyLabel, blocksOf } from "./command_model.js";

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

test("a history button shows the command, not a whole id", () => {
  assert.equal(historyLabel("exec --shell 0123456789abcdef0123456789abcdef -- 'git status'"), "exec --shell 01234567… -- 'git status'");
  assert.equal(historyLabel("x".repeat(57)), "x".repeat(55) + "…");
});

test("white space is squeezed outside quotes and kept inside them", () => {
  const line = (t) => parsePaste(t)[0].line;
  assert.equal(line("harness-cli  ls   --json"), "ls --json");
  assert.equal(line(`exec  X --  "a  \\"b  c"  'd  e'`), `exec X -- "a  \\"b  c" 'd  e'`);
  assert.equal(line("notify  it's   late"), "notify it's late");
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
