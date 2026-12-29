// The Users screen (users spec §7, OIDC login spec §7): the rows of `user ls`,
// the add / re-key form, disable, enable and remove, how each user logs in with
// invite / unlink / end, and the one-time view of a login or an invitation made
// here (credentials.js says where that text comes from and that nothing keeps it).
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
import { issueUser, inviteUser } from "./credentials.js";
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

function ExpiryDialog({ u, onClose }) {
  const [ttl, setTtl] = useState("30d");
  const [err, setErr] = useState("");
  const go = async (words) => {
    try {
      report(await harness.userExpiry([u.id, ...words]));
      onClose();
      changed();
    } catch (e) {
      setErr(errorText(e));
    }
  };
  return html`<${Dialog} open size="sm" title=${`${u.name} の期限`} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>やめる<//>`,
        u.expires ? html`<${Button} key="n" needs="UserExpiry" onClick=${() => go(["--never"])}>期限をなくす<//>` : null,
        html`<${Button} key="g" variant="primary" needs="UserExpiry" onClick=${() => go(["--ttl", ttl.trim()])}>設定する<//>`]}>
    <p>いまの期限: ${u.expires || "なし"}。期限が来ると「無効にする」と同じになる。動いているタスクは止まらない。${u.status === "expired" ? "期限切れのユーザーは、期限を直すとすぐ有効に戻る。" : ""}</p>
    <${Field} label="いまから" hint="30d、12h など">
      <input type="text" value=${ttl} autocomplete="off" autocapitalize="none" spellcheck="false" onInput=${(e) => setTtl(e.currentTarget.value)} />
    <//>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
  <//>`;
}

function DisableDialog({ u, onClose }) {
  const [cancel, setCancel] = useState(false);
  const go = () => { onClose(); run(() => harness.userDisable(u.id, cancel)); };
  return html`<${Dialog} open size="sm" title=${`${u.name} を無効にする`} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>やめる<//>`, html`<${Button} key="g" variant="danger" onClick=${go}>無効にする<//>`]}>
    <p>${u.name} のログイン・schedule・credential が止まる。「有効に戻す」で戻せる。</p>
    <label class="manage-choice"><input type="checkbox" checked=${cancel} onChange=${(e) => setCancel(e.currentTarget.checked)} />
      <span>動いているタスク ${u.liveTasks} 件も cancel する(外すと動き続ける)</span></label>
  <//>`;
}

// Access is how a user logs in: their key, the identities linked to them and
// the logins made through those. Absent when the server does not show it.
function Access({ u }) {
  const a = u.access;
  if (!a) return null;
  const unlink = async (l) => {
    const from = l.provider || l.issuer;
    if (await askConfirm({ title: "紐づけを外す", danger: true, confirmLabel: "外す",
      message: `${u.name} と ${from} のアカウント ${l.email || l.subject} の紐づけを外す?\nそこからのログインはすぐ終わる。もう一度紐づけるには招待が要る。` })) run(() => harness.userUnlink([u.id, l.issuer]));
  };
  const end = (l) => run(() => harness.userLogins([u.id, "--end", l.id]));
  const ways = [a.hasKey && "鍵", ...a.links.map((l) => l.provider || "未設定のプロバイダー")].filter(Boolean);
  return html`<div>
    ${a.noWayIn ? html`<p class="manage-warn">ログインする手段がない。招待するか、鍵を作り直す</p>` : null}
    <details>
      <summary>ログイン手段: ${ways.join("、") || "なし"} · ログイン中 ${a.logins.length}${a.inviteExpires ? ` · 招待中(${a.inviteExpires} まで)` : ""}</summary>
      ${a.links.map((l) => html`<div key=${l.issuer} class="manage-row-inline">
        <span>🔗 ${l.provider || l.issuer} ${l.email || l.subject}(${l.linkedAt} から)</span>
        <${Button} size="sm" variant="danger" needs="UserUnlink" onClick=${() => unlink(l)}>紐づけを外す…<//>
      </div>`)}
      ${a.logins.map((l) => html`<div key=${l.id} class="manage-row-inline">
        <span><code>${l.id}</code> ${l.provider} · ${l.surface} · ${l.createdAt} から ${l.expiresAt} まで</span>
        <${Button} size="sm" variant="danger" onClick=${() => end(l)}>終わらせる<//>
      </div>`)}
      ${!a.links.length && !a.logins.length ? html`<p class="manage-note">紐づいたアカウントもログインもない</p>` : null}
    </details>
  </div>`;
}

