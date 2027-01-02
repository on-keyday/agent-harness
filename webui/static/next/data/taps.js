// Forward and Exec tap handle registry + command.contribute("data", ...) hooks.
import { harness } from "./bridge.js";
import { getState } from "../kernel/store.js";
import { tapState } from "./slices.js";

const MAX_TAP_LINES = 2000;
const forwardHandles = new Map();
const execHandles = new Map();

function publishTap(kind, id, lines, open) {
  const cur = tapState.get();
  const group = { ...cur[kind] };
  if (!open && (!lines || !lines.length)) delete group[id];
  else group[id] = { open, lines };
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
  const f = fwds.find((x) => String(x.forward_id) === String(id));
  return f ? { forward: f, wrap: null, button: null } : null;
}

export function findExecEntry(id) {
  const execs = (getState().snap && getState().snap.execs) || [];
  const e = execs.find((x) => String(x.exec_id) === String(id));
  return e ? { exec: e, wrap: null, button: null } : null;
}

// toggleTap starts one tap, or stops it. start(onLines, onEnd) opens the
// subscription; lines arrive as a list, rendered in Go as `forward tap` prints
// them. Stopping it by hand takes its lines away; when it ends by itself they
// stay, with why it ended.
function toggleTap(kind, handles, id, start) {
  const existing = handles.get(id);
  if (existing) {
    handles.delete(id);
    existing.close();
    publishTap(kind, id, [], false);
    return false;
  }
  let lines = [];
  const add = (more, open) => {
    lines = [...lines, ...more].slice(-MAX_TAP_LINES);
    publishTap(kind, id, lines, open);
  };
  publishTap(kind, id, lines, true);
  const handle = start(
    (more) => { if (handles.has(id)) add(Array.from(more || []), true); },
    (reason) => {
      handles.delete(id);
      add([reason ? `-- tap ended: ${reason} --` : "-- tap ended --"], false);
    },
  );
  if (!handle) {
    add(["-- tap failed --"], false);
    return false;
  }
  handles.set(id, handle);
  return true;
}

export function toggleForwardTap(f, _wrap, _btn, opts = {}) {
  const o = { dir: opts.dir || "both", ...(opts.maxBytes ? { maxBytes: opts.maxBytes } : {}) };
  return toggleTap("forwards", forwardHandles, String(f.forward_id),
    (onLines, onEnd) => harness.forwardTap(f.forward_id, o, onLines, onEnd));
}

export function toggleExecTap(e, _wrap, _btn, opts = {}) {
  const o = { chan: opts.chan || "all", ...(opts.maxBytes ? { maxBytes: opts.maxBytes } : {}) };
  return toggleTap("execs", execHandles, String(e.exec_id),
    (onLines, onEnd) => harness.execTap(e.exec_id, o, onLines, onEnd));
}
