// Pure model for the Git view (data unit).
import { repoLabelIn } from "../kernel/classic.js";

// All tasks (including finished) are eligible for Git: retained branches stay
// readable after completion (IA §5.2).
export function gitTaskOptions(tasks) {
  const paths = (tasks || []).map((t) => t.repoPath).filter(Boolean);
  return (tasks || []).map((t) => ({
    id: t.id,
    label: `${String(t.id || "").slice(0, 8)} ${t.name ? `${t.name} ` : ""}[${t.status}]${t.repoPath ? ` ${repoLabelIn(t.repoPath, paths)}` : ""}`,
  }));
}

// gitSummary: what the Git view's row list is built from. The bridge has no
// "summary" kind (gitKindFromJS: log, diff, show, status, subrepos, file), so
// the view asks for "log" and "status" and this joins their answers. Each is
// the bridge's own shape: log = {ok, stderr, commits: [{sha, short, author,
// when (unix seconds), subject}], truncated}, status = {ok, stderr, entries:
// [{xy, path}]}. A failed query is an error here, not an empty list.
export function gitSummary(log, status, baseRev = "") {
  for (const [name, r] of [["log", log], ["status", status]]) {
    if (!r || r.ok === false) throw new Error(`git ${name}: ${(r && (r.stderr || r.status)) || "no answer"}`);
  }
  return { commits: log.commits || [], dirty: (status.entries || []).length > 0, baseRev };
}

const whenLabel = (when) => (typeof when === "number" && when > 0 ? new Date(when * 1000).toISOString().slice(0, 10) : "");

export function buildGitRows(res) {
  const rows = [];
  if (!res) return rows;
  rows.push({
    kind: "status",
    label: "Working tree (status)",
    meta: res.branch || res.head || "",
    subject: res.dirty ? "dirty" : "clean",
    rev: "",
  });
  rows.push({
    kind: "diff",
    label: res.baseRev ? `Diff vs ${res.baseRev}` : "Diff vs HEAD",
    meta: "",
    subject: "",
    rev: res.baseRev || "",
  });
  for (const c of res.commits || []) {
    rows.push({
      kind: "show",
      label: String(c.short || c.hash || c.sha || "").slice(0, 8),
      meta: [c.author, whenLabel(c.when)].filter(Boolean).join(" ") || (typeof c.when === "string" ? c.when : ""),
      subject: c.subject || "",
      rev: c.hash || c.sha || "",
    });
  }
  return rows;
}

// Extracts clickable file paths from git status --short or diff --stat lines.
export function parseGitTextLines(text, clickableFiles = false) {
  return String(text || "").split("\n").map((line, i) => {
    let filePath = "";
    if (clickableFiles) {
      const mStatus = /^[ MADRCU?!]{2}\s+(.+?)(?:\s+->\s+(.+))?$/.exec(line);
      const mDiff = /^diff --git a\/.+ b\/(.+)$/.exec(line);
      if (mDiff) filePath = mDiff[1].trim();
      else if (mStatus) filePath = (mStatus[2] || mStatus[1]).trim().replace(/^"|"$/g, "");
    }
    return { key: i, line, filePath };
  });
}
