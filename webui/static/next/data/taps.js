// Forward and Exec tap handle registry + command.contribute("data", ...) hooks.
import { harness } from "./bridge.js";
import { getState } from "../kernel/store.js";
import { echo } from "../kernel/command.js";
import { tapState } from "./slices.js";

const MAX_TAP_LINES = 200;
const forwardHandles = new Map();
const execHandles = new Map();

function publishTap(kind, id, lines, open) {
  const cur = tapState.get();
  const group = { ...cur[kind] };
  if (!open && (!lines || !lines.length)) delete group[id];
  else group[id] = { open, lines: lines.slice(-MAX_TAP_LINES) };
  tapState.set({ ...cur, [kind]: group });
}

export function tapOpen(id) {
  return forwardHandles.has(String(id));
}

export function execTapOpen(id) {
  return execHandles.has(String(id));
}

export function findForwardEntry(id) {
  const fwds = (getState().snap && getState().snap.forwards) || [];
  const f = fwds.find((x) => String(x.forward_id ?? x.forwardId) === String(id));
  return f ? { forward: f, wrap: null, button: null } : null;
}

export function findExecEntry(id) {
  const execs = (getState().snap && getState().snap.execs) || [];
  const e = execs.find((x) => String(x.exec_id ?? x.execId) === String(id));
  return e ? { exec: e, wrap: null, button: null } : null;
}

export function toggleForwardTap(f, _wrap, _btn, opts = {}) {
  const id = String(f.forward_id ?? f.forwardId ?? f);
  const existing = forwardHandles.get(id);
  if (existing) {
    try { existing.close(); } catch (_) { /* ignore */ }
    forwardHandles.delete(id);
    const prev = (tapState.get().forwards[id] && tapState.get().forwards[id].lines) || [];
    publishTap("forwards", id, prev, false);
    return false;
  }
  const lines = [];
  publishTap("forwards", id, lines, true);
  const handle = harness.forwardTap(
    Number(id),
    opts || {},
    (chunk) => {
      const text = String(chunk || "");
      for (const l of text.split("\n")) {
        if (!l) continue;
        lines.push(l);
        if (opts && opts.toEcho) echo(`[fwd #${id}] ${l}`);
      }
      publishTap("forwards", id, lines, true);
    },
    (reason) => {
      forwardHandles.delete(id);
      if (reason) lines.push(`(closed: ${reason})`);
      publishTap("forwards", id, lines, false);
    },
  );
  forwardHandles.set(id, handle);
  return true;
}

export function toggleExecTap(e, _wrap, _btn, opts = {}) {
  const id = String(e.exec_id ?? e.execId ?? e);
  const existing = execHandles.get(id);
  if (existing) {
    try { existing.close(); } catch (_) { /* ignore */ }
    execHandles.delete(id);
    const prev = (tapState.get().execs[id] && tapState.get().execs[id].lines) || [];
    publishTap("execs", id, prev, false);
    return false;
  }
  const lines = [];
  publishTap("execs", id, lines, true);
  const handle = harness.execTap(
    Number(id),
    opts || {},
    (chunk) => {
      const text = String(chunk || "");
      for (const l of text.split("\n")) {
        if (!l) continue;
        lines.push(l);
        if (opts && opts.toEcho) echo(`[exec #${id}] ${l}`);
      }
      publishTap("execs", id, lines, true);
    },
    (reason) => {
      execHandles.delete(id);
      if (reason) lines.push(`(closed: ${reason})`);
      publishTap("execs", id, lines, false);
    },
  );
  execHandles.set(id, handle);
  return true;
}
