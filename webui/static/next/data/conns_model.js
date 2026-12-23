// Pure model for Conns, Forwards, Execs, Watchers, and Raw TCP/HTTP client.
import { hexDump, watcherWaitsFor } from "../kernel/classic.js";

export function formatForwardSummary(f) {
  const id = f.forward_id ?? f.forwardId ?? "";
  return {
    id,
    title: `#${id} ${f.spec || ""}`.trim(),
    // "task" (the runner's end is where the task's agent runs) or "host" (the
    // runner's host); the traffic line carries it too.
    place: f.place || "",
    meta: [f.traffic, f.counters].filter(Boolean),
  };
}

export function formatExecSummary(e) {
  const id = e.exec_id ?? e.execId ?? "";
  return {
    id,
    title: `#${id} ${e.command || e.argvText || ""}`.trim(),
    taskShort: String(e.task_id || e.taskId || "").slice(0, 8),
    // "task" (where the task's agent runs) or "host" (the runner's host).
    place: e.place || "",
  };
}

export function formatWatcherSummary(w) {
  const id = w.watcher_id ?? w.watcherId ?? "";
  const taskShort = String(w.task_id || w.taskId || "").slice(0, 8);
  return {
    id,
    title: `#${id} ${taskShort}`,
    waitsFor: watcherWaitsFor(w),
    sink: w.sink || "",
  };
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

export function formatRawChunks(chunks, hexMode = false) {
  let total = 0;
  for (const c of chunks || []) total += c.length;
  const merged = new Uint8Array(total);
  let off = 0;
  for (const c of chunks || []) { merged.set(c, off); off += c.length; }
  if (hexMode) return hexDump(merged, 64 * 1024);
  return new TextDecoder("utf-8", { fatal: false }).decode(merged);
}

export function parseHttpHeaders(text) {
  const out = [];
  for (const raw of String(text || "").split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const idx = line.indexOf(":");
    if (idx <= 0) continue;
    out.push([line.slice(0, idx).trim(), line.slice(idx + 1).trim()]);
  }
  return out;
}
