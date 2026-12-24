// node --test webui/static/next/kernel/exec_line_test.mjs
import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { execLine, quoteArg } from "./exec_line.js";
import { tokenize } from "./classic.js";
import { clearHistory, clearOutput, commandHistory, commandOutput, echoCommand, pushHistory, runCommand } from "./command.js";
import { parsePaste } from "../tasks/command_model.js";

const ID = "0123456789abcdef0123456789abcdef";
const LINES = ["git status", "ls | wc -l", "echo 'a  b' \"c\"", "printf '%s\\n' \"$HOME\" `id`", "a && b; c > d", "it's"];

test("a run's line, put back in the box, is the same command on the same task", () => {
  for (const line of LINES) {
    const [c, ...rest] = parsePaste(execLine(ID, { line }));
    assert.equal(rest.length, 0, line);
    assert.equal(c.shell, "", line);
    assert.deepEqual(tokenize(c.line), ["exec", "--shell", ID, "--", line]);
  }
  assert.deepEqual(tokenize(execLine(ID, { line: "ls", host: true })), ["exec", "--host", "--shell", ID, "--", "ls"]);
  const [a] = parsePaste(execLine(ID, { action: "deploy", valueSpecs: ["env=prod", "msg=a | b"], host: true }));
  assert.equal(a.shell, "");
  assert.deepEqual(tokenize(a.line), ["exec", "--host", "--action", "deploy", "--value", "env=prod", "--value", "msg=a | b", ID]);
});

test("quoteArg leaves a plain word bare and quotes an empty one", () => {
  assert.equal(quoteArg("env=prod"), "env=prod");
  assert.equal(quoteArg(""), "''");
});

test("K5: history is newest first, without a repeat, bounded", () => {
  let h = [];
  for (const l of ["a", "b", "a", "c"]) h = pushHistory(h, l, 3);
  assert.deepEqual(h, ["c", "a", "b"]);
});

test("echoCommand puts the line in the output and in the history", () => {
  echoCommand("exec one");
  echoCommand("exec two");
  assert.deepEqual(commandHistory.get().slice(0, 2), ["exec two", "exec one"]);
  assert.equal(commandOutput.get().at(-1), "> exec two");
});

test("the history and the output are cleared separately, and fill again", () => {
  echoCommand("exec one");
  clearHistory();
  assert.deepEqual(commandHistory.get(), []);
  assert.equal(commandOutput.get().at(-1), "> exec one");
  echoCommand("exec two");
  clearOutput();
  assert.deepEqual(commandOutput.get(), []);
  assert.deepEqual(commandHistory.get(), ["exec two"]);
  echoCommand("exec three");
  assert.deepEqual(commandHistory.get(), ["exec three", "exec two"]);
  assert.deepEqual(commandOutput.get(), ["> exec three"]);
});

test("runCommand reports a failure even when the output is cleared while it runs", async () => {
  const run = runCommand("issue ls");
  clearOutput();
  assert.equal(await run, false);
});
