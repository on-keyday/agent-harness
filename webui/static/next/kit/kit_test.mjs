// The kit's DOM-free parts: the clipboard fallback (architecture spec §8 item
// 3) and the badge tones.
import { test } from "node:test";
import assert from "node:assert/strict";
import { writeText } from "./clipboard.js";
import { badgeTone } from "./tone.js";
import { isKey, isImeKey } from "./keys.js";
import { refreshLabel } from "./refresh_label.js";
import { pushNotice, getNotices, activateNotice, dismissNotice } from "./notice.js";

test("a notice with onClick: a tap runs it and dismisses; without onClick it is not tappable", () => {
  let tapped = 0;
  const a = pushNotice({ level: "info", text: "通知が来た", onClick: () => tapped++ });
  const b = pushNotice({ level: "info", text: "ただの notice" });
  assert.equal(activateNotice(b), false, "no onClick: nothing to activate");
  assert.ok(getNotices().some((n) => n.id === b), "and it stays");
  assert.equal(activateNotice(a), true);
  assert.equal(tapped, 1);
  assert.ok(!getNotices().some((n) => n.id === a), "a tap dismisses it");
  assert.equal(activateNotice(a), false, "a dismissed notice cannot be tapped again");
  dismissNotice(b);
});

function fakeEnv({ secure, clipboardOk = true, execOk = true }) {
  const log = [];
  const ta = { style: {}, value: "", setAttribute() {}, focus() {}, select() {}, setSelectionRange() {} };
  return {
    log,
    isSecureContext: secure,
    navigator: { clipboard: { writeText: async (t) => { log.push(["api", t]); if (!clipboardOk) throw new Error("denied"); } } },
    document: {
      createElement: (tag) => { log.push(["create", tag]); return ta; },
      body: { appendChild: () => log.push(["append"]), removeChild: () => log.push(["remove"]) },
      execCommand: (c) => { log.push(["exec", c, ta.value]); if (execOk === "throw") throw new Error("x"); return execOk; },
    },
  };
}

test("over plain http the copy goes through execCommand on an on-screen textarea", async () => {
  const env = fakeEnv({ secure: false });
  assert.equal(await writeText("abc", env), true);
  assert.ok(!env.log.some((l) => l[0] === "api"), "navigator.clipboard is not used outside a secure context");
  assert.deepEqual(env.log.find((l) => l[0] === "exec"), ["exec", "copy", "abc"]);
  assert.ok(env.log.some((l) => l[0] === "remove"), "the textarea is removed again");
});

test("in a secure context the Clipboard API is used; its failure falls back", async () => {
  const ok = fakeEnv({ secure: true });
  assert.equal(await writeText("abc", ok), true);
  assert.deepEqual(ok.log, [["api", "abc"]]);
  const denied = fakeEnv({ secure: true, clipboardOk: false });
  assert.equal(await writeText("abc", denied), true);
  assert.ok(denied.log.some((l) => l[0] === "exec"));
});

test("a refused execCommand answers false (the caller then selects the text)", async () => {
  assert.equal(await writeText("abc", fakeEnv({ secure: false, execOk: false })), false);
  assert.equal(await writeText("abc", fakeEnv({ secure: false, execOk: "throw" })), false);
});

test("badgeTone: status names map to the old page's status colours", () => {
  assert.equal(badgeTone("Running"), "running");
  assert.equal(badgeTone("Detached"), "detached");
  assert.equal(badgeTone("Failed"), "failed");
  assert.equal(badgeTone("Succeeded"), "muted");
  assert.equal(badgeTone("Queued"), "other");
  assert.equal(badgeTone("warn"), "warn");
});

test("refreshLabel: idle, busy, and done with the time the request finished", () => {
  const at = new Date(2026, 11, 9, 7, 5, 3).getTime();
  assert.equal(refreshLabel("idle", 0), "↻ 更新");
  assert.equal(refreshLabel("busy", 0), "更新中…");
  assert.equal(refreshLabel("done", at), "✓ 07:05:03");
});

test("a key an IME is using is not a key press (Enter confirming a conversion must not send)", () => {
  assert.equal(isKey({ key: "Enter" }), true);
  assert.equal(isKey({ key: "Enter", isComposing: true }), false, "composing: the IME's Enter");
  assert.equal(isKey({ key: "Enter", keyCode: 229 }), false, "keyCode 229: isComposing already false on that keydown");
  assert.equal(isKey({ key: "Escape", isComposing: true }, "Escape"), false);
  assert.equal(isKey({ key: "Escape" }, "Escape"), true);
  assert.equal(isKey({ key: "a" }), false);
  assert.equal(isImeKey({ keyCode: 229 }), true);
});

test("no input handler in the new UI reads Enter without asking whether an IME owns it", async () => {
  const { readdirSync, readFileSync, statSync } = await import("node:fs");
  const { join, dirname } = await import("node:path");
  const { fileURLToPath } = await import("node:url");
  const root = join(dirname(fileURLToPath(import.meta.url)), "..");
  const bad = [];
  const walk = (d) => { for (const n of readdirSync(d)) {
    const p = join(d, n);
    if (statSync(p).isDirectory()) { if (n !== "vendor") walk(p); continue; }
    if (!p.endsWith(".js") || p.endsWith("keys.js")) continue;
    readFileSync(p, "utf8").split("\n").forEach((l, i) => { if (/\.key\s*===\s*"(Enter|Escape)"/.test(l)) bad.push(`${p}:${i + 1}`); });
  } };
  walk(root);
  assert.deepEqual(bad, [], "use isKey(e) from kit/keys.js");
});
