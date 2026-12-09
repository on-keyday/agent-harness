// Caps requests on the WebUI, under `node --test` with the real wasm bridge
// (harness_env.mjs). `make js-test` runs this.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage, recordingCtx, named } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const plain = (v) => JSON.parse(JSON.stringify(v ?? null));
const eq = (a, b, m) => assert.deepEqual(plain(a), plain(b), m);
const page = await loadPage(dir);
const ID = "0123456789abcdef".repeat(2);

const run = async (line, overrides) => {
  const ctx = recordingCtx(page, overrides);
  let out, err;
  try {
    out = await page.runVerbCommand(page.tokenize(line), ctx);
  } catch (e) {
    err = e.message;
  }
  return { out, err, calls: ctx.calls };
};

test("the bridge exports the two calls the dispatch entries name", () => {
  for (const [verb, fn] of [["caps requests", "capsRequestList"], ["caps approve", "capsRequestDecide"], ["caps reject", "capsRequestDecide"]]) {
    assert.equal(typeof page.bridge[fn], "function", fn);
    const how = page.bridge.dispatch()[verb];
    assert.ok(how && how.fn === fn, `${verb}: dispatch names ${how && how.fn}, want ${fn}`);
  }
});

test("the command line reaches the bridge: list, approve with --caps, reject of every pending bit", async () => {
  const ls = await run("caps requests --json", { capsRequestList: { rows: [], text: "{}" } });
  assert.equal(ls.out, "{}");
  eq(named(ls.calls, "capsRequestList")[0].slice(1), [{ json: true, all: false }]);
  const ok = await run(`caps approve ${ID} --caps file_read`);
  eq(named(ok.calls, "capsRequestDecide")[0].slice(1), [[ID, "--caps", "file_read"], true]);
  const all = await run("caps requests --all", { capsRequestList: { rows: [], text: "x" } });
  eq(named(all.calls, "capsRequestList")[0].slice(1), [{ json: false, all: true }]);
  const forget = await run(`caps requests --forget ${ID} --need notify`);
  eq(named(forget.calls, "capsRequestForget")[0].slice(1), [["--forget", ID, "--need", "notify"]]);
  assert.equal(named(forget.calls, "capsRequestList").length, 0, "--forget does not list");
  const lone = await run("caps requests --need notify");
  assert.ok(lone.err, "--need without --forget is refused by the grammar");
  const no = await run(`caps reject ${ID}`);
  eq(named(no.calls, "capsRequestDecide")[0].slice(1), [[ID], false]);
  const bare = await run("caps approve");
  assert.ok(bare.err, "a bare approve is refused by the grammar");
});

test("caps request is not on the WebUI command line: the page speaks as the operator", async () => {
  const r = await run("caps request --caps notify");
  assert.ok(r.err, "refused");
  assert.equal(named(r.calls, "capsRequestDecide").length + named(r.calls, "capsRequestList").length, 0);
});
