// 削除済み: the tasks `prune` forgot that a `restore` can put back. The list is
// harness.restorable (Go: cli.Restorable); 復元 is harness.restore([id]). A
// restore puts the RECORD back; the worktree was never touched.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Badge } from "../kit/badge.js";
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

  const rows = data ? restoreRows(data.rows, Date.now(), knownRepoPaths()) : [];
  return html`<${Dialog} open=${open} size="md" title="削除済みの task (prune で忘れたもの)" onClose=${onClose}
      actions=${[html`<${RefreshButton} key="r" onRefresh=${load} />`]}>
    <p class="tasks-note">復元は task の記録を戻します。worktree は prune で消えていません。</p>
    ${err ? html`<p class="tasks-err">${err}</p>` : null}
    ${loading ? html`<p class="tasks-note">${data ? "更新中…(下は前回の一覧)" : "読み込み中…"}</p>` : null}
    ${data && !rows.length ? html`<p class=${`tasks-note tasks-restore-empty-${emptyTone(data.status)}`}>${data.emptyText}</p>` : null}
    ${data && data.limit && rows.length >= data.limit ? html`<p class="tasks-note">新しい ${data.limit} 件まで表示しています。それより古いものは、ids を指定して復元できます(\`restore <id>\`)。</p>` : null}
    <div class="tasks-restore-list">
      ${rows.map((r) => html`<div key=${r.id} class="tasks-restore-row">
        <div class="tasks-restore-main">
          <div class="tasks-restore-title" title=${r.repoFull}>${r.repo}</div>
          ${r.prompt ? html`<div class="tasks-restore-prompt">${r.prompt}</div>` : null}
          <div class="tasks-restore-meta"><code>${r.id8}</code><span>prune ${r.pruned}</span><span>作成 ${r.created}</span></div>
        </div>
        <${Button} size="sm" disabled=${!!busy} onClick=${() => restore(r.id, r.id8)}>${busy === r.id ? "復元中…" : "復元"}<//>
      </div>`)}
    </div>
  <//>`;
}
