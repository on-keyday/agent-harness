// The manage unit's dialogs that open over OTHER units' screens: re-grant /
// what-if, 親タスク変更, action 実行, Resume…, the runner picker. They are
// opened through intents from the task detail and the command line, where no
// manage view is on screen.
//
// ManageLayer draws them. Until the kernel's layers API lands (requested
// 2026-12-09; the supervisor accepted it) the manage views mount ManageLayer
// themselves, so these dialogs open from manage screens only; elsewhere the
// opener says so in a notice instead of failing silently. Only the FIRST
// mounted ManageLayer draws, so mounting it in the kernel layer as well as in
// a view never shows a dialog twice.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { pushNotice } from "../kit/notice.js";

const kinds = new Map(); // kind -> Component({...props, onClose})
let open = [];          // [{key, kind, props}]
let nextKey = 1;
const subs = new Set();
const hosts = [];
const publish = () => { for (const fn of [...subs]) fn(open); };

export function registerDialogKind(kind, Component) {
  if (kinds.has(kind)) throw new Error(`manage layer: ${kind} registered twice`);
  kinds.set(kind, Component);
}

// openManageDialog shows one dialog; a second of the same kind replaces the
// first (one re-grant at a time, as on the old page).
export function openManageDialog(kind, props) {
  if (!kinds.has(kind)) throw new Error(`manage layer: no dialog ${kind}`);
  if (!hosts.length) {
    pushNotice({ level: "warn", text: `この画面では manage の dialog(${kind})をまだ開けません(kernel の layer 待ち)。管理ハブの画面から操作してください` });
    return 0;
  }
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
  const [token] = useState(() => ({}));
  const [list, setList] = useState(open);
  const [, bump] = useState(0);
  useEffect(() => {
    hosts.push(token);
    subs.add(setList);
    const rehost = () => bump((n) => n + 1);
    subs.add(rehost);
    return () => {
      hosts.splice(hosts.indexOf(token), 1);
      subs.delete(setList);
      subs.delete(rehost);
      publish(); // the next host (if any) takes over
    };
  }, []);
  if (hosts[0] !== token) return null;
  return html`${list.map((d) => {
    const C = kinds.get(d.kind);
    return html`<${C} key=${d.key} ...${d.props} onClose=${() => closeManageDialog(d.key)} />`;
  })}`;
}
