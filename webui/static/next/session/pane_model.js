// Preview / grid panes, without DOM (session inventory P1-P11).
//
// A pane is a throwaway xterm over a cowrite attach (harness.previewStart),
// independent of the shared terminal: it never takes the control seat and has
// no size authority, so peeking is always safe (old main.js:7601-7623).
import { cropDefault, repoLabelIn } from "../kernel/classic.js";
import { isLive, isPtyKind, isStreamKind } from "./terminal_model.js";

export const PREVIEW_KEY = "preview";
export const gridKey = (id) => `grid:${id}`;

// The grid's cells per page. Only the page on screen is attached: a cell
// starts its pane on mount and closes it on unmount.
export const GRID_PER_PAGE = 9;

// Pane terminals open at PANE_FONT_BASE and shrink by font size, not by a CSS
// transform: xterm maps the pointer through the cell size it measured at
// open, which a transform does not change, so selection drifted by 1/scale
// (old main.js:7842-7854). PANE_FONT_MIN only keeps it positive.
export const PANE_FONT_BASE = 13;
export const PANE_FONT_MIN = 1;

// fitFontSize: the font size that fits cols columns into avail px, given the
// cell width measured at PANE_FONT_BASE.
export function fitFontSize(baseCellW, cols, avail) {
  if (!(baseCellW > 0) || !(cols > 0) || !(avail > 0)) return PANE_FONT_BASE;
  return Math.max(PANE_FONT_MIN, Math.min(PANE_FONT_BASE, (PANE_FONT_BASE * avail) / (baseCellW * cols)));
}

// gridCellLabel: the id's first 8 hex and the repo's last path element, as
// tui/grid.go renderPane shows them; the full id and path go to the tooltip.
// (files.js:448 holds the old page's copy; kernel/classic.js does not list it.)
export function gridCellLabel(id, task, repoPaths) {
  const repo = (task && task.repoPath) || "";
  if (!repo) return { text: String(id).slice(0, 8), title: String(id) };
  return { text: `${String(id).slice(0, 8)} ${repoLabelIn(repo, repoPaths)}`, title: `${id} ${repo}` };
}

// initialCrop: a pane's display mode for one opening — the operator's last
// toggle in that overlay on this page, else crop on a narrow screen.
export function initialCrop(narrow, choice) {
  return cropDefault(narrow, choice);
}

// liveSessions: the snapshot's live sessions of either kind (a PTY session
// tiles as a terminal, a stream session as its transcript).
export function liveSessions(tasks) {
  return (tasks || []).filter((t) => (isPtyKind(t) || isStreamKind(t)) && isLive(t));
}

// gridIds picks the ids to tile from a candidate set: the live sessions in it,
// minus the excluded ones, in the order given (the snapshot's activity order
// from orderTasks — the JS copy of the activity time was dropped, IA D-1),
// deduplicated.
export function gridIds(ordered, inSet, excluded) {
  const ex = new Set(excluded || []);
  const seen = new Set();
  const ids = [];
  for (const t of ordered || []) {
    if (inSet && !inSet.has(t.id)) continue;
    if (ex.has(t.id) || seen.has(t.id)) continue;
    seen.add(t.id);
    ids.push(t.id);
  }
  return ids;
}

// gridPage: one page of the ids. A page past the end (cells were dismissed or
// excluded) is the last one. label counts every session, so nothing the page
// leaves out goes unsaid.
export function gridPage(ids, page) {
  const pages = Math.max(1, Math.ceil(ids.length / GRID_PER_PAGE));
  const at = Math.min(Math.max(0, page), pages - 1);
  const from = at * GRID_PER_PAGE;
  const shown = ids.slice(from, from + GRID_PER_PAGE);
  const label = pages > 1 ? `${from + 1}–${from + shown.length} / ${ids.length} session` : `${ids.length} session`;
  return { ids: shown, page: at, pages, label };
}

// gridSetLine: what an opening reports (old main.js:8394-8412). An empty set
// opens nothing and says why, with both counts.
export function gridSetLine(label, total, setSize) {
  if (total === 0) return `grid ${label}: no live session in this set (${setSize} task(s) in it)`;
  return `grid ${label}: ${total} session(s)` + (total > GRID_PER_PAGE ? `, ${GRID_PER_PAGE} per page` : "");
}

// pauseLabel: the ⏸ / ▶ toggle.
export const pauseLabel = (live) => (live ? { text: "⏸", title: "一時停止" } : { text: "▶", title: "再開" });

// cropLabel: the 表示 toggle names the mode it is in.
export const cropLabel = (crop) => (crop
  ? { text: "表示: 等倍", title: "等倍: 左下を切り出して表示 (スクロールで移動)。押すと全体を縮小表示" }
  : { text: "表示: 縮小", title: "縮小: 全体を幅に収める。押すと等倍で左下を切り出す" });
