// node --test scripts/webui_layout_check_test.mjs
// Launches a real headless Chromium (findBrowser's order). No browser = the
// test FAILS, by design: a skipped layout check is a green build that checked
// nothing.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, appendFileSync, mkdtempSync, rmSync } from "node:fs";
import { join, dirname } from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import { findBrowser } from "./webui_layout_check.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const script = join(here, "webui_layout_check.mjs");
const webui = join(here, "..", "webui");

function run(dir) {
  const r = spawnSync(process.execPath, [script, "--serve", dir], { encoding: "utf8", timeout: 120000 });
  return { code: r.status, report: r.stdout ? JSON.parse(r.stdout) : null, stderr: r.stderr };
}

test("findBrowser fails loudly instead of skipping", () => {
  const empty = mkdtempSync(join(tmpdir(), "no-browsers-"));
  try {
    assert.throws(() => findBrowser({ PATH: "", PLAYWRIGHT_BROWSERS_PATH: empty }), /no Chromium found/);
    assert.throws(() => findBrowser({ CHROME_BIN: join(empty, "nope") }), /does not exist/);
  } finally {
    rmSync(empty, { recursive: true, force: true });
  }
});

test("the next/ shell has no layout violation at 390px", () => {
  const r = run(webui);
  assert.equal(r.code, 0, r.stderr + JSON.stringify(r.report?.results?.filter((x) => x.violations.length)));
  assert.equal(r.report.violationCount, 0);
  assert.ok(r.report.results.length > 0);
});

test("an injected overflow fails the check", () => {
  const copy = mkdtempSync(join(tmpdir(), "webui-injected-"));
  try {
    cpSync(webui, copy, { recursive: true });
    appendFileSync(join(copy, "static/next/kernel/shell.css"), "\n.shell-header { min-width: 600px; }\n");
    const r = run(copy);
    assert.equal(r.code, 1, r.stderr);
    const kinds = new Set(r.report.results.flatMap((x) => x.violations.map((v) => v.kind)));
    assert.ok(kinds.has("page-overflow"), [...kinds].join(","));
  } finally {
    rmSync(copy, { recursive: true, force: true });
  }
});
