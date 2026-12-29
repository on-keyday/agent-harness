// The Credentials screen (manage:#27-31): the rows of `credential ls` with
// ⧉ Copy id / ✕ Revoke / ⟳ Re-key…, the issue / re-key form (a public key
// pasted, or a pair generated here), and the one-time view of a generated
// key. That view's text lives in this component's state only: leaving the
// screen unmounts it and drops it (credentials.js says where it comes from).
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { askConfirm } from "../kit/dialog.js";
import { writeText } from "../kit/clipboard.js";
import { invoke } from "../kernel/intents.js";
import { credentialRowModel, triggerDownload } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { report, errorText, capDefs, scopeSpec } from "./state.js";
import { newAuthority, capsLabelOf, scopeText } from "./caps_model.js";
import { issueCredential, receive } from "./credentials.js";
import { AuthorityBlock } from "./authority.js";
import { ListHead, Loading, useLoad } from "./screen.js";

export const reloaders = new Set(); // the Users list too
// credentialsChanged: a typed credential verb changed the list. Only the list
// reloads: a one-time view on screen is never replaced under the operator.
export function credentialsChanged() { for (const fn of [...reloaders]) fn(); }

// revokeCredential: the screen's and the task detail's revoke (the intent).
export async function revokeCredential(id) {
  if (!await askConfirm({ title: "credential を失効", danger: true, confirmLabel: "✕ Revoke",
    message: `Revoke credential ${String(id).slice(0, 8)}?\nIts connections close and its next handshake is refused. Re-key brings the id back with a new key.` })) return false;
  try {
    report(await harness.credentialRevoke(id));
  } catch (e) {
    report(errorText(e), "error");
    return false;
  }
  invoke("refreshSnapshot").catch(() => {});
  credentialsChanged();
  return true;
}

function CopyButton({ text, label = "⧉ Copy id" }) {
  const [said, setSaid] = useState("");
  const copy = async () => {
    const ok = await writeText(text);
    setSaid(ok ? "✓ copied" : "copy failed");
    setTimeout(() => setSaid(""), 1200);
  };
  return html`<${Button} size="sm" onClick=${copy}>${said || label}<//>`;
}

function CredentialList({ onRekey, onNew }) {
  const st = useLoad(() => harness.credentialList({}), []);
  useEffect(() => { reloaders.add(st.reload); return () => reloaders.delete(st.reload); });
  const rows = (st.data && st.data.rows) || [];
  return html`<div>
    <${ListHead} title="Credentials" count=${st.data ? rows.length : undefined} newNeeds="CredentialIssue" onNew=${onNew} newLabel="＋ 発行" onReload=${st.reload} />
    <${Loading} st=${st} />
    ${st.data && !rows.length ? html`<p class="manage-note">no credentials — ＋ 発行 makes one</p>` : null}
    <div class="manage-list">
      ${rows.map((r) => {
        const m = credentialRowModel(r);
        return html`<div key=${m.id} class="manage-card-row">
          <${Row} title=${html`<code>${m.id8}</code> ${m.name}`}
            badges=${[html`<${Badge} key="s" tone=${m.live ? "ok" : "muted"}>${m.status}<//>`]}
            meta=${[`expires=${m.expires}`, `last_used=${m.lastUsed}`, `caps=${m.caps}`, `scope=${m.scope}`].map((t, i) => html`<span key=${i}>${t}</span>`)} />
          <div class="manage-actions">
            <${CopyButton} text=${m.id} />
            <${Button} size="sm" needs="CredentialRekey" onClick=${() => onRekey(m.id)}>⟳ Re-key…<//>
            ${m.live ? html`<${Button} size="sm" variant="danger" needs="Cancel" onClick=${() => revokeCredential(m.id)}>✕ Revoke<//>` : null}
          </div>
        </div>`;
      })}
    </div>
  </div>`;
}

const EXCLUDED = ["credential_issue", "schedule_edit"]; // D14: never held by a credential

