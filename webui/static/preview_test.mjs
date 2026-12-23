// The preview's pure decisions, driven under `node --test`. Same vm realm as
// cmd_test.mjs: only what lives OUTSIDE the page's IIFE is reachable here, so
// the logic these cover was hoisted out on purpose.
//
// What is covered is the part that decides, not the part that draws: which
// bytes count as a page, what a typed path means, and which realm the shim
// tells the page it is in. The drawing is checked in the browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const page = await loadPage(dir);

// normalizePagePath turns what an operator types into a request target.
// A bare "api/payload" is the likely typo, and rejecting it would surface as a
// request the far end 404s rather than as an input error.
test("normalizePagePath defaults to / and forces a leading slash", () => {
  assert.equal(page.normalizePagePath(""), "/");
  assert.equal(page.normalizePagePath("   "), "/");
  assert.equal(page.normalizePagePath(null), "/");
  assert.equal(page.normalizePagePath("/"), "/");
  assert.equal(page.normalizePagePath("api/payload"), "/api/payload");
  assert.equal(page.normalizePagePath("  /out.html  "), "/out.html");
  assert.equal(page.normalizePagePath("/x?y=1&z=2"), "/x?y=1&z=2");
});

// contentTypeOf reads the header off the [[name, value], ...] shape httpFetch
// resolves with. Header names arrive in whatever case the far end wrote them,
// so a case-sensitive lookup would miss python's "Content-Type" on one server
// and go's "content-type" on the next.
test("contentTypeOf finds the header whatever its case", () => {
  assert.equal(page.contentTypeOf([["Content-Type", "text/html; charset=utf-8"]]),
    "text/html; charset=utf-8");
  assert.equal(page.contentTypeOf([["content-type", "application/json"]]),
    "application/json");
  assert.equal(page.contentTypeOf([["Server", "x"], ["CONTENT-TYPE", "text/plain"]]),
    "text/plain");
  assert.equal(page.contentTypeOf([]), "");
  assert.equal(page.contentTypeOf(null), "");
});

// isHtmlContentType gates the iframe. Anything it says no to is shown as text,
// so a JSON endpoint opened by mistake reads as JSON instead of as a blank
// frame.
test("isHtmlContentType accepts html with parameters, rejects the rest", () => {
  assert.equal(page.isHtmlContentType("text/html"), true);
  assert.equal(page.isHtmlContentType("text/html; charset=utf-8"), true);
  assert.equal(page.isHtmlContentType("TEXT/HTML"), true);
  assert.equal(page.isHtmlContentType("  text/html  "), true);
  assert.equal(page.isHtmlContentType("application/xhtml+xml"), true);
  assert.equal(page.isHtmlContentType("application/json"), false);
  assert.equal(page.isHtmlContentType("text/plain"), false);
  assert.equal(page.isHtmlContentType(""), false);
  assert.equal(page.isHtmlContentType(null), false);
});

// previewHttpLabel is what the modal title shows AND what the shim reports as
// the page's own identity. One function so the two cannot disagree.
test("previewHttpLabel is the absolute URL that was fetched", () => {
  const pin = page.parsePinnedTarget("127.0.0.1:8791");
  assert.equal(page.previewHttpLabel(pin, "/"), "http://127.0.0.1:8791/");
  assert.equal(page.previewHttpLabel(pin, "/api/payload"), "http://127.0.0.1:8791/api/payload");
});

// The marker tells a page which of the two previews it is in. A page served
// over the forward can reach its own relative paths; a previewed FILE cannot
// unless the operator pinned something, so the two are not interchangeable and
// the marker must not claim otherwise.
test("previewShimSource reports the realm it was built for", () => {
  const pin = page.parsePinnedTarget("127.0.0.1:8791");
  const file = page.previewShimSource(pin, "artifacts/rpg.html");
  assert.match(file, /preview: "html-file"/);
  assert.match(file, /artifacts\\?\/rpg\.html/);

  const http = page.previewShimSource(pin, "http://127.0.0.1:8791/", "http");
  assert.match(http, /preview: "http"/);
  assert.ok(!/preview: "html-file"/.test(http), "http shim must not claim to be a file preview");
});

