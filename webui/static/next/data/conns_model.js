// Pure model for Conns, Forwards, Execs, Watchers, and Raw TCP/HTTP client.
import { hexDump, watcherWaitsFor } from "../kernel/classic.js";

// The three rows read the names the bridge sends (cli.ForwardSnapshotRow,
// cli.ExecSnapshotRow, the snapshot's idle_watchers); structure_test.mjs (F1)
// holds every name read here against the Go source.

const taskShortOf = (row) => (row.task ? row.task.slice(0, 8) : "-");

// ageLabel: whole seconds since a unix-ms time, "-" when there is none.
export function ageLabel(ms, now) {
  return ms ? `${Math.max(0, Math.round((now - ms) / 1000))}s` : "-";
}

export function formatForwardSummary(f) {
  return {
    id: f.forward_id,
    title: `#${f.forward_id} ${f.dir || ""} ${f.spec || ""}`.replace(/ +/g, " ").trim(),
    taskShort: taskShortOf(f),
    // "task" (the runner's end is where the task's agent runs) or "host" (the
    // runner's host); the traffic line carries it too.
    place: f.place || "",
    meta: [f.origin, f.traffic].filter(Boolean),
    confirm: `Forward #${f.forward_id} (${f.spec || "-"}、task ${taskShortOf(f)}) を終了しますか?`,
  };
}

export function formatExecSummary(e, now = Date.now()) {
  const command = [e.command, e.action].filter(Boolean).join("  ");
  return {
    id: e.exec_id,
    title: `#${e.exec_id}`,
    command,
    taskShort: taskShortOf(e),
    // "task" (where the task's agent runs) or "host" (the runner's host).
    place: e.place || "",
    meta: [ageLabel(e.started_unix_ms, now), e.origin, e.traffic].filter(Boolean),
    // The registry is shared: the row may be somebody else's build.
    confirm: `Exec #${e.exec_id} (${command.slice(0, 200) || "-"}、task ${taskShortOf(e)}) を終了しますか?`,
  };
}

export function formatWatcherSummary(w, now = Date.now()) {
  const verb = w.condition === "progress" ? "await-progress" : "await-idle";
  return {
    id: w.watcher_id,
    title: `#${w.watcher_id} ${taskShortOf(w)}`,
    waitsFor: watcherWaitsFor(w),
    meta: [w.sink === "board" ? `board ${w.topic}` : w.sink, ageLabel(w.armed_unix_ms, now), w.by ? `by ${w.by}` : ""].filter(Boolean),
    confirm: `${verb} の watcher #${w.watcher_id} (task ${taskShortOf(w)}) を解除しますか?`,
  };
}

// ---- raw connections

export const RAW_HEAD_KEEP_BYTES = 32 * 1024;
export const RAW_RING_BYTES = 256 * 1024;

export function newRawPane({ key, task, host, port, onHost }) {
  return {
    key, label: `${String(task).slice(0, 8)} ${host}:${port}${onHost ? " (host)" : ""}`,
    head: [], tail: [], elided: 0, received: 0, sent: 0, open: false, note: "接続中…",
  };
}

const sizeOf = (chunks) => chunks.reduce((n, c) => n + c.length, 0);

// rawAppend keeps the first 32 KiB for good and the newest of the rest: what
// arrives first is the status line and the headers, and a ring of only the
// newest lost exactly that.
export function rawAppend(p, bytes) {
  p.received += bytes.length;
  const room = RAW_HEAD_KEEP_BYTES - sizeOf(p.head);
  if (room > 0) {
    p.head.push(bytes.subarray(0, room));
    bytes = bytes.subarray(room);
  }
  if (!bytes.length) return;
  p.tail.push(bytes);
  let total = sizeOf(p.tail);
  while (total > RAW_RING_BYTES - RAW_HEAD_KEEP_BYTES && p.tail.length > 1) {
    const gone = p.tail.shift();
    total -= gone.length;
    p.elided += gone.length;
  }
}

export function rawCounters(p) {
  return `${p.open ? "● open" : "○ closed"}  in ${p.received}B / out ${p.sent}B${p.note ? `  ${p.note}` : ""}`;
}

// formatRawPane is what the pane shows, the dropped middle said out loud. Text
// keeps newlines and tabs; any other control byte reads ".".
export function formatRawPane(p, hexMode = false) {
  const gap = p.elided ? [new TextEncoder().encode(`\n… ${p.elided} bytes elided …\n`)] : [];
  const parts = [...p.head, ...gap, ...p.tail];
  const all = new Uint8Array(sizeOf(parts));
  let off = 0;
  for (const c of parts) { all.set(c, off); off += c.length; }
  if (hexMode) return hexDump(all, all.length);
  return new TextDecoder("utf-8", { fatal: false }).decode(all)
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/g, ".");
}

export const HTTP_METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"];

// httpRequestSpec is the {method, path, headers, body} the bridge builds a
// request from: strings only. A list of pairs or a byte array is read as
// nothing there, and the request went out without its headers and body.
export function httpRequestSpec({ method, path, headers, body }) {
  return { method: method || "GET", path: path || "/", headers: String(headers || ""), body: String(body || "") };
}

// rawTarget reads the three fields Connect and the page preview share; null
// when they do not name a target.
export function rawTarget(task, host, port) {
  const h = String(host || "").trim();
  const n = /^\d+$/.test(String(port).trim()) ? Number(port) : 0;
  return task && h && n > 0 && n < 65536 ? { task, host: h, port: n } : null;
}

export function parseRawHexInput(text) {
  const cleaned = String(text || "").replace(/\s+/g, "");
  if (cleaned.length === 0) return new Uint8Array(0);
  if (cleaned.length % 2 !== 0 || !/^[0-9a-fA-F]+$/.test(cleaned)) {
    throw new Error("hex 入力は偶数桁の 16 進数で指定してください");
  }
  const out = new Uint8Array(cleaned.length / 2);
  for (let i = 0; i < out.length; i++) {
    out[i] = parseInt(cleaned.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

export function encodeRawTextInput(text, newlineMode = "lf") {
  const suffix = newlineMode === "crlf" ? "\r\n" : newlineMode === "lf" ? "\n" : "";
  return new TextEncoder().encode(String(text || "") + suffix);
}
