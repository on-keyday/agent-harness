// The Users screen (users spec §7): the rows of `user ls`, the add / re-key
// form, disable and remove, and the one-time view of a login made here
// (credentials.js says where that text comes from and that nothing keeps it).
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { Dialog, askConfirm } from "../kit/dialog.js";
import { invoke } from "../kernel/intents.js";
import { getState } from "../kernel/store.js";
import { harness } from "./bridge.js";
import { report, errorText } from "./state.js";
import { issueUser } from "./credentials.js";
import { Shown, reloaders, credentialsChanged } from "./credentials_view.js";
import { ListHead, Loading, useLoad } from "./screen.js";

function changed() {
  invoke("refreshSnapshot").catch(() => {});
  credentialsChanged();
}

async function run(call) {
  try {
    report(await call());
  } catch (e) {
    report(errorText(e), "error");
  }
  changed();
}

const regrant = (id) => {
  const task = ((getState().snap || {}).tasks || []).find((t) => t.id === id);
  if (task) invoke("openRegrant", task);
};

function DisableDialog({ u, onClose }) {
  const [cancel, setCancel] = useState(false);
  const go = () => { onClose(); run(() => harness.userDisable(u.id, cancel)); };
  return html`<${Dialog} open size="sm" title=${`${u.name} を無効にする`} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>やめる<//>`, html`<${Button} key="g" variant="danger" onClick=${go}>無効にする<//>`]}>
    <p>${u.name} のログイン・schedule・credential が止まる。鍵を作り直すと戻せる。</p>
    <label class="manage-choice"><input type="checkbox" checked=${cancel} onChange=${(e) => setCancel(e.currentTarget.checked)} />
      <span>動いているタスク ${u.liveTasks} 件も cancel する(外すと動き続ける)</span></label>
  <//>`;
}

function UserList({ onAdd, onRekey }) {
  const st = useLoad(() => harness.userList({}), []);
  const [disabling, setDisabling] = useState(null);
  useEffect(() => { reloaders.add(st.reload); return () => reloaders.delete(st.reload); });
  const rows = (st.data && st.data.rows) || [];
  const remove = async (u) => {
    if (await askConfirm({ title: "ユーザーを削除", danger: true, confirmLabel: "✕ 削除", message: `${u.name} (${u.id.slice(0, 8)}) を消す?` })) run(() => harness.userRm(u.id));
  };
  return html`<div>
    <${ListHead} title="Users" count=${st.data ? rows.length : undefined} onNew=${onAdd} newLabel="＋ 追加" onReload=${st.reload} />
    <${Loading} st=${st} />
    ${st.data && !rows.length ? html`<p class="manage-note">ユーザーはいない。タスクはすべて operator のもの</p>` : null}
    <div class="manage-list">
      ${rows.map((u) => html`<div key=${u.id} class="manage-card-row">
        <${Row} title=${html`${u.name} <code>${u.id.slice(0, 8)}</code>`}
          badges=${[html`<${Badge} key="s" tone=${u.live ? "ok" : "muted"}>${u.live ? "有効" : "無効"}<//>`]}
          meta=${[`タスク ${u.tasks}(動作中 ${u.liveTasks})`, `runner ${u.runners}`, `最後のログイン ${u.lastUsed}`, `caps=${u.caps}`, `scope=${u.scope}`].map((t, i) => html`<span key=${i}>${t}</span>`)} />
        ${u.live && !u.runners ? html`<p class="manage-warn">接続中の runner がこのユーザーのタスクを受けない。Runners で割り当てる</p>` : null}
        <div class="manage-actions">
          <${Button} size="sm" onClick=${() => invoke("showUserTasks", u.id)}>☰ タスク<//>
          <${Button} size="sm" onClick=${() => onRekey(u)}>${u.live ? "⟳ 鍵を作り直す…" : "⟳ 有効に戻す…"}<//>
          ${u.live ? html`<${Button} size="sm" onClick=${() => regrant(u.id)}>🔑 caps/scope…<//>
            <${Button} size="sm" variant="danger" onClick=${() => setDisabling(u)}>無効にする…<//>`
            : html`<${Button} size="sm" variant="danger" onClick=${() => remove(u)}>✕ 削除<//>`}
        </div>
      </div>`)}
    </div>
    ${disabling ? html`<${DisableDialog} u=${disabling} onClose=${() => setDisabling(null)} />` : null}
  </div>`;
}

function UserForm({ user, onDone, onCancel }) {
  const [name, setName] = useState(user ? user.name : "");
  const [own, setOwn] = useState(false);
  const [pubkey, setPubkey] = useState("");
  const [err, setErr] = useState("");
  const submit = async () => {
    setErr("");
    if (own && !pubkey.trim()) { setErr("公開鍵を入れる"); return; }
    try {
      const model = await issueUser({ mode: user ? "rekey" : "add", user: name, pubkey: own ? pubkey : "" });
      changed();
      onDone(model);
    } catch (e) {
      setErr(errorText(e));
      report(errorText(e), "error");
    }
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">${user ? `${user.name} の鍵を作り直す` : "ユーザーを追加"}</h2>
    ${user ? html`<p class="manage-note">古い鍵はすぐ止まる。caps・scope・タスクはそのまま</p>`
      : html`<${Field} label="名前" hint="英小文字・数字・-">
        <input type="text" value=${name} autocomplete="off" autocapitalize="none" spellcheck="false" onInput=${(e) => setName(e.currentTarget.value)} />
      <//>`}
    <div class="manage-radios" role="radiogroup" aria-label="鍵">
      <label class="manage-choice"><input type="radio" name="manage-user-key" checked=${!own} onChange=${() => setOwn(false)} />
        <span>この画面で作る(ログインリンクと鍵を 1 回だけ表示する)</span></label>
      <label class="manage-choice"><input type="radio" name="manage-user-key" checked=${own} onChange=${() => setOwn(true)} />
        <span>本人が作った公開鍵を登録する</span></label>
    </div>
    ${own ? html`<${Field} label="公開鍵" hint="64 hex。本人が harness-cli credential keygen --out FILE で作る">
      <input type="text" value=${pubkey} autocomplete="off" spellcheck="false" onInput=${(e) => setPubkey(e.currentTarget.value)} />
    <//>` : null}
    ${user ? null : html`<p class="manage-note">持てる caps はすべて付く。絞るときは追加した後に 🔑 caps/scope…</p>`}
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" onClick=${submit}>${user ? "⟳ 作り直す" : "＋ 追加"}<//>
      <${Button} onClick=${onCancel}>キャンセル<//>
    </div>
  </div>`;
}

export function UsersView() {
  // view: {kind: "list"} | {kind: "form", user?} | {kind: "shown", model}
  const [view, setView] = useState({ kind: "list" });
  const toList = () => setView({ kind: "list" });
  return html`<div class="manage-screen">
    ${view.kind === "list" ? html`<${UserList} onAdd=${() => setView({ kind: "form" })} onRekey=${(user) => setView({ kind: "form", user })} />` : null}
    ${view.kind === "form" ? html`<${UserForm} user=${view.user} onDone=${(model) => setView({ kind: "shown", model })} onCancel=${toList} />` : null}
    ${view.kind === "shown" ? html`<${Shown} model=${view.model} onBack=${toList} />` : null}
  </div>`;
}