// The config is spliced into a <script> tag, so a path that closes the tag
// would end the shim early and hand the rest to the page as markup. Escaping
// is checked here because the injected path is no longer only a filename: it
// now comes from a URL the operator typed.
test("previewShimSource escapes < in the config it splices", () => {
  const pin = page.parsePinnedTarget("8791");
  const src = page.previewShimSource(pin, "/x</script><script>alert(1)</script>", "http");
  assert.ok(!src.includes("</script><script>alert(1)"),
    "a literal </script> in the path must not survive into the shim");
  assert.match(src, /\\u003c/);
});

// The two halves of the pinned API, run against each other: the shim's own text
// in a fake iframe, answered by previewFetchAnswerer. Messages cross as
// structured clones, as postMessage makes them.
page.URL = URL; // harness_env.mjs stubs it with an object that cannot be constructed
function pinnedPage(doFetch, pin = page.parsePinnedTarget("127.0.0.1:8791")) {
  const listeners = [];
  const parent = {};
  const window = { addEventListener: (_t, f) => listeners.push(f) };
  const state = { pin, sent: [] };
  const toPage = (data) => { const c = structuredClone(data); for (const f of listeners) f({ source: parent, data: c }); };
  const answer = page.previewFetchAnswerer(() => state.pin, (spec) => { state.sent.push({ ...spec }); return doFetch(spec); }, toPage);
  parent.postMessage = (data) => { answer(structuredClone(data)); };
  new Function("window", "parent", page.previewShimSource(pin, "a.html", "html-file"))(window, parent);
  return { window, state, answer, toPage };
}
const okBody = (text) => ({ status: 201, statusText: "Made", headers: [["Content-Type", "application/json"]], body: new TextEncoder().encode(text) });

test("a pinned page's fetch and XHR reach the pin and get its answer", async () => {
  const { window, state } = pinnedPage(async (spec) => okBody(JSON.stringify({ got: spec.body })));
  const res = await window.fetch("/api/x?y=1", { method: "POST", headers: { "X-A": "b" }, body: "日本語 body" });
  assert.equal(res.status, 201);
  assert.equal(res.statusText, "Made");
  assert.equal(res.headers.get("content-type"), "application/json");
  assert.deepEqual(await res.json(), { got: "日本語 body" });
  // The bridge reads a string body and drops anything else without a word.
  assert.deepEqual(state.sent, [{ method: "POST", path: "/api/x?y=1", headers: ["X-A: b"], body: "日本語 body" }]);

  const xhr = new window.XMLHttpRequest();
  await new Promise((resolve, reject) => {
    xhr.onload = resolve; xhr.onerror = reject;
    xhr.open("GET", "/x"); xhr.send();
  });
  assert.equal(xhr.status, 201);
  assert.deepEqual(JSON.parse(xhr.responseText), { got: null });
});

test("a pinned page's failures are answered, not left waiting", async () => {
  const { window, state, answer } = pinnedPage(async () => { throw new Error("no such forward"); });
  await assert.rejects(window.fetch("/x"), /no such forward/);
  assert.equal(state.sent.length, 1);
  // Past the shim's own check, as a page that posts by itself: another origin
  // is refused here too.
  await answer({ __harnessFetch: "request", id: 99, url: "http://127.0.0.1:9999/x", method: "GET", path: "/x" });
  state.pin = null; // revoked
  await assert.rejects(window.fetch("/x"), /Failed to fetch/);
  assert.equal(state.sent.length, 1, "a refused request must not be sent");
});

test("a pinned page has at most four requests in flight", async () => {
  const waiting = [];
  // A fifth that got through is answered at once, so a missing limit fails
  // here instead of waiting forever.
  const { window } = pinnedPage(() => (waiting.length >= 4 ? Promise.resolve(okBody("{}")) : new Promise((resolve) => waiting.push(resolve))));
  const first = [1, 2, 3, 4].map((n) => window.fetch(`/${n}`));
  await assert.rejects(window.fetch("/5"), /too many concurrent requests/);
  for (const resolve of waiting.splice(0)) resolve(okBody("{}"));
  await Promise.all(first);
  const again = window.fetch("/6");
  for (const resolve of waiting.splice(0)) resolve(okBody("{}"));
  assert.equal((await again).status, 201);
});

