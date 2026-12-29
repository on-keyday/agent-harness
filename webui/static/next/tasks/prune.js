// 整理: forget finished tasks (`prune`). The list is the snapshot's finished
// tasks, picked through kit's task picker (the task tab's rows and search);
// the server refuses an active one whatever is sent. A forgotten task can be
// put back from 「🗑 削除済み」 (restore.js).
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog, askConfirm } from "../kit/dialog.js";
import { TaskPick } from "../kit/task_pick.js";
import { addPicks } from "../kit/task_pick_model.js";
import { pushNotice } from "../kit/notice.js";
import { useStore } from "../kernel/use_store.js";
import { getState } from "../kernel/store.js";
import { invoke } from "../kernel/intents.js";
import { harness } from "./bridge.js";
import { pruneOrder, pruneOffered, olderThan, pruneSummary } from "./prune_model.js";

const snapTasks = (s) => (s.snap && s.snap.tasks) || [];

export function PruneDialog({ open, onClose }) {
  const tasks = useStore(snapTasks);
  // The listing as it was when the dialog opened, and again after each prune:
  // a poll does not move rows under the cursor.
  const [list, setList] = useState(null);
  const [picked, setPicked] = useState([]);
  const [busy, setBusy] = useState(false);
  useEffect(() => { setList(open ? pruneOrder(snapTasks(getState())) : null); }, [open]);
  const shown = list || pruneOrder(tasks);
  // A pick the search hid still counts: it is what a prune would send. One that
  // left the snapshot does not.
  const live = new Set(tasks.map((t) => t.id));
  const ids = picked.filter((id) => live.has(id));

  const run = async () => {
    if (!ids.length) return;
    if (!(await askConfirm({ title: "task を忘れる", message: pruneSummary(ids.length), confirmLabel: "忘れる" }))) return;
    setBusy(true);
    try {
      await harness.prune({ taskIds: ids });
      pushNotice({ level: "info", text: `${ids.length} 件を忘れました` });
      setPicked([]);
      await invoke("refreshSnapshot").catch(() => {});
      setList(pruneOrder(snapTasks(getState())));
    } catch (e) {
      pushNotice({ level: "error", text: `prune に失敗: ${String((e && e.message) || e)}` });
    } finally { setBusy(false); }
  };

  return html`<${Dialog} open=${open} size="md" title="終了済みの task を整理(prune)" onClose=${onClose}
      actions=${[html`<${Button} key="p" variant="primary" needs="PruneTasks" disabled=${!ids.length || busy} onClick=${run}>選択した ${ids.length} 件を忘れる<//>`]}>
    <p class="tasks-note">忘れた task は「🗑 削除済み」から戻せます。worktree は消えません。</p>
    <${TaskPick} tasks=${shown} value=${picked} onChange=${setPicked} filter=${pruneOffered} label="整理する task を検索"
      tools=${html`<${Button} size="sm" onClick=${() => setPicked(addPicks(picked, olderThan(shown, 7, Date.now())))}>7 日より前を選ぶ<//>`} />
  <//>`;
}
