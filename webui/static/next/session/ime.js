// An IME's committed text must not pile up in xterm's helper textarea.
//
// xterm.js reads what an IME committed as the textarea's tail from where the
// composition started. In the new UI the caret sits at 0 after every commit
// (measured in Chromium: value "私", selectionStart 0), so the next composition
// is inserted in FRONT of the old text and xterm reads the old tail instead of
// the new characters: 私 → 田 → 氏 came out as 私私私. Emptying the textarea
// once xterm has read the commit (it reads on the next tick) starts every
// composition from an empty textarea, wherever the caret is.
export const IME_CLEAR_AFTER_MS = 60;

export function keepImeTextareaEmpty(term) {
  const ta = term && term.textarea;
  if (!ta) return;
  ta.addEventListener("compositionend", () => {
    setTimeout(() => {
      // Not while a new composition has started in the meantime.
      if (!ta.__composing) ta.value = "";
    }, IME_CLEAR_AFTER_MS);
  });
  ta.addEventListener("compositionstart", () => { ta.__composing = true; });
  ta.addEventListener("compositionend", () => { ta.__composing = false; });
}
