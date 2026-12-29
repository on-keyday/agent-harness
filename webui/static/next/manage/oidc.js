// The login-provider screen (OIDC login spec §7): `oidc ls`, a form for the
// public URL and the login lifetime, and one for a provider. A change that
// would end somebody's login comes back with who that is, and is sent again
// with --force once confirmed. The client secret is write-only: credentials.js.
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { askConfirm } from "../kit/dialog.js";
import { harness } from "./bridge.js";
import { report, errorText } from "./state.js";
import { saveProvider } from "./credentials.js";
import { reloaders, credentialsChanged } from "./credentials_view.js";
import { ListHead, Loading, useLoad } from "./screen.js";

const confirmAffected = (affected) => askConfirm({ title: "ログインできなくなるユーザーがいる", danger: true, confirmLabel: "それでも実行",
  message: `${affected}\nこのプロバイダーからのログインはすぐ終わる。` });

async function removeProvider(p) {
  if (!await askConfirm({ title: "プロバイダーを削除", danger: true, confirmLabel: "✕ 削除", message: `${p.name} (${p.issuer}) を消す?\nここからのログインはすぐ終わる。` })) return;
  try {
    let r = await harness.oidcProviderRm([p.name]);
    if (r.affected) {
      if (!await confirmAffected(r.affected)) return;
      r = await harness.oidcProviderRm([p.name, "--force"]);
    }
    report(r.text);
  } catch (e) {
    report(errorText(e), "error");
  }
  credentialsChanged();
}

const text = (value, set, more = {}) => html`<input type="text" value=${value} autocomplete="off" autocapitalize="none" spellcheck="false" ...${more} onInput=${(e) => set(e.currentTarget.value)} />`;

