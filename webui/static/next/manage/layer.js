// The manage unit's layer (architecture spec A24, kernel/layers.js): the
// dialogs that open over ANY screen — re-grant / what-if, 親タスク変更,
// action 実行, Resume…, the runner picker. They are opened through intents
// from the task detail and the command line, where no manage view is on
// screen. The shell mounts ManageLayer always (index.js registers it); the
// open dialogs are this file's state.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";

const kinds = new Map(); // kind -> Component({...props, onClose})
let open = [];          // [{key, kind, props}]
let nextKey = 1;
const subs = new Set();
const publish = () => { for (const fn of [...subs]) fn(open); };

export function registerDialogKind(kind, Component) {
  if (kinds.has(kind)) throw new Error(`manage layer: ${kind} registered twice`);
  kinds.set(kind, Component);
}

// openManageDialog shows one dialog; a second of the same kind replaces the
// first (one re-grant at a time, as on the old page).
export function openManageDialog(kind, props) {
  if (!kinds.has(kind)) throw new Error(`manage layer: no dialog ${kind}`);
  const key = nextKey++;
  open = [...open.filter((d) => d.kind !== kind), { key, kind, props }];
  publish();
  return key;
}

export function closeManageDialog(key) {
  const next = open.filter((d) => d.key !== key);
  if (next.length !== open.length) { open = next; publish(); }
}

export function ManageLayer() {
  const [list, setList] = useState(open);
  useEffect(() => { subs.add(setList); setList(open); return () => subs.delete(setList); }, []);
  return html`${list.map((d) => {
    const C = kinds.get(d.kind);
    return html`<div key=${d.key} class="manage-dlg"><${C} ...${d.props} onClose=${() => closeManageDialog(d.key)} /></div>`;
  })}`;
}
