import { test } from "node:test";
import assert from "node:assert/strict";
import { createStreamLog, answersOf, answerLine, suggestionLabel, LINE_LIMIT } from "./stream_model.js";

const req = (id, extra = {}) => JSON.stringify({ kind: "request", request: { id, tool: "Write", ...extra } });

test("a Display line is Go's: text, tone and status effect applied as given", () => {
  const log = createStreamLog();
  assert.equal(log.line("raw", { text: "hello", tone: "text", setStatus: true, status: "working" }, null), "display");
  assert.deepEqual(log.get().lines.map((l) => [l.text, l.tone]), [["hello", "text"]]);
  assert.equal(log.get().status, "working");
});

test("a request becomes pending; its replay keeps the same pending (a half-filled form stays)", () => {
  const log = createStreamLog();
  assert.equal(log.line(req("r1"), null, null), "request");
  assert.equal(log.get().pending.id, "r1");
  assert.equal(log.line(req("r1"), null, null), "same-request");
  assert.equal(log.get().lines.at(-1).text, "⚑ 承認待ち: Write");
});

test("a request settled anywhere clears the pending one", () => {
  const log = createStreamLog();
  log.line(req("r1"), null, null);
  log.line("", { text: "allowed elsewhere", resolves: "r1" }, null);
  assert.equal(log.get().pending, null);
});

test("a question request is summarised by the bridge's wording", () => {
  const log = createStreamLog();
  log.line(req("q1", { questions: [{ question: "Which?" }] }), null, () => "❓ 1 question");
  assert.equal(log.get().lines.at(-1).text, "❓ 1 question");
});

test("a non-protocol line without a Display is ignored", () => {
  const log = createStreamLog();
  assert.equal(log.line("not json", null, null), "ignored");
  assert.equal(log.line(JSON.stringify({ kind: "event" }), null, null), "ignored");
  assert.equal(log.get().lines.length, 0);
});

test("the transcript keeps the newest LINE_LIMIT lines", () => {
  const log = createStreamLog();
  for (let i = 0; i < LINE_LIMIT + 3; i++) log.append(`l${i}`);
  assert.equal(log.get().lines.length, LINE_LIMIT);
  assert.equal(log.get().lines[0].text, "l3");
});

test("answers: a free text replaces a single pick and joins a multi pick", () => {
  const qs = [{ question: "A", multi_select: false }, { question: "B", multi_select: true }, { question: "C" }];
  const a = answersOf(qs, [["x"], ["p", "q"], []], ["mine", "also", ""]);
  assert.deepEqual(a, { A: ["mine"], B: ["p", "q", "also"] });
  assert.equal(answerLine([{ question: "A", header: "H" }, ...qs.slice(1)], a, "ok"), "▶ 回答: H=mine; B=p, q, also; reply: ok");
});

test("a suggestion's button names its type, mode and destination", () => {
  assert.equal(suggestionLabel({ type: "setMode", mode: "acceptEdits", destination: "session" }), "＋ setMode acceptEdits (session)");
});
