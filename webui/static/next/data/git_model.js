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
      label: String(c.hash || c.sha || "").slice(0, 8),
      meta: c.when || c.author || "",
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
