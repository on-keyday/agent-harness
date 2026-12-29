// 削除済み: the tasks `prune` forgot that a `restore` can put back. The list is
// harness.restorable (Go: cli.Restorable); 復元 is harness.restore([id]). A
// restore puts the RECORD back; the worktree was never touched.
//
// A pruned task is not in the snapshot, so its row is not kit's TaskRowBody:
// it has only an id, a repo, a prompt and two times. It is laid out in the
// same search box, lines and rows as kit's task picker (kit/task_pick.js), so
// it reads like every other task list.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { pushNotice } from "../kit/notice.js";
import { invoke } from "../kernel/intents.js";
import { knownRepoPaths } from "../kernel/repo_label.js";
import { harness } from "./bridge.js";
import { restoreRows, emptyTone } from "./restore_model.js";

// The last list read, shown at once on the next open while a fresh one is
// fetched: the server reads its WAL to answer, which on a slow line or a small
// host is the wait. A restore or prune elsewhere is picked up by the refresh.
let lastList = null;

export function RestoreDialog({ open, onClose }) {
  const [data, setData] = useState(lastList);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState("");
  const [loading, setLoading] = useState(false);
  const [text, setText] = useState("");

  const load = async () => {
    setErr("");
    setLoading(true);
    try { lastList = await harness.restorable(); setData(lastList); } catch (e) { setErr(String((e && e.message) || e)); }
    finally { setLoading(false); }
  };
  useEffect(() => { if (open) { setData(lastList); load(); } }, [open]);

  const restore = async (id, label) => {
    setBusy(id);
    try {
      await harness.restore([id]);
      pushNotice({ level: "info", text: `復元しました: ${label}` });
      invoke("refreshSnapshot").catch(() => {});
      await load();
    } catch (e) {
      pushNotice({ level: "error", text: `復元に失敗: ${String((e && e.message) || e)}` });
    } finally { setBusy(""); }
  };

  const rows = data ? restoreRows(data.rows, Date.now(), knownRepoPaths(), text) : [];
  const all = data && data.rows ? data.rows.length : 0;
  return html`<${Dialog} open=${open} size="md" title="削除済みの task (prune で忘れたもの)" onClose=${onClose}
      actions=${[html`<${RefreshButton} key="r" onRefresh=${load} />`]}>
    <p class="tasks-note">復元は task の記録を戻します。worktree は prune で消えていません。</p>
    ${err ? html`<p class="tasks-err">${err}</p>` : null}
    ${loading ? html`<p class="tasks-note">${data ? "更新中…(下は前回の一覧)" : "読み込み中…"}</p>` : null}
    ${data && !all ? html`<p class=${`tasks-note tasks-restore-empty-${emptyTone(data.status)}`}>${data.emptyText}</p>` : null}
    ${data && data.limit && all >= data.limit ? html`<p class="tasks-note">新しい ${data.limit} 件まで表示しています。それより古いものは、ids を指定して復元できます(${"`restore <id>`"})。</p>` : null}
    <div class="kit-pick">
      <input class="kit-pick-search" type="search" placeholder="検索 / id(空白区切りで AND)" value=${text}
        aria-label="削除済みの task を検索" onInput=${(e) => setText(e.currentTarget.value)} />
      ${text.trim() && all ? html`<p class="kit-pick-note">${rows.length} 件 / 全 ${all} 件</p>` : null}
      ${text.trim() && all && !rows.length ? html`<p class="kit-pick-note">一致するタスクはありません</p>` : null}
      <div class="kit-pick-list">
        ${rows.map((r) => html`<div key=${r.id} class="kit-pick-row" title=${`${r.id}\n${r.repoFull}`}>
          <div class="kit-taskrow">
            <div class="kit-taskrow-line kit-taskrow-line1"><span class="kit-taskrow-title kit-taskrow-grow">${r.repo}</span></div>
            <div class="kit-taskrow-line kit-taskrow-line2"><span class="kit-taskrow-grow">${r.prompt}</span></div>
            <div class="kit-taskrow-line kit-taskrow-line3"><span>${r.id8}</span><span>prune ${r.pruned}</span><span>作成 ${r.created}</span></div>
          </div>
          <${Button} size="sm" needs="RestoreTasks" disabled=${!!busy} onClick=${() => restore(r.id, r.id8)}>${busy === r.id ? "復元中…" : "復元"}<//>
        </div>`)}
      </div>
    </div>
  <//>`;
}
