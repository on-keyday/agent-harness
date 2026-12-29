// The login screen and the login's own dialog (login_model.js does the work).
import { useEffect, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Dialog } from "../kit/dialog.js";
import { useSlice } from "./use_store.js";
import { login, loginState } from "./runtime.js";

// loginNeeded: the page was opened with an invitation, a login did not finish,
// or the server refused what the page connects with ("closed" is that, and only
// that: a lost connection is "reconnecting").
export function loginNeeded(conn, st) {
  return st.invited || !!st.problem || conn.phase === "closed";
}

export function LoginView() {
  const st = useSlice(loginState);
  const [names, setNames] = useState(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState("");
  useEffect(() => {
    let live = true;
    login.providers().then((n) => { if (live) setNames(n); }, (e) => { if (live) setErr(e.message); });
    return () => { live = false; };
  }, []);
  // A server with no provider has nothing to offer here; the banner says why
  // the page is not connected.
  if (names && !names.length && !st.invited) return null;
  const go = async (name) => {
    setErr(""); setBusy(name);
    try { await login.start(name); } catch (e) { setErr(e.message); setBusy(""); }
  };
  return html`<section class="shell-login" aria-label="ログイン">
    <h2 class="shell-login-title">${st.invited ? "招待を受けてログイン" : "ログイン"}</h2>
    ${st.invited ? html`<p class="shell-login-note">選んだアカウントが、このサーバーのユーザーに紐づく。リンクが使えるのは 1 回だけ</p>` : null}
    ${st.problem ? html`<p class="shell-login-note kit-tone-danger" role="alert">${st.problem}</p>` : null}
    ${names && !names.length ? html`<p class="shell-login-note">このサーバーにはログインに使うプロバイダーが設定されていない</p>` : null}
    ${(names || []).map((n) => html`<${Button} key=${n} variant="primary" disabled=${!!busy} onClick=${() => go(n)}>${busy === n ? "移動中…" : `${n} でログイン`}<//>`)}
    ${err ? html`<p class="shell-login-note kit-tone-danger" role="alert">${err}</p>` : null}
    ${st.invited ? html`<${Button} variant="ghost" onClick=${login.dropInvite}>招待を使わない<//>` : null}
  </section>`;
}

export function LoginDialog({ open, user, up, onClose }) {
  const st = useSlice(loginState);
  const [err, setErr] = useState("");
  const out = async () => {
    setErr("");
    try { await login.logout(); } catch (e) { setErr(e.message); }
  };
  return html`<${Dialog} open=${open} size="sm" title="ログイン" onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>閉じる<//>`,
        up ? html`<${Button} key="o" variant="danger" onClick=${out}>ログアウト<//>`
          : html`<${Button} key="f" variant="danger" onClick=${login.forget}>このブラウザのログインを消す<//>`]}>
    <p>${user ? `${user} としてログイン中` : "このブラウザにログインが保存されている"}。期限 ${new Date(st.expires).toLocaleString()}</p>
    ${up ? null : html`<p class="shell-login-note">接続していないので、サーバー側のログインは期限まで残る</p>`}
    ${err ? html`<p class="shell-login-note kit-tone-danger" role="alert">${err}</p>` : null}
  <//>`;
}
