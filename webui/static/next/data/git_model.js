// Pure model for the Git view (data unit).
//
// The old page's Git tab (webui/static/main.js, its "Git" section) is the
// reference this view is held to: the same rows (working tree, staged, the
// commits, the nested repositories), the same line classes (cli.ClassifyGitLine),
// the same file path resolution (cli.DiffFilePathAt) and the same side for the
// whole-file view a file header opens.

// gitStatusSummary is the working-tree row's note, as the old page wrote it:
// "clean", "N changed", or "N changed, M untracked".
export function gitStatusSummary(entries) {
  let changed = 0;
  let untracked = 0;
  for (const e of entries || []) {
    if (e.xy === "??") untracked++;
    else changed++;
  }
  if (changed === 0 && untracked === 0) return "clean";
  return untracked === 0 ? `${changed} changed` : `${changed} changed, ${untracked} untracked`;
}

// gitSummary: what the Git view's row list is built from. The bridge has no
// "summary" kind (gitKindFromJS: log, diff, show, status, subrepos, file), so
// the view asks for "log", "status" and "subrepos" and this joins their
// answers. Each is the bridge's own shape: log = {ok, stderr, commits: [{sha,
// short, author, when (unix seconds), subject}], truncated}, status = {ok,
// stderr, entries: [{xy, path}]}, subrepos = {ok, subrepos: [path]}. A failed
// log or status is an error here, not an empty list; subrepos may be absent.
export function gitSummary(log, status, baseRev = "", subrepos) {
  for (const [name, r] of [["log", log], ["status", status]]) {
    if (!r || r.ok === false) throw new Error(`git ${name}: ${(r && (r.stderr || r.status)) || "no answer"}`);
  }
  const entries = status.entries || [];
  return {
    commits: log.commits || [],
    commitsTruncated: !!log.truncated,
    dirty: entries.length > 0,
    statusSummary: gitStatusSummary(entries),
    subrepos: (subrepos && subrepos.ok !== false && subrepos.subrepos) || [],
    baseRev,
  };
}

const pad = (n) => String(n).padStart(2, "0");

