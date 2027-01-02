// Pure model for File / HTML preview (architecture spec §8 item 6).
// Holds the single definition of the sandbox attribute tokens.
import { isLikelyBinary, hexDump } from "../kernel/classic.js";

// Per renderer, since each does something else with the bytes: a picture is the
// browser's to decode, a page becomes one string, text costs layout per line.
const PREVIEW_MAX_BYTES_PAGE = 8 * 1024 * 1024;
const PREVIEW_MAX_BYTES_TEXT = 4 * 1024 * 1024;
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
  avif: "image/avif",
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

export function previewMaxBytesFor(name) {
  return isHtmlName(name) || imageMimeFor(name) ? PREVIEW_MAX_BYTES_PAGE : PREVIEW_MAX_BYTES_TEXT;
}

// pullPreview reads what the preview shows of a file, through range(offset,
// length) -> {bytes, total}. A name that settles the renderer is one read; any
// other file is read as far as a hex dump goes first, so a large binary is not
// pulled whole to show 4 KiB of it. The length asked for is the cap, never a
// listing's size: the file may have grown since.
export async function pullPreview(name, range) {
  const cap = previewMaxBytesFor(name);
  if (isHtmlName(name) || imageMimeFor(name)) return range(0, cap);
  const head = await range(0, HEX_PREVIEW_MAX_BYTES);
  if (head.total <= head.bytes.length || isLikelyBinary(head.bytes)) return head;
  const rest = await range(HEX_PREVIEW_MAX_BYTES, Math.min(head.total, cap) - HEX_PREVIEW_MAX_BYTES);
  const bytes = new Uint8Array(head.bytes.length + rest.bytes.length);
  bytes.set(head.bytes, 0);
  bytes.set(rest.bytes, head.bytes.length);
  return { bytes, total: rest.total };
}

// missingNote says how much of the file is not on screen, "" when all of it is.
export function missingNote(shown, total, sizeText) {
  return shown < total ? `先頭 ${sizeText(shown)} を表示しています。残り ${sizeText(total - shown)} は Pull で取得できます。` : "";
}

// classifyResponse is classifyPreview for a page fetched over HTTP, where the
// server says what it is: /app may be HTML and /x.html may not.
export function classifyResponse(path, headers, bytes) {
  const h = (headers || []).find((p) => String(p[0]).toLowerCase() === "content-type");
  const ct = h ? String(h[1]).split(";")[0].trim().toLowerCase() : "";
  if (ct === "text/html" || ct === "application/xhtml+xml") return { ...classifyPreview("page.html", bytes), contentType: ct };
  const mime = ct.startsWith("image/") ? ct : "";
  if (mime) return { kind: "image", mime, bytes, contentType: ct };
  return { ...classifyPreview("page", bytes), contentType: ct };
}

// responseNotes: what the old page said under a fetched page.
export function responseNotes(res, view) {
  return [
    res.status >= 400 ? `HTTP ${res.status} ${res.statusText} — サーバーが返した内容を表示しています` : "",
    view.kind === "text" || view.kind === "binary" ? `HTML ではありません (${view.contentType || "Content-Type なし"})` : "",
    res.truncated ? "応答が 8 MiB の上限で切れています" : "",
  ].filter(Boolean);
}

export function pagePath(text) {
  const s = String(text || "").trim();
  return s.startsWith("/") ? s : `/${s}`;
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
