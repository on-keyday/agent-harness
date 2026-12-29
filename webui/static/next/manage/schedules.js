// Schedules (manage:#14-18): the rows of `schedule ls`, and a schedule's
// detail (`schedule show`: definition, wait statistics, history with each
// time's zone and absolute instant) with Run now / ✎ Edit / Delete / task →.
// Every word is Go's (cli.Schedule*), arranged by scheduleRowModel /
// scheduleDetailModel. A bound task's events reload what is open, coalesced
// (scheduleEventRefresher).
import { useEffect, useMemo, useRef } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Badge } from "../kit/badge.js";
import { askConfirm } from "../kit/dialog.js";
import { invoke } from "../kernel/intents.js";
import { scheduleRowModel, scheduleDetailModel, scheduleEventRefresher, scheduleFailureLine } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { report } from "./state.js";
import { MasterDetail, ListHead, Loading, useLoad, useTaskLines } from "./screen.js";

// Reload hooks for the command line's `schedule …` (ctx.schedulesChanged).
const reloaders = new Set();
export function schedulesChanged() { for (const fn of [...reloaders]) fn(); }

function useReloadOn(reload) {
  const ref = useRef(reload);
  ref.current = reload;
  const refresher = useMemo(() => scheduleEventRefresher({ isOpen: () => true, load: async () => ref.current() }), []);
  useTaskLines((line) => refresher(line));
  useEffect(() => {
    const fn = () => ref.current();
    reloaders.add(fn);
    return () => reloaders.delete(fn);
  }, []);
}

function ScheduleList({ current }) {
  const st = useLoad(() => harness.scheduleList({}), []);
  useReloadOn(st.reload);
  const rows = (st.data && st.data.rows) || [];
  return html`<div>
    <${ListHead} title="Schedules" count=${st.data ? rows.length : undefined}
      newNeeds="ScheduleCreate" onNew=${() => invoke("navigate", "compose", "schedule")} onReload=${st.reload} />
    <${Loading} st=${st} />
    ${st.data && !rows.length ? html`<p class="manage-note">no schedules</p>` : null}
    <div class="manage-list">
      ${rows.map((r) => {
        const m = scheduleRowModel(r);
        return html`<${Row} key=${m.id} class=${m.id === current ? "manage-row-current" : ""}
          title=${html`<code>${m.id8}</code> ${m.cron}`}
          badges=${[html`<${Badge} key="t" tone=${m.taskLink ? "info" : "neutral"}>task=${m.taskText}<//>`]}
          meta=${[m.zone, `next=${m.next}`, `last=${m.last}`, m.agent, m.repo, `prompt=${m.about}`].map((t, i) => html`<span key=${i}>${t}</span>`)}
          onOpen=${() => invoke("navigate", "schedules", m.id)} />`;
      })}
    </div>
  </div>`;
}

function ScheduleDetail({ id }) {
  const st = useLoad(() => harness.scheduleShow(id, {}), [id]);
  const list = useLoad(() => harness.scheduleList({}), [id]);
  useReloadOn(() => { st.reload(); list.reload(); });
  const m = st.data ? scheduleDetailModel(st.data) : null;
  const row = ((list.data && list.data.rows) || []).map(scheduleRowModel).find((r) => r.id === id);
  const run = async () => {
    try { report(await harness.scheduleRun(id)); } catch (e) { report(scheduleFailureLine("schedule run", id, e), "error"); }
    invoke("refreshSnapshot").catch(() => {});
    st.reload();
  };
  const del = async () => {
    if (!await askConfirm({ title: "schedule を削除", message: `Delete schedule ${id}?\nIts task stays, and a run in progress is not cancelled.`, danger: true, confirmLabel: "🗑 Delete" })) return;
    try { report(await harness.scheduleDelete(id)); } catch (e) { report(scheduleFailureLine("schedule rm", id, e), "error"); return; }
    invoke("refreshSnapshot").catch(() => {});
    schedulesChanged();
    await invoke("navigate", "schedules", "");
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">schedule <code>${id.slice(0, 8)}</code></h2>
    <${Loading} st=${st} />
    ${m ? html`<pre class="manage-pre">${m.head.join("\n")}</pre>
      <p class="manage-note">${m.waits}</p>
      <h3 class="manage-h3">${m.historyTitle}</h3>
      <div class="manage-history">${m.history.map((h) => html`<div key=${h.n} class="manage-mono">${h.text}</div>`)}</div>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs="ScheduleRun" onClick=${run}>▶ Run now<//>
      <${Button} needs="ScheduleEdit" onClick=${() => invoke("navigate", "compose", `edit-schedule:${id}`)}>✎ Edit<//>
      ${row && row.taskLink ? html`<${Button} title="紐づいた task の詳細" onClick=${() => invoke("navigate", "task", row.taskId)}>task →<//>` : null}
      <${Button} onClick=${() => { st.reload(); list.reload(); }}>↻ 更新<//>
      <${Button} variant="danger" needs="ScheduleDelete" onClick=${del}>🗑 Delete<//>
    </div>
  </div>`;
}

export function SchedulesView({ param }) {
  return html`<${MasterDetail} view="schedules" detailId=${param}
    list=${html`<${ScheduleList} current=${param} />`}
    detail=${param ? html`<${ScheduleDetail} key=${param} id=${param} />` : null} />`;
}

// openSchedules: the intent (the task detail's ⏱ Schedule): the list, or one
// schedule's detail.
export function openSchedules(opts) {
  const id = typeof opts === "string" ? opts : (opts && opts.id) || "";
  return invoke("navigate", "schedules", id);
}