// whenLabel is a commit's time in the browser's own zone, as the old page
// showed it (toLocaleString): a UTC date read as local was a day off.
export function whenLabel(when) {
  if (typeof when !== "number" || when <= 0) return "";
  const d = new Date(when * 1000);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// gitRowKey names a row across reloads, so a refresh can keep the selection.
export function gitRowKey(r) {
  if (!r) return "";
  if (r.kind === "show") return `show:${r.rev}`;
  if (r.kind === "subrepo") return `subrepo:${r.subrepo}`;
  return r.kind;
}

// buildGitRows is the old page's picker in its order -- the working tree and
// the staged changes, the commits, the nested repositories -- with the
// porcelain status listing (the one place an untracked file shows) after the
// two diff rows.
export function buildGitRows(res) {
  const rows = [];
  if (!res) return rows;
  const base = res.baseRev || "HEAD";
  const vs = base === "HEAD" ? "" : `vs ${base.slice(0, 12)}`;
  rows.push({ kind: "worktree", label: "Working tree", meta: vs, subject: res.statusSummary || (res.dirty ? "dirty" : "clean"), rev: "" });
  rows.push({ kind: "index", label: "Staged (index)", meta: vs, subject: "staged", rev: "" });
  rows.push({ kind: "status", label: "Status", meta: "", subject: "untracked included", rev: "" });
  for (const c of res.commits || []) {
    rows.push({
      kind: "show",
      label: String(c.short || c.hash || c.sha || "").slice(0, 8),
      meta: [c.author, whenLabel(c.when)].filter(Boolean).join(" ") || (typeof c.when === "string" ? c.when : ""),
      subject: c.subject || "",
      rev: c.hash || c.sha || "",
    });
  }
  for (const sr of res.subrepos || []) {
    rows.push({ kind: "subrepo", label: `[REPO] ${sr}`, meta: "", subject: "nested repository", rev: "", subrepo: sr });
  }
  return rows;
}

// gitRowQuery is what opening a row asks the bridge, or null for a row that
// is a destination (a nested repository). The working tree is diffed against
// the base (HEAD by default), staged changes and all, as the old page did; a
// commit is `show` of that commit -- baseRev, which is what the runner reads
// for show, not targetRev.
export function gitRowQuery(row, baseRev) {
  const base = baseRev || "HEAD";
  switch (row && row.kind) {
    case "worktree": return { kind: "diff", opts: { baseRev: base, target: "worktree" } };
    case "index": return { kind: "diff", opts: { baseRev: base, target: "index" } };
    case "status": return { kind: "status", opts: {} };
    case "show": return { kind: "show", opts: { baseRev: row.rev } };
  }
  return null;
}

// gitFileQuery is the whole-file view a file header opens, from THE SAME SIDE
// the diff on screen shows: the working tree for a working-tree diff, the
// staged blob for a staged one, that commit for a commit.
export function gitFileQuery(rowQuery, path) {
  const q = { path };
  const o = (rowQuery && rowQuery.opts) || {};
  if (rowQuery && rowQuery.kind === "show") {
    q.target = "rev";
    q.targetRev = o.baseRev || "";
  } else if (o.target === "rev") {
    q.target = "rev";
    q.targetRev = o.targetRev || "";
  } else if (o.target === "index") {
    q.target = "index";
  } else {
    q.target = "worktree";
  }
  return { kind: "file", opts: q };
}

// classifyGitLine mirrors cli.ClassifyGitLine (cli/git_query.go), header
// checks first: "--- a/x" and "+++ b/x" start with the same bytes as a
// deletion and an addition.
export function classifyGitLine(line) {
  if (line.startsWith("diff --git ") || line.startsWith("diff --cc ")) return "file";
  if (line.startsWith("--- ") || line.startsWith("+++ ")) return "meta";
  if (line.startsWith("index ") || line.startsWith("new file mode ") ||
      line.startsWith("deleted file mode ") || line.startsWith("old mode ") ||
      line.startsWith("new mode ") || line.startsWith("similarity index ") ||
      line.startsWith("rename from ") || line.startsWith("rename to ") ||
      line.startsWith("Binary files ")) return "meta";
  if (line.startsWith("@@")) return "hunk";
  if (line.startsWith("+")) return "add";
  if (line.startsWith("-")) return "del";
  return "";
}

// diffFilePath / diffFilePathAt mirror cli.DiffFilePath / DiffFilePathAt: the
// `+++` line is read rather than the `diff --git a/x b/x` header, which has no
// unambiguous parse; a deleted file (`+++ /dev/null`) has no path to open.
export function diffFilePath(line) {
  if (!line.startsWith("+++ ")) return "";
  let p = line.slice(4);
  if (p.startsWith("b/")) p = p.slice(2);
  if (p === "" || p === "/dev/null" || p === "dev/null") return "";
  return p;
}

export function diffFilePathAt(lines, i) {
  if (!lines.length) return "";
  if (i >= lines.length) i = lines.length - 1;
  if (i < 0) i = 0;
  let start = -1;
  for (let j = i; j >= 0; j--) {
    if (classifyGitLine(lines[j]) === "file") { start = j; break; }
  }
  if (start < 0) return "";
  for (let j = start + 1; j < lines.length; j++) {
    if (classifyGitLine(lines[j]) === "file") return "";
    if (lines[j].startsWith("+++ ")) return diffFilePath(lines[j]);
  }
  return "";
}

// gitDiffLines is git text as rendered lines: each with its class and, on a
// file header when clickable, the path whose whole file it opens. A trailing
// newline does not make an empty last line.
export function gitDiffLines(text, clickable = false) {
  const lines = String(text || "").replace(/\n$/, "").split("\n");
  return lines.map((line, i) => {
    const cls = classifyGitLine(line);
    return { key: i, line, cls, filePath: clickable && cls === "file" ? diffFilePathAt(lines, i) : "" };
  });
}

// gitStatusText is the porcelain listing the status row shows, "XY path".
export function gitStatusText(entries) {
  return (entries || []).map((e) => `${e.xy} ${e.path}`).join("\n");
}

// gitEmptyText is what an empty answer reads as, so a clean tree is not a
// blank box.
export function gitEmptyText(kind) {
  if (kind === "status") return "(nothing uncommitted)";
  if (kind === "file") return "(empty file)";
  return "(no difference)";
}

// gitInitialKey is the row a request to open the view starts on: the sub-verb
// it names (`git status` the listing, `git diff --staged` the staged diff, `git
// show <rev>` that commit), else the working tree, as the old page opened.
export function gitInitialKey(sub, opts = {}) {
  if (sub === "status") return "status";
  if (sub === "diff" && opts.staged) return "index";
  if (sub === "show" && opts.baseRev) return `show:${opts.baseRev}`;
  return "worktree";
}

// gitTargetQuery is the one question a request to open the view asks beyond a
// row: a diff narrowed to a path or between two revisions, one file whole, the
// nested repositories, or any of them with its own byte limit. null when the
// row gitInitialKey names answers it.
export function gitTargetQuery(sub, o = {}) {
  const limit = o.maxBytes ? { maxBytes: o.maxBytes } : {};
  if (sub === "file") {
    const side = o.rev ? { target: "rev", targetRev: o.rev } : { target: o.staged ? "index" : "worktree" };
    return { kind: "file", opts: { path: o.path, ...side, ...limit } };
  }
  if (sub === "subrepos") return { kind: "subrepos", opts: { ...limit } };
  const narrowed = o.path || o.targetRev || o.maxBytes;
  if (sub === "show" && narrowed) return { kind: "show", opts: { baseRev: o.baseRev || "", path: o.path || "", ...limit } };
  if (sub === "diff" && narrowed) {
    return { kind: "diff", opts: {
      baseRev: o.baseRev || "", targetRev: o.targetRev || "", path: o.path || "",
      target: o.staged ? "index" : o.targetRev ? "rev" : "worktree", ...limit,
    } };
  }
  return null;
}

// gitTargetLabel says what a narrowed answer is an answer to.
export function gitTargetLabel(q) {
  if (!q) return "";
  const { path, baseRev, targetRev } = q.opts;
  return [`git ${q.kind}`, baseRev && baseRev.slice(0, 12), targetRev && targetRev.slice(0, 12), path].filter(Boolean).join(" ");
}

// gitNoDiffText: a narrowed diff with nothing in it names the path, or it reads
// as a clean worktree; an untracked file is in no diff, so its status is given.
export function gitNoDiffText(path, entries) {
  const st = gitStatusText(entries);
  return st ? `(no diff for ${path} — status:)\n${st}` : `(no difference in ${path})`;
}

// gitRowFromKey is the row a key names before any answer has come, so the
// content does not wait for the list. A nested repository has no content.
export function gitRowFromKey(key) {
  if (key.startsWith("show:")) return { kind: "show", rev: key.slice(5) };
  return { kind: key === "index" || key === "status" ? key : "worktree", rev: "" };
}

// gitPartialSummary is gitSummary over the answers that have come so far.
export function gitPartialSummary({ log, status, subrepos }, baseRev) {
  const s = gitSummary(log || { ok: true }, status || { ok: true }, baseRev, subrepos);
  return status ? s : { ...s, statusSummary: "…" };
}

// gitFindRow is the row a key names; a `show:<rev>` key also matches a commit
// whose full sha the rev prefixes.
export function gitFindRow(rows, key) {
  const exact = rows.findIndex((r) => gitRowKey(r) === key);
  if (exact >= 0) return exact;
  if (key.startsWith("show:") && key.length > 5) {
    const rev = key.slice(5);
    return rows.findIndex((r) => r.kind === "show" && r.rev.startsWith(rev));
  }
  return -1;
}
