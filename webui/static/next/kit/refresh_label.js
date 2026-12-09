// The text of RefreshButton (button.js), apart from the component so a DOM-free test can read it.
export const REFRESH_MIN_BUSY_MS = 450;
export const REFRESH_DONE_SHOW_MS = 4000;

export function refreshLabel(phase, doneAt) {
  if (phase === "busy") return "更新中…";
  if (phase === "done") {
    const d = new Date(doneAt);
    const p = (n) => String(n).padStart(2, "0");
    return `✓ ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
  }
  return "↻ 更新";
}
