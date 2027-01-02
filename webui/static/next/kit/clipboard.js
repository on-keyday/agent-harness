// Copying text, over plain http too (architecture spec §8 item 3; ported from
// the old page's writeClipboardText / selectNodeText, main.js:4090-4126).
//
// navigator.clipboard needs a secure context, which the plain-ws deployment is
// not. The fallback is execCommand("copy") on a temporary <textarea> — kept on
// screen with opacity 0, because an off-screen one makes the copy a no-op on
// some mobile browsers. That textarea is the one element next/ creates by hand
// (kernel/ratchet_test.mjs allows exactly this one): execCommand copies the
// current selection, so the text must sit in a fresh, selected element at the
// moment of the copy.
//
// The only navigator.clipboard in next/ is here (ratchet_test.mjs).
// An image cannot be copied this way: only the async Clipboard API carries
// blobs, which needs https.

// writeText answers true when the text reached the clipboard.
export async function writeText(text, env = globalThis) {
  const nav = env.navigator;
  if (nav && nav.clipboard && env.isSecureContext) {
    try { await nav.clipboard.writeText(text); return true; } catch (_) { /* fall through */ }
  }
  try {
    const doc = env.document;
    const ta = doc.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.top = "0";
    ta.style.left = "0";
    ta.style.opacity = "0";
    doc.body.appendChild(ta);
    ta.focus();
    ta.select();
    ta.setSelectionRange(0, ta.value.length);
    const ok = doc.execCommand("copy");
    doc.body.removeChild(ta);
    return !!ok;
  } catch (_) {
    return false;
  }
}

// writeImage answers true when the picture reached the clipboard: https only, and
// only the types the browser takes.
export async function writeImage(blob, env = globalThis) {
  try {
    if (!env.isSecureContext) return false;
    await env.navigator.clipboard.write([new env.ClipboardItem({ [blob.type]: blob })]);
    return true;
  } catch (_) {
    return false;
  }
}

// selectNodeText selects a node's text so the operator can copy it by hand —
// the last resort when even execCommand is refused.
export function selectNodeText(node, env = globalThis) {
  const sel = env.getSelection ? env.getSelection() : null;
  if (!sel) return;
  const range = env.document.createRange();
  range.selectNodeContents(node);
  sel.removeAllRanges();
  sel.addRange(range);
}
