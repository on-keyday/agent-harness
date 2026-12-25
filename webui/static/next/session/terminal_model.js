// The shared terminal's rules, without DOM (architecture spec §8 item 1).
//
// The browser holds ONE xterm for the session it drives. Go keeps a single
// writer (cli/open_interactive_wasm.go: the singleton and interactiveGen);
// this side keeps the matching rules:
//   - every attach goes through runAttach, which advances the epoch BEFORE the
//     attach starts. A close notice that was waiting on a snapshot compares the
//     epoch it captured and stays silent if an attach happened meanwhile
//     (old main.js:5095-5131, 7057, 7241). The old page had two resume paths
//     that skipped this (session inventory T8); here there is one path;
//   - a resize goes to the PTY only when the grid changed: identical resizes
//     during the soft keyboard's animation flooded the stream until it froze
//     (old main.js:4965-4973, 5263-5271);
//   - the touch keys' bytes (old main.js:5146-5248).
import { interactiveClosedNotice } from "../kernel/classic.js";

// createAttachGate: epoch() is the current attach generation; runAttach(start)
// advances it, then runs start(epoch) and answers its result. current(e) says
// whether e is still the latest.
export function createAttachGate() {
  let epoch = 0;
  return {
    epoch: () => epoch,
    current: (e) => e === epoch,
    async runAttach(start) {
      epoch += 1;
      return start(epoch);
    },
  };
}

// createResizeGate: send(cols, rows) answers true when the grid differs from
// the last one sent (and records it). A non-positive size is never sent: fit
// reads a display:none terminal as NaN / 0.
export function createResizeGate() {
  let last = { cols: 0, rows: 0 };
  return {
    send(cols, rows) {
      if (!(cols > 0 && rows > 0)) return false;
      if (cols === last.cols && rows === last.rows) return false;
      last = { cols, rows };
      return true;
    },
    // forget: the next send goes out even at the same size — a fresh attach
    // must tell its new PTY the size.
    forget() { last = { cols: 0, rows: 0 }; },
  };
}

// The special keys' base sequences (xterm's).
export const KEY_BASE = {
  esc: "\x1b",
  tab: "\t",
  enter: "\r",
  up: "\x1b[A",
  down: "\x1b[B",
  left: "\x1b[D",
  right: "\x1b[C",
};

// keySequence is what a special key sends under the armed modifiers:
// Shift+Tab is BackTab (ESC [ Z); Esc and the other Tabs carry no modifier;
// an arrow with modifiers is CSI 1;<1+shift+4*ctrl><letter>.
export function keySequence(key, mods) {
  const base = KEY_BASE[key];
  if (!base) return null;
  if (key === "tab" && mods.shift && !mods.ctrl) return "\x1b[Z";
  if (key === "esc" || key === "tab" || key === "enter") return base;
  const m = /^\x1b\[([A-Z])$/.exec(base);
  if (!m) return base;
  const v = 1 + (mods.shift ? 1 : 0) + (mods.ctrl ? 4 : 0);
  return v === 1 ? base : `\x1b[1;${v}${m[1]}`;
}

// typedWithMods applies an armed Ctrl to one typed character: a letter in
// 0x40..0x7e becomes its control code. Answers {data, usedCtrl}. Shift is the
// OS keyboard's own business for typed characters.
export function typedWithMods(data, mods) {
  if (mods.ctrl && data.length === 1) {
    const c = data.charCodeAt(0);
    if (c >= 0x40 && c <= 0x7e) return { data: String.fromCharCode(c & 0x1f), usedCtrl: true };
  }
  return { data, usedCtrl: false };
}

// The touch-key row, top to bottom (old index.html:596-609): modifiers, keys,
// and the three that scroll xterm's own scrollback (never sent to the PTY).
export const TOUCH_KEYS = [
  { mod: "ctrl", label: "Ctrl" },
  { mod: "shift", label: "Shift" },
  { key: "esc", label: "Esc" },
  { key: "tab", label: "Tab" },
  { key: "enter", label: "⏎" },
  { key: "up", label: "↑" },
  { key: "down", label: "↓" },
  { key: "left", label: "←" },
  { key: "right", label: "→" },
  { scroll: "pageup", label: "⇞", title: "scroll up" },
  { scroll: "pagedown", label: "⇟", title: "scroll down" },
  { scroll: "bottom", label: "⤓", title: "jump to bottom (live)" },
];

// closedNotice is what the page says when the attached session's stream
// closed from the far side. reason is the runner's End frame ("" if none);
// task is the task a snapshot read afterwards, null when gone, or undefined
// when the snapshot itself failed — almost always because the connection
// dropped, in which case the page offers a reattach and re-checks after the
// reconnect (old main.js:5117-5127).
export function closedNotice(reason, task) {
  if (task === undefined && !reason) {
    return { kind: "接続が切れました (復帰後に再アタッチできます)", reattachable: true, ended: false };
  }
  return interactiveClosedNotice(reason, task === undefined ? null : task);
}

// isPtyKind / isStreamKind mirror protocol.IsPTYKind / the stream kind
// (old main.js:358-366): two kinds are sessions, one drives a terminal.
export const isPtyKind = (t) => !!t && (t.kind === "Interactive" || t.kind === "Oneshot");
export const isStreamKind = (t) => !!t && t.kind === "Stream";
export const isLive = (t) => !!t && (t.status === "Running" || t.status === "Detached");

// liveSessions: every session that can be opened now, terminals and chats.
export const liveSessions = (tasks) => (tasks || []).filter((t) => isLive(t) && (isPtyKind(t) || isStreamKind(t)));

// emptyOffer: what the terminal screen offers while nothing is attached. all is
// live in the given order of ids, a session the order does not name last; rows
// is its first three terminals.
export function emptyOffer(live, order) {
  const at = new Map(order.map((id, i) => [id, i]));
  const rank = (t) => at.get(t.id) ?? order.length;
  const all = [...live].sort((a, b) => rank(a) - rank(b));
  return { all, rows: all.filter(isPtyKind).slice(0, 3) };
}
