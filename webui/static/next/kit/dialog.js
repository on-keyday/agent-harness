// Dialog, and askConfirm / askText in place of window.confirm / prompt / alert
// (architecture spec §5).
//
// Dialog wraps a native <dialog> opened with showModal() — the one
// showModal() in next/ (kernel/ratchet_test.mjs). Its content is drawn only
// while open. The footer wraps: the old .picker-actions (style.css:1206) had
// no flex-wrap and pushed buttons out past the LEFT edge on a phone, where no
// scroll reaches. On a narrow screen every size is a full-width sheet.
// The close control is always the ✕ at the top right.
//
// Several open dialogs stack in the order they opened (the browser's top
// layer): Esc and the browser's back close the newest first, and closing one
// gives focus back to whatever had it when that dialog opened
// (kit/dialog_stack.js; architecture spec §17, A24).
import { useEffect, useRef, useState } from "preact/hooks";
import { isKey } from "./keys.js";
import { html } from "./html.js";
import { Button } from "./button.js";
import { dialogStack } from "./dialog_stack.js";

export const DIALOG_SIZES = ["sm", "md", "lg", "full"];

// onClose(reason): reason is "close" (✕), "cancel" (Esc), "backdrop", or
// "back" (the browser's back, or a route change, went past this dialog).
// dismissible: whether a backdrop tap closes it; off by default for a dialog
// with a form, where a stray tap would throw away what was typed.
export function Dialog({ open, onClose, title, size = "md", actions, form = false, dismissible, children }) {
  const ref = useRef(null);
  const token = useRef(0);
  const returnTo = useRef(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const backdrop = dismissible === undefined ? !form : dismissible;

  // Leaving the open state, by closing or by being removed while open (the
  // askConfirm / askText dialogs are removed when settled): release the
  // history entry and put focus back.
  const release = () => {
    if (token.current) { dialogStack().closed(token.current); token.current = 0; }
    const t = returnTo.current;
    returnTo.current = null;
    if (t) restoreFocus(t);
  };

  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) {
      returnTo.current = globalThis.document ? document.activeElement : null;
      d.showModal();
      token.current = dialogStack().opened(() => {
        token.current = 0; // history already went past it
        if (onCloseRef.current) onCloseRef.current("back");
      });
    }
    if (!open && d.open) {
      d.close();
      release();
    }
  }, [open]);
  useEffect(() => () => { if (token.current) release(); }, []);

  const close = (reason) => { if (onClose) onClose(reason); };
  return html`<dialog ref=${ref} class=${`kit-dialog kit-dialog-${size}`}
      onCancel=${(e) => { e.preventDefault(); close("cancel"); }}
      onClick=${(e) => { if (backdrop && e.target === ref.current) close("backdrop"); }}>
    ${open ? html`<div class="kit-dialog-frame">
      <header class="kit-dialog-head">
        <h2 class="kit-dialog-title">${title}</h2>
        <${Button} variant="ghost" size="sm" title="閉じる" onClick=${() => close("close")}>✕<//>
      </header>
      <div class="kit-dialog-body">${children}</div>
      ${actions && actions.length ? html`<footer class="kit-dialog-foot">${actions}</footer>` : null}
    </div>` : null}
  </dialog>`;
}

// restoreFocus gives focus back to t after a dialog closes. One task later:
// when the dialog is removed while open (a settled askConfirm), Preact runs
// this cleanup before it takes the node out, while that dialog is still the
// top modal and everything under it is inert.
function restoreFocus(t) {
  setTimeout(() => { if (t.isConnected && typeof t.focus === "function") t.focus(); }, 0);
}

// The queue askConfirm / askText feed and DialogHost draws, one at a time.
let queue = [];
const subs = new Set();
function publish() { for (const fn of [...subs]) fn(queue); }
function enqueue(item) { queue = [...queue, item]; publish(); }
function settle(item, value) {
  queue = queue.filter((q) => q !== item);
  publish();
  item.resolve(value);
}

// askConfirm({title, message, danger, confirmLabel}) → Promise<boolean>.
export function askConfirm(opts) {
  return new Promise((resolve) => enqueue({ kind: "confirm", opts, resolve }));
}

// askText({title, message, defaultValue, placeholder, validate}) →
// Promise<string | null>. validate(value) answers an error text or "".
// With check: {label}, a checkbox is drawn under the input and the answer is
// {value, checked} (still null when dismissed).
export function askText(opts) {
  return new Promise((resolve) => enqueue({ kind: "text", opts, resolve }));
}

// DialogHost: the shell draws exactly one.
export function DialogHost() {
  const [q, setQ] = useState(queue);
  useEffect(() => { subs.add(setQ); return () => subs.delete(setQ); }, []);
  const cur = q[0];
  if (!cur) return null;
  return cur.kind === "confirm"
    ? html`<${ConfirmDialog} key=${q.length} item=${cur} />`
    : html`<${TextDialog} key=${q.length} item=${cur} />`;
}

function ConfirmDialog({ item }) {
  const o = item.opts || {};
  return html`<${Dialog} open size="sm" title=${o.title || "確認"} onClose=${() => settle(item, false)}
      actions=${[
        html`<${Button} key="no" onClick=${() => settle(item, false)}>${o.cancelLabel || "キャンセル"}<//>`,
        html`<${Button} key="yes" variant=${o.danger ? "danger" : "primary"} onClick=${() => settle(item, true)}>${o.confirmLabel || "OK"}<//>`,
      ]}>
    <p class="kit-dialog-message">${o.message || ""}</p>
  <//>`;
}

function TextDialog({ item }) {
  const o = item.opts || {};
  const [value, setValue] = useState(o.defaultValue || "");
  const [checked, setChecked] = useState(false);
  const error = o.validate ? o.validate(value) : "";
  const ok = () => { if (!error) settle(item, o.check ? { value, checked } : value); };
  return html`<${Dialog} open form size="sm" title=${o.title || "入力"} onClose=${() => settle(item, null)}
      actions=${[
        html`<${Button} key="no" onClick=${() => settle(item, null)}>${o.cancelLabel || "キャンセル"}<//>`,
        html`<${Button} key="yes" variant="primary" disabled=${!!error} onClick=${ok}>${o.confirmLabel || "OK"}<//>`,
      ]}>
    ${o.message ? html`<p class="kit-dialog-message">${o.message}</p>` : null}
    <input class="kit-input" value=${value} placeholder=${o.placeholder || ""} autofocus
      onInput=${(e) => setValue(e.currentTarget.value)}
      onKeyDown=${(e) => { if (isKey(e)) { e.preventDefault(); ok(); } }} />
    ${o.check ? html`<label class="kit-dialog-message">
      <input type="checkbox" checked=${checked} onChange=${(e) => setChecked(e.currentTarget.checked)} />
      ${" "}${o.check.label}</label>` : null}
    ${error ? html`<p class="kit-field-error">${error}</p>` : null}
  <//>`;
}
