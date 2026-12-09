// Pure model for File / HTML preview (architecture spec §8 item 6).
// Holds the single definition of the sandbox attribute tokens.
import { isLikelyBinary, hexDump } from "../kernel/classic.js";

export const PREVIEW_MAX_BYTES = 2 * 1024 * 1024;
export const HEX_PREVIEW_MAX_BYTES = 4 * 1024;

// Exact sandbox tokens ported from webui/static/main.js:2507-2508.
// allow-same-origin intentionally appears in neither list.
export const PREVIEW_SANDBOX_BASE = "allow-scripts allow-forms allow-pointer-lock";
export const PREVIEW_SANDBOX_INTERRUPTING = "allow-modals allow-popups allow-downloads";

export function sandboxAttr(allowInterrupting = false) {
  return allowInterrupting
    ? `${PREVIEW_SANDBOX_BASE} ${PREVIEW_SANDBOX_INTERRUPTING}`
    : PREVIEW_SANDBOX_BASE;
}

const IMAGE_MIME = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  svg: "image/svg+xml",
  bmp: "image/bmp",
  ico: "image/x-icon",
};

export function fileExt(name) {
  const base = String(name || "").split("/").pop() || "";
  const dot = base.lastIndexOf(".");
  return dot > 0 ? base.slice(dot + 1).toLowerCase() : "";
}

export function imageMimeFor(name) {
  return IMAGE_MIME[fileExt(name)] || "";
}

export function isHtmlName(name) {
  const ext = fileExt(name);
  return ext === "html" || ext === "htm";
}

export function classifyPreview(name, bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes || 0);
  const mime = imageMimeFor(name);
  if (mime) return { kind: "image", mime, bytes: u8 };
  if (isLikelyBinary(u8)) {
    return { kind: "binary", hex: hexDump(u8, HEX_PREVIEW_MAX_BYTES), bytes: u8 };
  }
  const text = new TextDecoder("utf-8", { fatal: false }).decode(u8);
  if (isHtmlName(name)) return { kind: "html", text, bytes: u8 };
  return { kind: "text", text, bytes: u8 };
}

export function parsePinTarget(raw) {
  const s = String(raw || "").trim();
  if (!s) return null;
  let host = "127.0.0.1";
  let portStr = s;
  const idx = s.lastIndexOf(":");
  if (idx >= 0) {
    host = s.slice(0, idx).replace(/^\[|\]$/g, "") || "127.0.0.1";
    portStr = s.slice(idx + 1);
  }
  if (!/^\d+$/.test(portStr)) return null;
  const port = Number(portStr);
  if (port < 1 || port > 65535) return null;
  const origin = host.includes(":") ? `http://[${host}]:${port}` : `http://${host}:${port}`;
  return { host, port, origin };
}
