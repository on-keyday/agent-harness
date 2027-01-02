// The open raw connections. They live here, not in the view: each one is a
// forward registered on the server, so leaving the 接続 screen must not drop
// the only thing that can show or close it.
import { claimKeyed } from "../kernel/hooks.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { rawState } from "./slices.js";
import { newRawPane, rawAppend } from "./conns_model.js";

let nextSeq = 1;
const release = new Map(); // key -> drop its two hooks

const find = (key) => rawState.get().panes.find((p) => p.key === key) || null;
// A pane is changed in place and the list republished: a busy port delivers
// many small chunks, and copying the kept bytes for each would not keep up.
function publish(active = rawState.get().active, panes = rawState.get().panes) {
  rawState.set({ panes: [...panes], active });
}
function note(key, over) {
  const p = find(key);
  if (!p) return;
  Object.assign(p, over);
  publish();
}
// The registration appears in, or leaves, the forward list.
const relist = () => { invoke("refreshSnapshot").catch(() => {}); };

export function rawSelect(key) { publish(key); }

// rawConnect shows the pane before the open resolves, so a connect that hangs
// can be given up with ×: rawClose(key) supersedes the open.
export async function rawConnect({ task, host, port, onHost }) {
  const key = `raw:${nextSeq++}`;
  const u1 = claimKeyed("harness_rawData", key, (_k, arr) => {
    const p = find(key);
    if (!p) return;
    rawAppend(p, new Uint8Array(arr || 0));
    publish();
  });
  const u2 = claimKeyed("harness_rawClosed", key, (_k, reason) => {
    note(key, { open: false, note: reason || "closed" });
    relist();
  });
  release.set(key, () => { u1(); u2(); });
  publish(key, [...rawState.get().panes, newRawPane({ key, task, host, port, onHost })]);
  try {
    await harness.rawOpen(key, task, host, port, onHost);
    note(key, { open: true, note: "" });
    relist();
  } catch (e) {
    note(key, { open: false, note: `接続失敗: ${e.message || e}` });
  }
}

// rawClose ends the connection and keeps what it received on screen; rawDrop
// takes the pane away too.
export async function rawClose(key) {
  await harness.rawClose(key);
  note(key, { open: false, note: "こちらから切断" });
  relist();
}

export async function rawDrop(key) {
  try { await harness.rawClose(key); } catch (_) { /* gone already */ }
  const un = release.get(key);
  if (un) { un(); release.delete(key); }
  const panes = rawState.get().panes.filter((p) => p.key !== key);
  const { active } = rawState.get();
  publish(active === key ? (panes[0] ? panes[0].key : "") : active, panes);
  relist();
}

export async function rawSendBytes(key, bytes) {
  await harness.rawSend(key, bytes);
  const p = find(key);
  if (p) note(key, { sent: p.sent + bytes.length });
}

// spec is httpRequestSpec's: headers one per line and the body a string, which
// is all the bridge reads (httpSpecFromJS).
export async function rawSendRequest(key, spec) {
  const n = await harness.rawSendHTTP(key, spec);
  const p = find(key);
  if (p) note(key, { sent: p.sent + n });
}
