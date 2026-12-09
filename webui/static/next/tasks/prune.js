// 整理: forget finished tasks (`prune`). The list is the snapshot's finished
// tasks; the server refuses an active one whatever is sent. A forgotten task
// can be put back from 「🗑 削除済み」 (restore.js).
import { useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog, askConfirm } from "../kit/dialog.js";
import { pushNotice } from "../kit/notice.js";
import { useStore } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import { knownRepoPaths } from "../kernel/repo_label.js";
import { harness } from "./bridge.js";
import { pruneRows, olderThan, pruneSummary } from "./prune_model.js";

export function PruneDialog({ open, onClose }) {
  const tasks = useStore((s) => (s.snap && s.snap.tasks) || []);
  const [text, setText] = useState("");
  const [picked, setPicked] = useState(() => new Set());
  const [busy, setBusy] = useState(false);
  const now = Date.now();
  const rows = open ? pruneRows(tasks, text, now, knownRepoPaths()) : [];
  const shown = rows.map((r) => r.id);
  // A pick the search hid still counts: it is what a prune would send. One that
  // left the snapshot does not.
  const ids = [...picked].filter((id) => tasks.some((t) => t.id === id));
  const toggle = (id, on) => setPicked((p) => { const n = new Set(p); if (on) n.add(id); else n.delete(id); return n; });
  const pickAll = (list) => setPicked((p) => new Set([...p, ...list]));

  const run = async () => {
    if (!ids.length) return;
    if (!(await askConfirm({ title: "task を忘れる", message: pruneSummary(ids.length), confirmLabel: "忘れる" }))) return;
    setBusy(true);
    try {
      await harness.prune({ taskIds: ids });
      pushNotice({ level: "info", text: `${ids.length} 件を忘れました` });
      setPicked(new Set());
      invoke("refreshSnapshot").catch(() => {});
    } catch (e) {
      pushNotice({ level: "error", text: `prune に失敗: ${String((e && e.message) || e)}` });
    } finally { setBusy(false); }
  };

  return html`<${Dialog} open=${open} size="md" title="終了済みの task を整理(prune)" onClose=${onClose}
      actions=${[html`<${Button} key="p" variant="primary" disabled=${!ids.length || busy} onClick=${run}>選択した ${ids.length} 件を忘れる<//>`]}>
    <p class="tasks-note">忘れた task は「🗑 削除済み」から戻せます。worktree は消えません。</p>
    <input class="tasks-search" type="search" placeholder="検索 / id(空白区切りで AND)" value=${text}
      aria-label="整理する task を検索" onInput=${(e) => setText(e.currentTarget.value)} />
    <div class="tasks-prune-bar">
      <${Button} size="sm" onClick=${() => pickAll(shown)}>表示中をすべて選ぶ<//>
      <${Button} size="sm" onClick=${() => pickAll(olderThan(rows, 7, now))}>7 日より前を選ぶ<//>
      <${Button} size="sm" onClick=${() => setPicked(new Set())}>選択を外す<//>
    </div>
    ${!rows.length ? html`<p class="tasks-note">${text.trim() ? "一致する終了済み task はありません" : "終了済みの task はありません"}</p>` : null}
    <div class="tasks-restore-list">
      ${rows.map((r) => html`<label key=${r.id} class="tasks-restore-row">
        <input type="checkbox" checked=${picked.has(r.id)} onChange=${(e) => toggle(r.id, e.currentTarget.checked)} />
        <div class="tasks-restore-main">
          <div class="tasks-restore-title">${r.repo}</div>
          ${r.title ? html`<div class="tasks-restore-prompt">${r.title}</div>` : null}
          <div class="tasks-restore-meta"><code>${r.id8}</code><span>${r.status}</span>${r.age ? html`<span>終了 ${r.age}</span>` : null}</div>
        </div>
      </label>`)}
    </div>
  <//>`;
}
