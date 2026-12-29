import { test } from "node:test";
import assert from "node:assert/strict";
import { setRefused, refusalOf, subscribeRefused } from "./refused.js";

test("an act is refused only when Go says so, with its reason", () => {
  assert.equal(refusalOf("Cancel"), "", "before the first snapshot everything is offered");
  let n = 0;
  const off = subscribeRefused(() => n++);
  setRefused({ OidcSet: { operator: true, needs: "" }, ListFiles: { operator: false, needs: "file_read,file_write" } });
  assert.match(refusalOf("OidcSet"), /operator だけ/);
  assert.match(refusalOf("ListFiles"), /file_read か file_write/);
  assert.equal(refusalOf("Cancel"), "");
  assert.equal(refusalOf(undefined), "");
  setRefused({}); // the bit was granted while the page was open
  assert.equal(refusalOf("ListFiles"), "");
  off();
  setRefused(undefined);
  assert.equal(n, 2);
});
