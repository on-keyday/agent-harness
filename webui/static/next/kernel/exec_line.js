// The command line that repeats a run a button started (exec, an action), as
// the command screen's box takes it. Pure.

// quoteArg: one argument as a word that classic tokenize, the box's check for
// shell syntax and a POSIX shell all read back as the same text. tokenize takes
// a backslash as an escape inside single quotes too, so a text holding one goes
// in double quotes.
export function quoteArg(s) {
  const t = String(s);
  if (/^[\w@%+=:,./-]+$/.test(t)) return t;
  if (!/['\\]/.test(t)) return `'${t}'`;
  return `"${t.replace(/[\\"$`]/g, "\\$&")}"`;
}

// execLine: the whole task id, since a shortened one names no task.
export function execLine(taskId, { host = false, line = "", action = "", valueSpecs = [] } = {}) {
  const words = ["exec"];
  if (host) words.push("--host");
  if (action) {
    words.push("--action", quoteArg(action));
    for (const v of valueSpecs) words.push("--value", quoteArg(v));
    return [...words, taskId].join(" ");
  }
  return [...words, "--shell", taskId, "--", quoteArg(line)].join(" ");
}