function UserList({ onAdd, onRekey, onShown }) {
  const st = useLoad(() => harness.userList({}), []);
  const [disabling, setDisabling] = useState(null);
  const [expiring, setExpiring] = useState(null);
  useEffect(() => { reloaders.add(st.reload); return () => reloaders.delete(st.reload); });
  const rows = (st.data && st.data.rows) || [];
  const remove = async (u) => {
    if (await askConfirm({ title: "ユーザーを削除", danger: true, confirmLabel: "✕ 削除", message: `${u.name} (${u.id.slice(0, 8)}) を消す?` })) run(() => harness.userRm(u.id));
  };
  const invite = async (u) => {
    try { onShown(await inviteUser(u.id)); } catch (e) { report(errorText(e), "error"); }
    changed();
  };
  return html`<div>
    <${ListHead} title="Users" count=${st.data ? rows.length : undefined} newNeeds="operator" onNew=${onAdd} newLabel="＋ 追加" onReload=${st.reload} />
    <${Loading} st=${st} />
    ${st.data && !rows.length ? html`<p class="manage-note">ユーザーはいない。タスクはすべて operator のもの</p>` : null}
    <div class="manage-list">
      ${rows.map((u) => html`<div key=${u.id} class="manage-card-row">
        <${Row} title=${html`${u.name} <code>${u.id.slice(0, 8)}</code>`}
          badges=${[html`<${Badge} key="s" tone=${u.live ? "ok" : "muted"}>${u.live ? "有効" : u.status === "expired" ? "期限切れ" : "無効"}<//>`]}
          meta=${[`期限 ${u.expires || "なし"}`, `タスク ${u.tasks}(動作中 ${u.liveTasks})`, `runner ${u.runners}`, `最後のログイン ${u.lastUsed}`, `caps=${u.caps}`, `scope=${u.scope}`].map((t, i) => html`<span key=${i}>${t}</span>`)} />
        ${u.live && !u.runners ? html`<p class="manage-warn">接続中の runner がこのユーザーのタスクを受けない。Runners で割り当てる</p>` : null}
        <${Access} u=${u} />
        <div class="manage-actions">
          <${Button} size="sm" onClick=${() => invoke("showUserTasks", u.id)}>☰ タスク<//>
          <${Button} size="sm" needs="operator" onClick=${() => onRekey(u)}>⟳ 鍵を作り直す…<//>
          <${Button} size="sm" needs="UserExpiry" onClick=${() => setExpiring(u)}>⏳ 期限…<//>
          ${u.live ? html`<${Button} size="sm" needs="UserInvite" onClick=${() => invite(u)}>✉ 招待<//>
            <${Button} size="sm" needs="operator" onClick=${() => regrant(u.id)}>🔑 caps/scope…<//>
            <${Button} size="sm" variant="danger" needs="operator" onClick=${() => setDisabling(u)}>無効にする…<//>`
            : html`${u.status === "expired" ? null : html`<${Button} size="sm" needs="UserEnable" onClick=${() => run(() => harness.userEnable([u.id]))}>有効に戻す<//>`}
            <${Button} size="sm" variant="danger" needs="operator" onClick=${() => remove(u)}>✕ 削除<//>`}
        </div>
      </div>`)}
    </div>
    ${expiring ? html`<${ExpiryDialog} u=${expiring} onClose=${() => setExpiring(null)} />` : null}
    ${disabling ? html`<${DisableDialog} u=${disabling} onClose=${() => setDisabling(null)} />` : null}
  </div>`;
}

function UserForm({ user, onDone, onCancel }) {
  const [name, setName] = useState(user ? user.name : "");
  const [how, setHow] = useState("make"); // make | own | invite
  const own = how === "own";
  const [pubkey, setPubkey] = useState("");
  const [ttl, setTtl] = useState("");
  const [err, setErr] = useState("");
  const submit = async () => {
    setErr("");
    if (own && !pubkey.trim()) { setErr("公開鍵を入れる"); return; }
    try {
      const model = await issueUser({ mode: user ? "rekey" : "add", user: name, pubkey: own ? pubkey : "", invite: how === "invite", ttl: ttl.trim() });
      changed();
      onDone(model);
    } catch (e) {
      setErr(errorText(e));
      report(errorText(e), "error");
    }
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">${user ? `${user.name} の鍵を作り直す` : "ユーザーを追加"}</h2>
    ${user ? html`<p class="manage-note">古い鍵も今のログインもすぐ止まる。IdP の紐づけ・caps・scope・タスクはそのまま</p>`
      : html`<${Field} label="名前" hint="英小文字・数字・-">
        <input type="text" value=${name} autocomplete="off" autocapitalize="none" spellcheck="false" onInput=${(e) => setName(e.currentTarget.value)} />
      <//>`}
    <div class="manage-radios" role="radiogroup" aria-label="鍵">
      <label class="manage-choice"><input type="radio" name="manage-user-key" checked=${how === "make"} onChange=${() => setHow("make")} />
        <span>この画面で作る(ログインリンクと鍵を 1 回だけ表示する)</span></label>
      <label class="manage-choice"><input type="radio" name="manage-user-key" checked=${own} onChange=${() => setHow("own")} />
        <span>本人が作った公開鍵を登録する</span></label>
      ${user ? null : html`<label class="manage-choice"><input type="radio" name="manage-user-key" checked=${how === "invite"} onChange=${() => setHow("invite")} />
        <span>鍵を作らず、IdP でログインする招待リンクを出す</span></label>`}
    </div>
    ${own ? html`<${Field} label="公開鍵" hint="64 hex。本人が harness-cli credential keygen --out FILE で作る">
      <input type="text" value=${pubkey} autocomplete="off" spellcheck="false" onInput=${(e) => setPubkey(e.currentTarget.value)} />
    <//>` : null}
    <${Field} label="期限" hint=${user ? "いまから 30d、12h など。空なら今の期限のまま" : "いまから 30d、12h など。空なら期限なし"}>
      <input type="text" value=${ttl} autocomplete="off" autocapitalize="none" spellcheck="false" onInput=${(e) => setTtl(e.currentTarget.value)} />
    <//>
    ${user ? null : html`<p class="manage-note">持てる caps はすべて付く。絞るときは追加した後に 🔑 caps/scope…</p>`}
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs="operator" onClick=${submit}>${user ? "⟳ 作り直す" : "＋ 追加"}<//>
      <${Button} onClick=${onCancel}>キャンセル<//>
    </div>
  </div>`;
}

export function UsersView() {
  // view: {kind: "list"} | {kind: "form", user?} | {kind: "shown", model}
  const [view, setView] = useState({ kind: "list" });
  const toList = () => setView({ kind: "list" });
  return html`<div class="manage-screen">
    ${view.kind === "list" ? html`<${UserList} onAdd=${() => setView({ kind: "form" })} onRekey=${(user) => setView({ kind: "form", user })} onShown=${(model) => setView({ kind: "shown", model })} />` : null}
    ${view.kind === "form" ? html`<${UserForm} user=${view.user} onDone=${(model) => setView({ kind: "shown", model })} onCancel=${toList} />` : null}
    ${view.kind === "shown" ? html`<${Shown} model=${view.model} onBack=${toList} />` : null}
  </div>`;
}