function CredentialForm({ mode, id, onDone, onCancel }) {
  const [ttl, setTtl] = useState("");
  const [name, setName] = useState("");
  const [key, setKey] = useState("generate");
  const [pubkey, setPubkey] = useState("");
  const [authority, setAuthority] = useState(newAuthority);
  const [err, setErr] = useState("");
  const rekey = mode === "rekey";
  const submit = async () => {
    setErr("");
    try {
      const model = await issueCredential({
        mode, id, ttl, name, key, pubkey,
        caps: rekey ? "" : capsLabelOf(capDefs(), authority.caps),
        scope: rekey ? "" : scopeText(authority.scope, scopeSpec, false),
      });
      invoke("refreshSnapshot").catch(() => {});
      credentialsChanged();
      onDone(model);
    } catch (e) {
      setErr(errorText(e));
      report(errorText(e), "error");
    }
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">${rekey ? `credential rekey ${id.slice(0, 8)}` : "credential new"}</h2>
    <${Field} label="ttl" hint="30d, 12h, 1d12h — 必須、最大 90d">
      <input type="text" value=${ttl} autocomplete="off" spellcheck="false" onInput=${(e) => setTtl(e.currentTarget.value)} />
    <//>
    ${rekey ? null : html`<${Field} label="name" hint="credential ls に出る名前(任意、64 バイトまで)">
      <input type="text" value=${name} autocomplete="off" spellcheck="false" onInput=${(e) => setName(e.currentTarget.value)} />
    <//>`}
    <div class="manage-radios" role="radiogroup" aria-label="鍵">
      <label class="manage-choice"><input type="radio" name="manage-cred-key" checked=${key === "generate"} onChange=${() => setKey("generate")} />
        <span>この画面で鍵の組を作る(1 回だけ表示し、コピーとダウンロードができる)</span></label>
      <label class="manage-choice"><input type="radio" name="manage-cred-key" checked=${key === "pubkey"} onChange=${() => setKey("pubkey")} />
        <span>使う側の公開鍵を登録する</span></label>
    </div>
    ${key === "pubkey" ? html`<${Field} label="public key" hint="64 hex。使う host で harness-cli credential keygen --out FILE">
      <input type="text" value=${pubkey} autocomplete="off" spellcheck="false" onInput=${(e) => setPubkey(e.currentTarget.value)} />
    <//>` : null}
    ${rekey ? html`<p class="manage-note">re-key は記録済みの caps と scope を保ち、古い鍵はすぐ止まる。狭めるときはコマンド欄で ${"credential rekey <id> --ttl … --caps … --scope …"}</p>`
      : html`<p class="manage-note">caps と scope: 自分の権限まで。credential_issue と schedule_edit は credential には付かない</p>
        <${AuthorityBlock} value=${authority} onChange=${setAuthority} excludeCaps=${EXCLUDED}
          scopeLabels=${{ ids: "scope に入れるタスク", visIds: "見えるだけのタスク" }} />`}
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs=${rekey ? "CredentialRekey" : "CredentialIssue"} onClick=${submit}>${rekey ? "⟳ Re-key" : "＋ 発行"}<//>
      <${Button} onClick=${onCancel}>キャンセル<//>
    </div>
  </div>`;
}

export function Shown({ model, onBack }) {
  const [said, setSaid] = useState("");
  if (model.kind === "issued") {
    return html`<div class="manage-detail">
      <h2 class="manage-h">${model.title}</h2>
      <pre class="manage-pre">${model.text}</pre>
      <${Button} onClick=${onBack}>← 一覧<//>
    </div>`;
  }
  const copy = async () => setSaid((await writeText(model.value)) ? "✓ copied" : "copy failed");
  const download = () => triggerDownload(new TextEncoder().encode(model.value + "\n"), model.filename);
  return html`<div class="manage-detail">
    <h2 class="manage-h">${model.title}</h2>
    <p>${model.head}</p>
    <p class="manage-warn">${model.once}</p>
    ${model.login ? html`<p class="manage-label">ログインリンク</p>
      <pre class="manage-pre manage-once">${model.login}</pre>
      <div class="manage-actions"><${CopyButton} text=${model.login} label="⧉ リンクをコピー" /></div>
      <p class="manage-label">鍵</p>` : null}
    <pre class="manage-pre manage-once">${model.value}</pre>
    <div class="manage-actions">
      <${Button} variant="primary" onClick=${copy}>${said || "⧉ Copy"}<//>
      <${Button} onClick=${download}>⤓ Download<//>
      <${Button} onClick=${onBack}>← 一覧(この表示は消える)<//>
    </div>
    <p class="manage-note">${model.hint}</p>
  </div>`;
}

export function CredentialsView({ param }) {
  // view: {kind: "list"} | {kind: "form", mode, id} | {kind: "shown", model}
  const [view, setView] = useState(() => (param ? { kind: "form", mode: "rekey", id: param } : { kind: "list" }));
  useEffect(() => receive((model) => setView({ kind: "shown", model })), []);
  useEffect(() => { if (param) setView({ kind: "form", mode: "rekey", id: param }); }, [param]);
  const toList = () => { setView({ kind: "list" }); if (param) invoke("navigate", "credentials", ""); };
  return html`<div class="manage-screen">
    ${view.kind === "list" ? html`<${CredentialList} onNew=${() => setView({ kind: "form", mode: "new", id: "" })}
        onRekey=${(id) => setView({ kind: "form", mode: "rekey", id })} />` : null}
    ${view.kind === "form" ? html`<${CredentialForm} key=${view.mode + view.id} mode=${view.mode} id=${view.id}
        onDone=${(model) => setView({ kind: "shown", model })} onCancel=${toList} />` : null}
    ${view.kind === "shown" ? html`<${Shown} model=${view.model} onBack=${toList} />` : null}
  </div>`;
}

// openCredentials: the intent. {rekey: id} opens the re-key form for it.
export function openCredentials(opts) {
  return invoke("navigate", "credentials", (opts && opts.rekey) || "");
}
