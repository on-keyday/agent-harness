// A key pressed while an IME is composing belongs to the IME, not to the page:
// the Enter that confirms a conversion, the Esc that cancels one. Acting on it
// sends or closes before the text is committed, so the tail of what was typed
// is lost (measured by the operator: "あとwebi" arrived for "あとwebui").
// keyCode 229 covers browsers that report isComposing false on that keydown.
export const isImeKey = (e) => !!e.isComposing || e.keyCode === 229;

// True for a real press of `key` (default Enter), never one an IME is using.
export const isKey = (e, key = "Enter") => e.key === key && !isImeKey(e);
