// node --test webui/static/next/manage/runners_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { runnersInOrder } from "./runners_model.js";

test("runnersInOrder does not follow the snapshot's order, down to runners alike but for the id", () => {
  const rs = [{ id: "2", hostname: "b" }, { id: "1", hostname: "b" }, { id: "3", hostname: "a" }];
  for (const l of [rs, [...rs].reverse()]) assert.deepEqual(runnersInOrder(l).map((r) => r.id), ["3", "1", "2"]);
});
