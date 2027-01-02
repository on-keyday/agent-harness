// Pure model helpers for the Files view (data unit).
// No imports, so node --test can run it directly.

// IA §5.2 & U9 (DECIDED): finished tasks are hidden until server worktree
// support lands; Held/Queued are rejected by server/file_transfer.go:31-33.
export function isFileTaskEligible(t) {
  if (!t) return false;
  return t.status === "Running" || t.status === "Detached";
}

export function eligibleFileTasks(tasks) {
  return (tasks || []).filter(isFileTaskEligible);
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

// What the delete button does to the selected row, null when it has nothing to
// delete. A folder is never selected: a click on its row opens it.
export function fileDeletion(dir, selected) {
  if (!selected || selected.isDir) return null;
  const rel = joinPath(dir, selected.name);
  return { rel, isDir: false, title: "ファイル削除", message: `${rel} を削除しますか?` };
}

// Deleting the folder the view is in, with everything below it; null at the
// top, which is the task's whole worktree.
export function folderDeletion(dir) {
  const rel = joinPath(dir, "");
  if (!rel) return null;
  return { rel, isDir: true, title: "フォルダ削除", message: `フォルダ ${rel} を中身ごと削除しますか? 元に戻せません。` };
}

export function sortEntries(entries) {
  return [...(entries || [])].sort((a, b) => {
    if (!!a.isDir !== !!b.isDir) return a.isDir ? -1 : 1;
    return String(a.name || "").localeCompare(String(b.name || ""));
  });
}

// transferLabel is a running transfer's line; total 0 is an unknown size (a tar).
export function transferLabel(t) {
  if (!t.total) return `${t.label}: ${formatFileSize(t.transferred)}…`;
  return `${t.label}: ${Math.floor((t.transferred / t.total) * 100)}% (${formatFileSize(t.transferred)} / ${formatFileSize(t.total)})`;
}

// tarRequest is what "this folder as .tar" asks for. The top is ".", since the
// bridge refuses an empty path there, and is named for what it is.
export function tarRequest(dir) {
  const rel = joinPath(dir, "");
  return rel ? { rel, name: `${rel.split("/").pop()}.tar` } : { rel: ".", name: "worktree.tar" };
}

export function formatFileSize(n) {
  const v = Number(n) || 0;
  if (v < 1024) return `${v} B`;
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KiB`;
  return `${(v / (1024 * 1024)).toFixed(1)} MiB`;
}
