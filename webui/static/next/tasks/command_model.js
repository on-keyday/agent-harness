// The command screen's model (tasks:H1, IA §8.5 K1-K7): what a pasted text
// becomes before it runs, and the output split into one block per run. No DOM, no Preact.
//
// The verbs themselves are not here: a line runs through the classic
// runVerbCommand with the kernel's ctx (kernel/command.js), the same dispatch
// the old page and cmd_test.mjs use.

// K4: the shell constructs this box does not run. A line is a verb and its
// arguments, not a shell pipeline: `ls | jq` reached ls with "|" and "jq" as
// arguments (tokenize, cmdline.js:61-84, knows only quotes and backslash).
const SHELL_OPS = ["|", ">", "<", "&", ";", "$(", "`"];

// shellToken: the first shell construct outside quotes, or "".
export function shellToken(line) {
  let quote = "";
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (ch === "\\" && quote !== "'") { i++; continue; }
    if (quote) { if (ch === quote) quote = ""; continue; }
    if (ch === "'" || ch === '"') { quote = ch; continue; }
    for (const op of SHELL_OPS) if (line.startsWith(op, i)) return op;
  }
  return "";
}

// K1: a leading `harness-cli` is what agents print; the box runs the verb
// after it.
export function stripCli(line) {
  const m = /^\s*harness-cli(\s+|$)/.exec(line);
  return m ? { line: line.slice(m[0].length).trim(), stripped: true } : { line: line.trim(), stripped: false };
}

// squeeze: runs of white space outside quotes become one space; inside quotes
// they are part of the argument.
function squeeze(line) {
  return line.replace(/\\.|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\s+/g, (m) => (/^\s/.test(m) ? " " : m));
}

// parsePaste (K3): a pasted text → the commands it holds. A trailing "\" joins
// a line to the next (a shell continuation); every other line break starts a
// new command. Blank lines and `#` comment lines are dropped.
export function parsePaste(text) {
  const physical = String(text || "").replace(/\r\n?/g, "\n").split("\n");
  const logical = [];
  let cur = "";
  for (const raw of physical) {
    const m = /\\\s*$/.exec(raw);
    if (m) { cur += raw.slice(0, m.index) + " "; continue; }
    cur += raw;
    logical.push(cur);
    cur = "";
  }
  if (cur.trim()) logical.push(cur);
  const commands = [];
  for (const l of logical) {
    if (!l.trim() || /^\s*#/.test(l)) continue;
    const { line, stripped } = stripCli(squeeze(l));
    if (!line) continue;
    commands.push({ line, stripped, shell: shellToken(line) });
  }
  return commands;
}

// historyLabel: a history button's text. Ids are shortened first, so the cut
// falls on the command and not in the middle of an id; the button puts back
// the whole line.
export function historyLabel(line, max = 56) {
  const s = line.replace(/\b([0-9a-f]{8})[0-9a-f]{24}\b/g, "$1…");
  return s.length > max ? `${s.slice(0, max - 1)}…` : s;
}

// blocksOf (K7): the command output (kernel/command.js: every run echoes
// "> <line>" first, an error "error: …") as one block per run. Lines before
// the first "> " (button results) form a block without a line. A task-event
// line (EVENT_MARK, kernel/command.js echoEvent) goes to a block of events
// instead -- consecutive ones share it -- and does not end the run it landed
// in: that run's later output still joins the run's block.
export function blocksOf(lines, eventMark) {
  const blocks = [];
  let cur = null;
  for (const l of lines || []) {
    if (eventMark && l.startsWith(eventMark)) {
      const last = blocks[blocks.length - 1];
      if (last && last.event) last.out.push(l.slice(eventMark.length));
      else blocks.push({ line: "", out: [l.slice(eventMark.length)], error: false, event: true });
      continue;
    }
    if (l.startsWith("> ")) {
      cur = { line: l.slice(2), out: [], error: false };
      blocks.push(cur);
      continue;
    }
    if (!cur) { cur = { line: "", out: [], error: false }; blocks.push(cur); }
    if (l.startsWith("error: ")) cur.error = true;
    cur.out.push(l);
  }
  return blocks;
}

// FOLD_LINES (K7): longer output is folded to its first lines. 20 lines of a
// 13px monospace (about 16px a line) is about 320px, half a 390x844 screen.
export const FOLD_LINES = 20;
