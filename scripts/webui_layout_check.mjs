#!/usr/bin/env node
// SPIKE (Q3): run webui/static/next/kernel/layout_check.js in a headless
// Chromium at 390x844, with Node built-ins only (WebSocket, fetch-free CDP,
// child_process, http) — no npm package, as the Makefile's "No packages" rule
// asks. Exit 0 = no violation, 1 = violations, 2 = could not run (no browser,
// browser did not start, page did not load). A missing browser is a FAILURE,
// never a skip: a skip turns into a green build that checked nothing.
//
//   node scripts/webui_layout_check.mjs --serve webui            # static server on a free port
//   node scripts/webui_layout_check.mjs --url 'http://127.0.0.1:P/static/next/index.html#psk=...'
//
// The browser: $CHROME_BIN, else google-chrome / google-chrome-stable /
// chromium / chromium-browser on PATH, else the newest Playwright download
// under $PLAYWRIGHT_BROWSERS_PATH or ~/.cache/ms-playwright.
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { existsSync, readdirSync, statSync, mkdtempSync, rmSync, createReadStream } from "node:fs";
import { join, resolve, extname, delimiter, sep } from "node:path";
import { tmpdir, homedir } from "node:os";

const WIDTH = 390, HEIGHT = 844;

export function findBrowser(env = process.env) {
  if (env.CHROME_BIN) {
    if (existsSync(env.CHROME_BIN)) return env.CHROME_BIN;
    throw new Error(`CHROME_BIN=${env.CHROME_BIN} does not exist`);
  }
  for (const dir of (env.PATH || "").split(delimiter).filter(Boolean)) {
    for (const name of ["google-chrome", "google-chrome-stable", "chromium", "chromium-browser"]) {
      const p = join(dir, name);
      if (existsSync(p) && statSync(p).isFile()) return p;
    }
  }
  const cache = env.PLAYWRIGHT_BROWSERS_PATH || join(homedir(), ".cache", "ms-playwright");
  const rev = (d) => Number(d.split("-").pop()) || 0;
  const candidates = existsSync(cache) ? readdirSync(cache) : [];
  for (const [prefix, tail] of [
    ["chromium_headless_shell-", ["chrome-headless-shell-linux64", "chrome-headless-shell"]],
    ["chromium-", ["chrome-linux64", "chrome"]],
    ["chromium-", ["chrome-linux", "chrome"]],
  ]) {
    for (const d of candidates.filter((d) => d.startsWith(prefix)).sort((a, b) => rev(b) - rev(a))) {
      const p = join(cache, d, ...tail);
      if (existsSync(p)) return p;
    }
  }
  throw new Error("no Chromium found: set CHROME_BIN, put google-chrome/chromium on PATH, or install Playwright's chromium");
}

const MIME = { ".html": "text/html", ".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css",
  ".wasm": "application/wasm", ".json": "application/json", ".svg": "image/svg+xml", ".png": "image/png" };

// serveDir: the webui/ tree at "/", as harness-server mounts it (webui/embed.go).
export function serveDir(root) {
  root = resolve(root);
  const server = createServer((req, res) => {
    const p = resolve(root, "." + decodeURIComponent(new URL(req.url, "http://x").pathname));
    if (!(p === root || p.startsWith(root + sep)) || !existsSync(p) || !statSync(p).isFile()) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { "content-type": MIME[extname(p)] || "application/octet-stream", "cache-control": "no-store" });
    createReadStream(p).pipe(res);
  });
  return new Promise((ok) => server.listen(0, "127.0.0.1", () => ok(server)));
}

export async function launch(bin) {
  const profile = mkdtempSync(join(tmpdir(), "layout-check-"));
  const args = ["--headless=new", "--remote-debugging-port=0", `--user-data-dir=${profile}`,
    "--no-first-run", "--no-default-browser-check", "--disable-gpu", "--disable-dev-shm-usage", "about:blank"];
  if (process.env.CHROME_NO_SANDBOX === "1") args.unshift("--no-sandbox");
  // detached = its own process group, so close() can kill the helper
  // processes (renderer, network service) with the browser.
  const proc = spawn(bin, args, { stdio: ["ignore", "ignore", "pipe"], detached: true });
  const ws = await new Promise((ok, fail) => {
    let buf = "";
    const timer = setTimeout(() => fail(new Error(`no DevTools URL in 15s; stderr:\n${buf}`)), 15000);
    proc.stderr.on("data", (c) => {
      buf += c;
      const m = buf.match(/DevTools listening on (ws:\/\/\S+)/);
      if (m) { clearTimeout(timer); ok(m[1]); }
    });
    proc.on("exit", (code) => { clearTimeout(timer); fail(new Error(`browser exited ${code}; stderr:\n${buf}`)); });
  });
  proc.stderr.resume();
  // The profile is removed only after the whole group is dead: a helper that
  // outlives the browser writes its cache index into it and the directory
  // leaks (measured: 1 of 2 profiles left with only proc.kill on the browser).
  const exited = new Promise((ok) => proc.once("exit", ok));
  const close = async () => {
    try { process.kill(-proc.pid, "SIGKILL"); } catch { proc.kill("SIGKILL"); }
    await exited;
    rmSync(profile, { recursive: true, force: true });
  };
  return { ws, close };
}

