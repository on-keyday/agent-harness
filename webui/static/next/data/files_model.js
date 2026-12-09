// Pure model helpers for the Files view (data unit).
// Imports only kernel/classic.js so node --test can run it directly.
import { repoLabelIn } from "../kernel/classic.js";

// IA §5.2 & U9 (DECIDED): finished tasks are hidden until server worktree
// support lands; Held/Queued are rejected by server/file_transfer.go:31-33.
export function isFileTaskEligible(t) {
  if (!t) return false;
  return t.status === "Running" || t.status === "Detached";
}

export function eligibleFileTasks(tasks) {
  return (tasks || []).filter(isFileTaskEligible);
}

export function taskSelectLabel(t, repoPaths) {
  const id8 = String(t.id || "").slice(0, 8);
  const name = t.name ? `${t.name} ` : "";
  const repo = t.repoPath ? repoLabelIn(t.repoPath, repoPaths) : "";
  return `${id8} ${name}[${t.status}]${repo ? ` ${repo}` : ""}`;
}

export function joinPath(dir, name) {
  const d = String(dir || "").replace(/^\/+|\/+$/g, "");
  const n = String(name || "").replace(/^\/+|\/+$/g, "");
  if (!d) return n;
  if (!n) return d;
  return `${d}/${n}`;
}

export function parentDir(dir) {
  const d = String(dir || "").replace(/^\/+|\/+$/g, "");
  const idx = d.lastIndexOf("/");
  return idx < 0 ? "" : d.slice(0, idx);
}

export function sortEntries(entries) {
  return [...(entries || [])].sort((a, b) => {
    if (!!a.isDir !== !!b.isDir) return a.isDir ? -1 : 1;
    return String(a.name || "").localeCompare(String(b.name || ""));
  });
}

export function formatFileSize(n) {
  const v = Number(n) || 0;
  if (v < 1024) return `${v} B`;
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KiB`;
  return `${(v / (1024 * 1024)).toFixed(1)} MiB`;
}
