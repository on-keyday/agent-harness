// Files view (data unit: T-051, D-001..D-005).
// Finished tasks are excluded until server worktree support lands (IA §5.2 & U9).
import { useEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { TaskField } from "../kit/task_field.js";
import { Dialog, askConfirm, askText } from "../kit/dialog.js";
import { pushNotice } from "../kit/notice.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { triggerDownload, pushBytesWithPrompts } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { fileTarget, fileSavedSeq } from "./slices.js";
import {
  eligibleFileTasks, isFileTaskEligible, joinPath, parentDir, sortEntries, formatFileSize, tarRequest,
  fileDeletion, folderDeletion,
} from "./files_model.js";
import { openPreviewOverlay, openEditorOverlay } from "./preview.js";
import { beginTransfer, TransferList } from "./transfers.js";
import { pickFile, fileUI } from "./file_ui.js";

export function FilesView() {
  const tasks = useStore((s) => (s.snap && s.snap.tasks) || []);
  const target = useSlice(fileTarget);
  const savedSeq = useSlice(fileSavedSeq);
  const liveTasks = eligibleFileTasks(tasks);
  const [taskId, setTaskId] = useState(target.taskId || "");
  const [dir, setDir] = useState(target.dir || "");
  const [entries, setEntries] = useState([]);
  const [selected, setSelected] = useState(null);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");
  const [moreOpen, setMoreOpen] = useState(false);

  useEffect(() => {
    if (target.taskId) {
      setTaskId(target.taskId);
      setDir(target.dir || "");
      setSelected(null);
    }
  }, [target.seq]);

  useEffect(() => {
    if (!taskId && liveTasks.length === 1) {
      setTaskId(liveTasks[0].id);
    } else if (taskId && liveTasks.length && !liveTasks.some((t) => t.id === taskId)) {
      // Selected task is no longer eligible (e.g. finished); keep empty until user picks another.
      setTaskId("");
      setEntries([]);
      setSelected(null);
    }
  }, [liveTasks.map((t) => t.id).join(",")]);

  const loadDir = async (tid = taskId, d = dir) => {
    if (!tid) { setEntries([]); setSelected(null); return; }
    setLoading(true);
    setErr("");
    try {
      const list = await harness.fileLs(tid, d);
      setEntries(sortEntries(list || []));
      setSelected(null);
    } catch (e) {
      setErr(e.message || String(e));
      setEntries([]);
    } finally {
      setLoading(false);
    }
  };

  // The folder on screen when a transfer ends, not the one it started in.
  const reload = useRef(loadDir);
  reload.current = loadDir;

  useEffect(() => {
    if (taskId) loadDir(taskId, dir);
  }, [taskId, dir, savedSeq]);

  const onMkdir = async () => {
    setMoreOpen(false);
    if (!taskId) return;
    const name = await askText({
      title: "フォルダ作成",
      message: "新しいディレクトリ名 (ネスト可, 例: a/b/c)",
      placeholder: "new-dir",
      validate: (v) => (v.trim() ? "" : "名前を入力してください"),
    });
    if (!name) return;
    const rel = joinPath(dir, name.trim());
    try {
      await harness.fileMkdir(taskId, rel, true);
      pushNotice({ level: "info", text: `作成しました: ${rel}` });
      await loadDir();
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const onNewFile = () => {
    setMoreOpen(false);
    if (!taskId) return;
    openEditorOverlay(taskId, dir ? `${dir}/` : "", true);
  };

  const onPushFile = async () => {
    if (!taskId) return;
    const file = await pickFile();
    if (!file) return;
    const rel = joinPath(dir, file.name);
    const tr = beginTransfer(`Push ${file.name}`);
    try {
      const res = await pushBytesWithPrompts(taskId, rel, new Uint8Array(await file.arrayBuffer()), file.name, tr.onProgress, {}, fileUI());
      if (!res.ok) { pushNotice({ level: "info", text: `Push を取りやめました: ${rel}` }); return; }
      pushNotice({ level: "info", text: `アップロード完了: ${rel}` });
      await reload.current();
    } catch (e) {
      pushNotice({ level: "error", text: `Push 失敗: ${e.message || e}` });
    } finally {
      tr.end();
    }
  };

  const download = async (name, pull) => {
    const tr = beginTransfer(`Pull ${name}`);
    try {
      const bytes = await pull(tr.onProgress);
      triggerDownload(bytes, name);
      pushNotice({ level: "info", text: `ダウンロード: ${name} (${formatFileSize(bytes.length)})` });
    } catch (e) {
      pushNotice({ level: "error", text: `Pull 失敗: ${e.message || e}` });
    } finally {
      tr.end();
    }
  };

  const onPull = () => {
    if (!taskId || !selected || selected.isDir) return;
    const rel = joinPath(dir, selected.name);
    download(selected.name, (onProgress) => harness.filePullBytes(taskId, rel, onProgress));
  };

  const onPullDir = () => {
    setMoreOpen(false);
    if (!taskId) return;
    const { rel, name } = tarRequest(dir);
    download(name, (onProgress) => harness.filePullDirBytes(taskId, rel, onProgress));
  };

  const runDelete = async (req) => {
    if (!taskId || !req) return;
    if (!(await askConfirm({ title: req.title, message: req.message, danger: true, confirmLabel: "削除" }))) return;
    try {
      await harness.fileDelete(taskId, req.rel, req.isDir, req.isDir);
      pushNotice({ level: "info", text: `削除しました: ${req.rel}` });
      if (req.isDir) setDir(parentDir(req.rel));
      else await loadDir();
    } catch (e) {
      pushNotice({ level: "error", text: `削除失敗: ${e.message || e}` });
    }
  };

  const hasFile = !!(taskId && selected && !selected.isDir);

  return html`<div class="data-view">
    <${Card} title="ファイル">
      <div class="data-toolbar">
        <${TaskField} label="対象 task (実行中・Detached のみ)" tasks=${tasks} filter=${isFileTaskEligible} value=${taskId}
          onChange=${(id) => { setTaskId(id); setDir(""); setSelected(null); }} />
      </div>
      ${liveTasks.length === 0 ? html`<p class="data-muted">実行中・Detached の task がありません（終了 task のファイルは server 対応後に表示されます）。</p>` : null}
      <div class="data-bar">
        <span class="data-path">/${dir}</span>
        <${Button} size="sm" disabled=${!taskId || !dir} onClick=${() => setDir(parentDir(dir))}>↑ 上へ<//>
        <${RefreshButton} disabled=${!taskId} onRefresh=${() => loadDir()} />
        <${Button} size="sm" disabled=${!taskId} onClick=${() => setMoreOpen(true)}>⋯ 操作<//>
      </div>
      <${TransferList} />
      ${err ? html`<p class="data-error">${err}</p>` : null}
      ${loading ? html`<p class="data-muted">読み込み中…</p>` : null}
      <div class="data-list">
        ${!loading && taskId && entries.length === 0 ? html`<p class="data-muted">(空のディレクトリ)</p>` : null}
        ${entries.map((e) => {
          const isSel = selected && selected.name === e.name;
          const rel = joinPath(dir, e.name);
          // A double click on a file opens the editor; a folder has opened on the first.
          return html`<div key=${e.name} onDblClick=${e.isDir ? undefined : (ev) => {
            if (!ev.target.closest(".kit-row-actions")) openEditorOverlay(taskId, rel, false);
          }}><${Row}
            class=${isSel ? "data-row-selected" : ""}
            title=${`${e.isDir ? "📁 " : "📄 "}${e.name}`}
            badges=${e.isDir ? [html`<${Badge} key="d" tone="info">dir<//>`] : [html`<${Badge} key="s" tone="neutral">${formatFileSize(e.size)}<//>`]}
            onOpen=${() => {
              if (e.isDir) { setDir(rel); setSelected(null); }
              else setSelected(e);
            }}
            actions=${[
              html`<${Button} key="git" size="sm" variant="ghost" title="Git 差分を見る"
                onClick=${() => invoke("openGit", taskId, { sub: "diff", path: rel })}>Git<//>`,
            ]} /></div>`;
        })}
      </div>
      <div class="data-actions">
        <${Button} size="sm" needs="file push" disabled=${!taskId} onClick=${onPushFile}>Push<//>
        <${Button} size="sm" needs="file pull" disabled=${!hasFile} onClick=${onPull}>Pull<//>
        <${Button} size="sm" variant="primary" needs="file pull" disabled=${!hasFile}
          onClick=${() => hasFile && openPreviewOverlay({ taskId, rel: joinPath(dir, selected.name) })}>Preview<//>
        <${Button} size="sm" needs="file push" disabled=${!hasFile}
          onClick=${() => hasFile && openEditorOverlay(taskId, joinPath(dir, selected.name), false)}>Edit<//>
        <${Button} size="sm" variant="danger" needs="file delete" disabled=${!hasFile} onClick=${() => runDelete(fileDeletion(dir, selected))}>削除<//>
      </div>
    <//>
    <${Dialog} open=${moreOpen} size="sm" title="ファイル操作" onClose=${() => setMoreOpen(false)}>
      <div class="data-menu">
        <${Button} needs="file mkdir" onClick=${onMkdir}>📁 フォルダ作成<//>
        <${Button} needs="file push" onClick=${onNewFile}>📄 新規テキストファイル<//>
        <${Button} needs="file pull" onClick=${onPullDir}>⤓ 現在ディレクトリを .tar で取得<//>
        ${folderDeletion(dir) ? html`<${Button} variant="danger" needs="file delete"
          onClick=${() => { setMoreOpen(false); runDelete(folderDeletion(dir)); }}>🗑 このフォルダを削除<//>` : null}
      </div>
    <//>
  </div>`;
}