// cdp: one WebSocket, request/response by id, events by method: once() waits
// for the next one, on() hears every one.
export async function cdp(url) {
  const sock = new WebSocket(url);
  await new Promise((ok, fail) => { sock.onopen = ok; sock.onerror = () => fail(new Error("CDP connect failed")); });
  let next = 0;
  const pending = new Map(), waiters = [], listeners = [];
  sock.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.id !== undefined) {
      const p = pending.get(m.id); pending.delete(m.id);
      m.error ? p.fail(new Error(`${p.method}: ${m.error.message}`)) : p.ok(m.result);
    } else {
      for (const w of waiters.filter((w) => w.method === m.method && w.sessionId === m.sessionId)) {
        waiters.splice(waiters.indexOf(w), 1); w.ok(m.params);
      }
      for (const l of listeners) if (l.method === m.method && l.sessionId === m.sessionId) l.fn(m.params);
    }
  };
  const on = (method, sessionId, fn) => listeners.push({ method, sessionId, fn });
  const send = (method, params = {}, sessionId) => new Promise((ok, fail) => {
    const id = ++next; pending.set(id, { ok, fail, method });
    sock.send(JSON.stringify({ id, method, params, sessionId }));
  });
  const once = (method, sessionId, ms = 15000) => new Promise((ok, fail) => {
    const w = { method, sessionId, ok };
    waiters.push(w);
    setTimeout(() => { if (waiters.includes(w)) { waiters.splice(waiters.indexOf(w), 1); fail(new Error(`timeout: ${method}`)); } }, ms);
  });
  return { send, once, on, close: () => sock.close() };
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export async function check(pageUrl, bin) {
  const browser = await launch(bin);
  let c;
  try {
    c = await cdp(browser.ws);
    const { targetId } = await c.send("Target.createTarget", { url: "about:blank" });
    const { sessionId: s } = await c.send("Target.attachToTarget", { targetId, flatten: true });
    const ev = (expression) => c.send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true }, s)
      .then((r) => { if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text); return r.result.value; });
    await c.send("Emulation.setDeviceMetricsOverride", { width: WIDTH, height: HEIGHT, deviceScaleFactor: 1, mobile: true }, s);
    await c.send("Page.enable", {}, s);
    const loaded = c.once("Page.loadEventFired", s);
    const nav = await c.send("Page.navigate", { url: pageUrl }, s);
    if (nav.errorText) throw new Error(`navigate: ${nav.errorText}`);
    await loaded;
    // Settle: the DOM unchanged for 3 samples 200ms apart (the wasm boot, or
    // its failure, redraws the shell after load). Max 10s.
    const settle = async () => {
      let last = "", same = 0;
      for (let i = 0; i < 50 && same < 3; i++) {
        await sleep(200);
        const now = await ev("document.body.innerHTML");
        same = now === last ? same + 1 : 0; last = now;
      }
    };
    await settle();
    const origin = new URL(pageUrl).origin;
    const views = await ev(`import(${JSON.stringify(origin + "/static/next/kernel/views.js")})
      .then((m) => Object.entries(m.VIEWS).filter(([, v]) => !v.param).map(([k]) => k))`);
    const results = [];
    for (const view of views) {
      await ev(`import(${JSON.stringify(origin + "/static/next/kernel/runtime.js")}).then((m) => m.navigate(${JSON.stringify(view)}))`);
      await settle();
      const r = await ev(`import(${JSON.stringify(origin + "/static/next/kernel/layout_check.js")})
        .then((m) => m.layoutReport(document, window))`);
      results.push({ view, hash: await ev("location.hash"), ...r });
    }
    const bridge = await ev("typeof window.harness === 'undefined' ? 'absent' : 'present'");
    return { url: pageUrl, width: WIDTH, height: HEIGHT, browser: bin, wasm: bridge,
      violationCount: results.reduce((n, r) => n + r.violations.length, 0), results };
  } finally {
    c?.close();
    await browser.close();
  }
}

async function main(argv) {
  const i = (f) => argv.indexOf(f);
  let server, url;
  try {
    const bin = findBrowser();
    if (i("--url") >= 0) url = argv[i("--url") + 1];
    else if (i("--serve") >= 0) {
      server = await serveDir(argv[i("--serve") + 1]);
      url = `http://127.0.0.1:${server.address().port}/static/next/index.html`;
    } else throw new Error("usage: webui_layout_check.mjs (--serve DIR | --url URL)");
    const report = await check(url, bin);
    process.stdout.write(JSON.stringify(report, null, 2) + "\n");
    return report.violationCount > 0 ? 1 : 0;
  } catch (e) {
    process.stderr.write(`webui_layout_check: ${e.message}\n`);
    return 2;
  } finally {
    server?.close();
  }
}

if (import.meta.url === `file://${process.argv[1]}`) process.exitCode = await main(process.argv.slice(2));
