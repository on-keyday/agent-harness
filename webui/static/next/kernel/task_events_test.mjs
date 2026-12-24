// node --test webui/static/next/kernel/task_events_test.mjs
import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { taskEvents, recordTaskEvent, MAX_TASK_EVENTS } from "./task_events.js";
import { commandOutput } from "./command.js";

const send = (line) => recordTaskEvent(JSON.stringify({ line }), new Date("2026-12-24T03:00:00Z"));

test("an event is kept apart from the command output; routine kinds and a broken one are not kept", () => {
  send("task 0123456789ab kind=Ended status=Failed ts=1 exit=3");
  send("task 0123456789ab kind=TaskProgress status=Running ts=1 exit=0");
  recordTaskEvent("not json");
  assert.deepEqual(taskEvents.get().map((e) => [e.at, e.text]),
    [["2026-12-24T03:00:00.000Z", "task 0123456789ab kind=Ended status=Failed ts=1 exit=3"]]);
  assert.deepEqual(commandOutput.get(), []);
});

test("the oldest are dropped past the bound", () => {
  for (let i = 0; i < MAX_TASK_EVENTS + 2; i++) send(`task x kind=Ended n=${i}`);
  assert.equal(taskEvents.get().length, MAX_TASK_EVENTS);
  assert.match(taskEvents.get().at(-1).text, new RegExp(`n=${MAX_TASK_EVENTS + 1}$`));
});