function SettingsForm({ conf, onDone, onCancel }) {
  const [url, setUrl] = useState(conf.publicUrl);
  const [ttl, setTtl] = useState(conf.loginTtl);
  const [err, setErr] = useState("");
  const submit = async () => {
    setErr("");
    const tokens = [];
    if (url.trim() && url.trim() !== conf.publicUrl) tokens.push("--public-url", url.trim());
    if (ttl.trim() && ttl.trim() !== conf.loginTtl) tokens.push("--login-ttl", ttl.trim());
    if (!tokens.length) { onDone(); return; }
    try {
      report(await harness.oidcSet(tokens));
      credentialsChanged();
      onDone();
    } catch (e) { setErr(errorText(e)); }
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">公開 URL とログイン期限</h2>
    <${Field} label="公開 URL" hint="ブラウザからこのサーバーに届く https の URL。リダイレクト URI と招待リンクに使う">${text(url, setUrl, { placeholder: "https://harness.example.com" })}<//>
    <${Field} label="ログイン期限" hint="例: 7d、12h。短くすると今のログインも縮む。長くしても今のログインは延びない">${text(ttl, setTtl)}<//>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs="OidcSet" onClick=${submit}>保存<//>
      <${Button} onClick=${onCancel}>キャンセル<//>
    </div>
  </div>`;
}

function ProviderForm({ provider, onDone, onCancel }) {
  const p = provider || { name: "", issuer: "", clientId: "", scopes: "", confidential: false };
  const [f, setF] = useState({ name: p.name, issuer: p.issuer, clientId: p.clientId, scopes: p.scopes, key: "", dropKey: false, check: true });
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const submit = async () => {
    setErr("");
    if (!f.name.trim()) { setErr("名前を入れる"); return; }
    setBusy(true);
    try {
      let r = await saveProvider(f, false);
      if (r.affected && await confirmAffected(r.affected)) r = await saveProvider(f, true);
      if (!r.affected) { credentialsChanged(); onDone(); return; }
    } catch (e) { setErr(errorText(e)); }
    setBusy(false);
  };
  return html`<div class="manage-detail">
    <h2 class="manage-h">${provider ? `${p.name} を変更` : "プロバイダーを追加"}</h2>
    ${provider ? null : html`<${Field} label="名前" hint="英小文字・数字・-。ログインボタンに出る">${text(f.name, set("name"))}<//>`}
    <${Field} label="Issuer" hint="discovery document に書かれているとおりの URL">${text(f.issuer, set("issuer"), { placeholder: "https://id.example.com/realms/main" })}<//>
    <${Field} label="Client ID">${text(f.clientId, set("clientId"))}<//>
    <${Field} label="Client シークレット" hint=${p.confidential ? "空なら今のものを使い続ける。保存済みの値は表示できない" : "空ならなし(PKCE だけ)"}>
      <input type="password" value=${f.key} autocomplete="new-password" disabled=${f.dropKey} onInput=${(e) => set("key")(e.currentTarget.value)} />
    <//>
    ${p.confidential ? html`<label class="manage-choice"><input type="checkbox" checked=${f.dropKey} onChange=${(e) => set("dropKey")(e.currentTarget.checked)} /><span>保存済みのシークレットを消す</span></label>` : null}
    <${Field} label="Scopes" hint="カンマ区切り。openid が要る">${text(f.scopes, set("scopes"), { placeholder: "openid,email" })}<//>
    <label class="manage-choice"><input type="checkbox" checked=${f.check} onChange=${(e) => set("check")(e.currentTarget.checked)} /><span>保存する前に discovery document を読んで確かめる</span></label>
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
    <div class="manage-actions">
      <${Button} variant="primary" needs="OidcProviderSet" disabled=${busy} onClick=${submit}>${busy ? "確認中…" : "保存"}<//>
      <${Button} onClick=${onCancel}>キャンセル<//>
    </div>
  </div>`;
}

function ProviderList({ onSettings, onProvider }) {
  const st = useLoad(() => harness.oidcList({}), []);
  useEffect(() => { reloaders.add(st.reload); return () => reloaders.delete(st.reload); });
  const conf = st.data && st.data.conf;
  return html`<div>
    <${ListHead} title="ログインに使う IdP" count=${conf ? conf.providers.length : undefined} newNeeds="OidcProviderSet" onNew=${() => onProvider(null)} newLabel="＋ 追加" onReload=${st.reload} />
    <${Loading} st=${st} />
    ${conf ? html`<div class="manage-card-row">
      ${conf.publicUrl ? html`<p>公開 URL <code>${conf.publicUrl}</code></p>
        <p>リダイレクト URI(IdP 側に登録する) <code>${conf.redirectUri}</code></p>`
        : html`<p class="manage-warn">公開 URL が未設定なので、誰も IdP からログインできない</p>`}
      <p>ログイン期限 ${conf.loginTtl}</p>
      <div class="manage-actions"><${Button} size="sm" needs="OidcSet" onClick=${() => onSettings(conf)}>公開 URL・期限を変更…<//></div>
    </div>
    ${conf.providers.length ? null : html`<p class="manage-note">IdP は設定されていない。ユーザーは鍵だけでログインする</p>`}
    <div class="manage-list">
      ${conf.providers.map((p) => html`<div key=${p.name} class="manage-card-row">
        <${Row} title=${p.name}
          badges=${[html`<${Badge} key="s" tone=${p.confidential ? "ok" : "muted"}>${p.confidential ? "シークレットあり" : "シークレットなし"}<//>`]}
          meta=${[p.issuer, `client_id=${p.clientId}`, `scopes=${p.scopes}`, `ユーザー ${p.users.length}${p.users.length ? `: ${p.users.map((u) => `${u.name}(ログイン ${u.logins})`).join("、")}` : ""}`].map((t, i) => html`<span key=${i}>${t}</span>`)} />
        <div class="manage-actions">
          <${Button} size="sm" needs="OidcProviderSet" onClick=${() => onProvider(p)}>変更…<//>
          <${Button} size="sm" variant="danger" needs="OidcProviderRm" onClick=${() => removeProvider(p)}>✕ 削除…<//>
        </div>
      </div>`)}
    </div>` : null}
  </div>`;
}

export function OIDCView() {
  // view: {kind: "list"} | {kind: "settings", conf} | {kind: "provider", provider}
  const [view, setView] = useState({ kind: "list" });
  const toList = () => setView({ kind: "list" });
  return html`<div class="manage-screen">
    ${view.kind === "list" ? html`<${ProviderList} onSettings=${(conf) => setView({ kind: "settings", conf })} onProvider=${(provider) => setView({ kind: "provider", provider })} />` : null}
    ${view.kind === "settings" ? html`<${SettingsForm} conf=${view.conf} onDone=${toList} onCancel=${toList} />` : null}
    ${view.kind === "provider" ? html`<${ProviderForm} provider=${view.provider} onDone=${toList} onCancel=${toList} />` : null}
  </div>`;
}
