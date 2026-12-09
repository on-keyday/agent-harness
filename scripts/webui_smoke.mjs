#!/usr/bin/env node
// Open every view of the new UI (webui/static/next) against a running harness
// in a headless Chromium and fail on any console error, uncaught exception, or
// window.harness call that throws or rejects. The static half of the same
// question — a name, git kind or seq shape the bridge does not accept, passed
// as a literal — is next/kernel/bridge_calls_test.mjs; this one sees the
// values computed at run time.
//
//   node scripts/webui_smoke.mjs --url 'http://127.0.0.1:P/#psk=...' --task <task id>
//
// --url is a harness WebUI URL with its PSK fragment (scripts/dummy-harness.sh
// up --known-psk prints one); the page opened is /static/next/index.html on
// that origin. --task fills the views that take a task id (VIEWS[*].param).
// `make webui-smoke` stands up the dummy harness and the task and runs this.
//
// Exit 0 = clean, 1 = errors, 2 = could not run (no browser, no connection).
// Browser lookup and the CDP client are webui_layout_check.mjs's.
import { findBrowser, launch, cdp } from "./webui_layout_check.mjs";

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// Installed before any page script: wraps each function of window.harness as
// the wasm assigns it, recording a throw or a rejection. The caller still gets
// the original promise, so the page's own handling is unchanged. Arguments are
// recorded as their types, plus short strings (a git kind, a seq), except for
// connect, which is handed the PSK.
const INSTRUMENT = `(() => {
  const calls = [];
  window.__smoke = { calls };
  const shape = (name, args) => name === "connect" ? ["(not recorded)"] :
    args.map((a) => typeof a === "string" ? JSON.stringify(a.length > 40 ? a.slice(0, 40) + "…" : a) : typeof a);
  const wrap = (obj) => {
    for (const name of Object.keys(obj)) {
      const f = obj[name];
      if (typeof f !== "function") continue;
      obj[name] = function (...args) {
        const record = (e, how) => calls.push({ name, args: shape(name, args), how, error: String((e && e.message) || e), view: (/[#&]v=([^&]*)/.exec(location.hash) || [0, "(default)"])[1] });
        let r;
        try { r = f.apply(this, args); } catch (e) { record(e, "threw"); throw e; }
        if (r && typeof r.then === "function") r.then(undefined, (e) => record(e, "rejected"));
        return r;
      };
    }
    return obj;
  };
  let h;
  Object.defineProperty(window, "harness", { configurable: true, get: () => h, set: (v) => { h = v && typeof v === "object" ? wrap(v) : v; } });
})();`;

export async function smoke(baseUrl, taskId, bin) {
  const u = new URL(baseUrl);
  const pageUrl = `${u.origin}/static/next/index.html${u.hash}`;
  const browser = await launch(bin);
  let c;
  try {
    c = await cdp(browser.ws);
    const { targetId } = await c.send("Target.createTarget", { url: "about:blank" });
    const { sessionId: s } = await c.send("Target.attachToTarget", { targetId, flatten: true });
    const ev = (expression) => c.send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true }, s)
      .then((r) => { if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text); return r.result.value; });

    let view = "(load)";
    const problems = [];
    c.on("Runtime.consoleAPICalled", s, (p) => {
      if (p.type !== "error" && p.type !== "assert") return;
      problems.push({ view, kind: "console.error", text: p.args.map((a) => a.value ?? a.description ?? a.type).join(" ") });
    });
    c.on("Runtime.exceptionThrown", s, (p) => {
      const d = p.exceptionDetails;
      problems.push({ view, kind: "exception", text: d.exception?.description || d.text });
    });
    c.on("Log.entryAdded", s, (p) => {
      if (p.entry.level === "error") problems.push({ view, kind: `log.${p.entry.source}`, text: `${p.entry.text}${p.entry.url ? ` (${p.entry.url})` : ""}` });
    });
    await c.send("Runtime.enable", {}, s);
    await c.send("Log.enable", {}, s);
    await c.send("Page.enable", {}, s);
    await c.send("Page.addScriptToEvaluateOnNewDocument", { source: INSTRUMENT }, s);

    const loaded = c.once("Page.loadEventFired", s);
    const nav = await c.send("Page.navigate", { url: pageUrl }, s);
    if (nav.errorText) throw new Error(`navigate: ${nav.errorText}`);
    await loaded;

    const mod = (p) => `import(${JSON.stringify(u.origin + "/static/next/" + p)})`;
    let phase = "";
    for (let i = 0; i < 100 && phase !== "connected"; i++) {
      await sleep(200);
      phase = await ev(`${mod("kernel/store.js")}.then((m) => m.getState().conn.phase)`);
    }
    if (phase !== "connected") throw new Error(`the page did not connect in 20s (conn.phase ${JSON.stringify(phase)})`);

    // Settle: the DOM unchanged for 3 samples 250ms apart, at least 1s on the
    // view (its first bridge calls answer after the first paint). Max 10s.
    const settle = async () => {
      let last = "", same = 0;
      for (let i = 0; i < 40 && (same < 3 || i < 4); i++) {
        await sleep(250);
        const now = await ev("document.body.innerHTML");
        same = now === last ? same + 1 : 0; last = now;
      }
    };
    await settle();

    const views = await ev(`${mod("kernel/views.js")}.then((m) => Object.entries(m.VIEWS).map(([k, v]) => [k, !!v.param]))`);
    const opened = [];
    for (const [id, needsParam] of views) {
      if (needsParam && !taskId) { opened.push({ view: id, skipped: "needs --task" }); continue; }
      view = id;
      await ev(`${mod("kernel/runtime.js")}.then((m) => m.navigate(${JSON.stringify(id)}, ${JSON.stringify(needsParam ? taskId : "")}))`);
      await settle();
      opened.push({ view: id, hash: (await ev("location.hash")).replace(/psk=[^&]*/, "psk=…") });
    }
    view = "(end)";
    await sleep(500);

    const calls = await ev("window.__smoke ? window.__smoke.calls : null");
    if (calls === null) throw new Error("the instrumentation did not load: window.__smoke is missing");
    const bridge = await ev("typeof window.harness");
    const all = [...problems, ...calls.map((x) => ({ view: x.view || "(load)", kind: `harness.${x.name} ${x.how}`, text: `(${x.args.join(", ")}): ${x.error}` }))];
    return { url: pageUrl.replace(/psk=[^&]*/, "psk=…"), browser: bin, bridge, views: opened, errorCount: all.length, errors: all };
  } finally {
    c?.close();
    await browser.close();
  }
}

async function main(argv) {
  const arg = (f) => (argv.indexOf(f) >= 0 ? argv[argv.indexOf(f) + 1] : undefined);
  try {
    const url = arg("--url");
    if (!url) throw new Error("usage: webui_smoke.mjs --url URL [--task TASK_ID]");
    const report = await smoke(url, arg("--task") || "", findBrowser());
    process.stdout.write(JSON.stringify(report, null, 2) + "\n");
    for (const e of report.errors) process.stderr.write(`webui_smoke: [${e.view}] ${e.kind}: ${e.text}\n`);
    process.stderr.write(`webui_smoke: ${report.views.length} views, ${report.errorCount} errors\n`);
    return report.errorCount > 0 ? 1 : 0;
  } catch (e) {
    process.stderr.write(`webui_smoke: ${e.message}\n`);
    return 2;
  }
}

if (import.meta.url === `file://${process.argv[1]}`) process.exitCode = await main(process.argv.slice(2));
