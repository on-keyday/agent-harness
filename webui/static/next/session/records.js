// The records screen of one task (session inventory R1-R3; IA §3.2 puts both
// under the detail as one screen): its PTY records — each run's size and
// expiry, raw / asciicast / text download, expiry change, delete, and the live
// terminal's recording switch — and its agent transcripts, read from the
// task's runner on demand.
//
// Every row's words are Go's (cli.RecordRunRow, cli.TranscriptSessionRow /
// FileRow over the bridge); the classic models only arrange them. A download
// is byte-for-byte what `record get` / `transcript get` writes.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Card } from "../kit/card.js";
import { askConfirm, askText } from "../kit/dialog.js";
import { useStore } from "../kernel/use_store.js";
import { invoke } from "../kernel/intents.js";
import {
  recordSheetModel, recordDownloadName, transcriptSheetModel, transcriptDownloadName, triggerDownload, latestLoad,
} from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { report } from "./terminal.js";

const recordLatest = latestLoad();
const transcriptLatest = latestLoad();

function RecordsSection({ task }) {
  const [recs, setRecs] = useState(null);
  const [error, setError] = useState("");
  const load = async () => {
    const tok = recordLatest.begin();
    setError("");
    try {
      const r = await harness.recordList(task.id);
      if (recordLatest.current(tok)) setRecs(r);
    } catch (e) {
      if (recordLatest.current(tok)) setError(e.message);
    }
  };
  useEffect(() => { load(); }, [task.id]);
  const m = recordSheetModel(task, recs || []);
  const act = async (row, what) => {
    const ref = `${task.id}#${row.run}`;
    try {
      if (what === "keep") {
        const v = await askText({ title: `${ref} の保存期限`, message: "run の終了から: forever / 168h / 30m", defaultValue: "forever" });
        if (v === null) return;
        report(await harness.recordKeep(ref, v));
      } else if (what === "delete") {
        if (!(await askConfirm({ title: "PTY 記録を削除", message: `${ref} の PTY 記録を削除しますか?`, danger: true, confirmLabel: "削除" }))) return;
        await harness.recordDelete(ref, false);
        report(`record rm ${ref}`);
      } else {
        const name = recordDownloadName(task.id, row.run, what);
        report(`record get ${ref} (${what}): 取得中…`);
        triggerDownload(await harness.recordGet(ref, what, true), name);
        report(`record get ${ref}: ${name}`);
      }
      await load();
    } catch (e) {
      report(e.message, "error");
    }
  };
  const swap = async () => {
    try {
      await harness.recordSwitch(task.id, m.switchTo === "on");
      report(`record ${m.switchTo} ${task.id.slice(0, 12)}`);
      invoke("refreshSnapshot").catch(() => {});
      await load();
    } catch (e) { report(e.message, "error"); }
  };
  const label = { raw: "⤓ raw", asciicast: "⤓ .cast", text: "⤓ .txt", keep: "⏲ 期限", delete: "🗑 削除" };
  return html`<${Card} title="▤ PTY 記録" actions=${[
      m.switchTo ? html`<${Button} key="sw" needs=${m.switchTo === "on" ? "record on" : "record off"} onClick=${swap}>${m.switchTo === "on" ? "● PTY 記録を開始" : "■ PTY 記録を停止"}<//>` : null,
      html`<${RefreshButton} key="re" onRefresh=${load} />`,
    ].filter(Boolean)}>
    ${error ? html`<p class="session-muted">${error}</p>` : recs === null ? html`<p class="session-muted">読み込み中…</p>`
      : m.rows.length === 0 ? html`<p class="session-muted">PTY 記録なし</p>` : null}
    ${m.rows.map((row) => html`<div key=${row.run} class="session-record">
      <div class="session-mono session-record-row">${row.text}</div>
      <div class="session-record-actions">
        ${row.actions.map((a) => html`<${Button} key=${a} size="sm" needs=${{ delete: "RecordDelete", keep: "RecordKeep" }[a] || "RecordGet"} variant=${a === "delete" ? "danger" : "default"}
            onClick=${() => act(row, a)}>${label[a] || a}<//>`)}
      </div>
    </div>`)}
  <//>`;
}

function TranscriptsSection({ task }) {
  const [list, setList] = useState(null);
  const [files, setFiles] = useState(() => new Map());
  const [error, setError] = useState("");
  const load = async () => {
    const tok = transcriptLatest.begin();
    setError("");
    try {
      const l = await harness.transcriptSessions(task.id);
      if (transcriptLatest.current(tok)) { setList(l); setFiles(new Map()); }
    } catch (e) {
      if (transcriptLatest.current(tok)) setError(e.message);
    }
  };
  useEffect(() => { load(); }, [task.id]);
  const m = transcriptSheetModel(list, files);
  const toggleFiles = async (row) => {
    try {
      const next = new Map(files);
      if (row.files) next.delete(row.id);
      else next.set(row.id, await harness.transcriptFiles(task.id, row.id));
      setFiles(next);
    } catch (e) { report(e.message, "error"); }
  };
  const download = async (row, file) => {
    const what = `${row.id}${file ? "/" + file : ""}`;
    const name = transcriptDownloadName(task.id, row.agent, row.id, file);
    try {
      report(`transcript get ${what}: 取得中…`);
      triggerDownload(await harness.transcriptGet(task.id, row.id, file), name);
      report(`transcript get ${what}: ${name}`);
    } catch (e) { report(e.message, "error"); }
  };
  return html`<${Card} title="✎ 会話記録" actions=${[html`<${RefreshButton} key="re" onRefresh=${load} />`]}>
    ${error ? html`<p class="session-muted">${error}</p>` : list === null ? html`<p class="session-muted">読み込み中…</p>`
      : m.rows.length === 0 ? html`<p class="session-muted">会話記録なし</p>` : null}
    ${m.note ? html`<p class="session-muted">note: ${m.note}</p>` : null}
    ${m.rows.map((row) => html`<div key=${row.id} class="session-record">
      <div class="session-mono session-record-row">${row.text}</div>
      <div class="session-record-actions">
        <${Button} size="sm" onClick=${() => toggleFiles(row)}>${row.files ? "📂 閉じる" : "📂 ファイル"}<//>
        <${Button} size="sm" onClick=${() => download(row, "")}>⤓ .tar<//>
      </div>
      ${(row.files || []).map((f) => html`<div key=${f.name} class="session-record-file">
        <span class="session-mono">${f.text}</span>
        <${Button} size="sm" class="session-icon-btn" title="ダウンロード" onClick=${() => download(row, f.name)}>⤓<//>
      </div>`)}
    </div>`)}
  <//>`;
}

// RecordsView: the "records" screen, param = the task id.
export function RecordsView({ param }) {
  const task = useStore((s) => ((s.snap && s.snap.tasks) || []).find((t) => t.id === param) || null);
  if (!param) return html`<p class="session-muted">task が指定されていません</p>`;
  const t = task || { id: param };
  return html`<div class="session-records">
    <p class="session-mono session-muted">${param}</p>
    <${RecordsSection} task=${t} />
    <${TranscriptsSection} task=${t} />
  </div>`;
}
