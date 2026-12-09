import { test } from "node:test";
import assert from "node:assert/strict";
import { keepImeTextareaEmpty, IME_CLEAR_AFTER_MS } from "./ime.js";

const wait = (ms) => new Promise((r) => setTimeout(r, ms));

test("the textarea is emptied after a composition ends, not before xterm reads it", async () => {
  const ta = new EventTarget();
  ta.value = "";
  keepImeTextareaEmpty({ textarea: ta });
  ta.dispatchEvent(new Event("compositionstart"));
  ta.value = "私";
  ta.dispatchEvent(new Event("compositionend"));
  assert.equal(ta.value, "私", "still there on the tick xterm reads it");
  await wait(IME_CLEAR_AFTER_MS + 40);
  assert.equal(ta.value, "");
});

test("a composition that started again is left alone", async () => {
  const ta = new EventTarget();
  ta.value = "";
  keepImeTextareaEmpty({ textarea: ta });
  ta.dispatchEvent(new Event("compositionstart"));
  ta.dispatchEvent(new Event("compositionend"));
  ta.dispatchEvent(new Event("compositionstart"));
  ta.value = "た";
  await wait(IME_CLEAR_AFTER_MS + 40);
  assert.equal(ta.value, "た");
});

test("a terminal that is not open yet is ignored", () => {
  keepImeTextareaEmpty({});
  keepImeTextareaEmpty(null);
});