// Each UI answers through files.js; a second copy of the format is how the new
// UI came to answer nothing.
test("the preview message format is spelled in files.js alone", () => {
  const read = (f) => fs.readFileSync(path.join(dir, f), "utf8");
  for (const f of ["main.js", "next/data/preview.js"]) {
    assert.ok(!/__harness(Fetch|Preview)\b/.test(read(f)), `${f} spells the message format itself`);
    assert.match(read(f), /previewFetchAnswerer\(/);
  }
});

test("injectPreviewShim runs first and never displaces a doctype", () => {
  assert.equal(page.injectPreviewShim("<!doctype html><p>x", "S"), "<!doctype html><script>S</script><p>x");
  assert.equal(page.injectPreviewShim("<html><head><script>a</script>", "S"), "<html><head><script>S</script><script>a</script>");
  assert.equal(page.injectPreviewShim("<p>x", "S"), "<script>S</script><p>x");
});

// cropBottomRow is the grid's crop anchor, ported from tui/pane_streamer.go
// Render. Each case below is one the TUI comment names: a short shell at the
// top of a tall screen, a full screen whose app parked the cursor above its
// newest output, and a cursor below the last drawn row.
test("cropBottomRow anchors to the last drawn row or the cursor, whichever is lower", () => {
  const blank = (n) => Array(n).fill("");
  // short shell at the top: crop to the prompt, not to 40 blank rows
  assert.equal(page.cropBottomRow(["$ ls", "a b", "$ ", ...blank(37)], 2), 3);
  // cursor parked high, output below it: the output wins
  assert.equal(page.cropBottomRow(["top", ...blank(5), "newest", ""], 1), 7);
  // cursor on a blank line under the content: the cursor's row is shown
  assert.equal(page.cropBottomRow(["$ cat", "", "", ""], 3), 4);
  // whitespace-only rows are blank
  assert.equal(page.cropBottomRow(["x", "   ", "\t"], 0), 1);
  // an empty screen still shows one row; a cursor past the end is clamped
  assert.equal(page.cropBottomRow(blank(5), -1), 1);
  assert.equal(page.cropBottomRow(blank(5), 9), 5);
});

test("cropScrollTop puts the anchor row at the view's bottom, never above 0", () => {
  // 30 rows of 15px under a 6px top inset, 150px view: 6 + 450 - 150
  assert.equal(page.cropScrollTop(6, 30, 15, 150), 306);
  // content shorter than the view: stay at the top
  assert.equal(page.cropScrollTop(6, 3, 15, 150), 0);
});

// The operator's decision (2026-11-01, the grid; 2026-11-02, the single
// preview too): crop by default on a phone, fit on a desktop, and a toggle. Once toggled, the choice holds for later openings
// whatever the width.
test("cropDefault follows the width until the operator chooses", () => {
  assert.equal(page.cropDefault(true, null), true);
  assert.equal(page.cropDefault(false, null), false);
  assert.equal(page.cropDefault(true, false), false);
  assert.equal(page.cropDefault(false, true), true);
});

// A grid cell names the task's repo next to its id (tui/grid.go renderPane
// does the same): with several sessions tiled, eight hex digits say nothing
// about which checkout each one is in. The full id and path go in the tooltip.
test("gridCellLabel adds the repo's last path element to the id", () => {
  const id = "aaaaaaaa1111";
  assert.deepEqual({ ...page.gridCellLabel(id, { repoPath: "/home/u/workspace/alpha-service" }) },
    { text: "aaaaaaaa alpha-service", title: "aaaaaaaa1111 /home/u/workspace/alpha-service" });
  assert.deepEqual({ ...page.gridCellLabel(id, { repoPath: "C:/Users/u/src/beta-tool/" }) },
    { text: "aaaaaaaa beta-tool", title: "aaaaaaaa1111 C:/Users/u/src/beta-tool/" });
  // a task not in the snapshot (or with no repo) keeps the bare id
  assert.deepEqual({ ...page.gridCellLabel(id, undefined) }, { text: "aaaaaaaa", title: id });
  assert.deepEqual({ ...page.gridCellLabel(id, { repoPath: "" }) }, { text: "aaaaaaaa", title: id });
});
