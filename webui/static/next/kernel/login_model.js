// A browser's login through an identity provider
// (docs/superpowers/specs/2026-12-29-oidc-login-design.md, "WebUI").
//
//   start()  makes a key pair in the wasm, keeps the private half in this tab,
//            and sends the browser to the provider with the public half;
//   open()   takes what the page was opened with: /#login=<user>.<expiry> is
//            the server saying the key works now, /#invite=<text> an
//            invitation. Both leave the address bar at once;
//   logout() ends the key on the server, then forget() drops it here.
//
// The private half never enters the URL. No Preact here, so login_test.mjs
// drives it under node.

const LOGIN_RE = /^([0-9a-f]{32})\.(\d{4})(\d\d)(\d\d)T(\d\d)(\d\d)(\d\d)Z$/;

// parseLogin: "<user id>.<YYYYMMDDTHHMMSSZ>" → {user, expires (ms)}, or null.
export function parseLogin(text) {
  const m = LOGIN_RE.exec(String(text || ""));
  if (!m) return null;
  return { user: m[1], expires: Date.UTC(+m[2], +m[3] - 1, +m[4], +m[5], +m[6], +m[7]) };
}

// createLogin: bridge has loginKey / logout; stored / pending are prefs.js's
// slots; onState receives {invited, stored, expires, problem}.
export function createLogin({ bridge, loc, hist, stored, pending, fetch, onState, now = Date.now }) {
  let problem = "";
  const params = () => new URLSearchParams(String(loc.hash || "").replace(/^#/, ""));
  // What the link names wins over the stored login (connauth.ActiveCredential).
  const linkNames = () => { const q = params(); return q.has("cred") || !!q.get("psk"); };

  function publish() {
    const s = stored.get();
    const p = pending.get();
    onState({ invited: !!(p && p.invite), stored: !!s && !linkNames(), expires: (s && s.expires) || 0, problem });
  }

  function open() {
    const q = params();
    const back = q.get("login");
    const invite = q.get("invite");
    if (back !== null || invite !== null) {
      // By part, not re-serialized: router.js says why psk= must stay as it is.
      const rest = loc.hash.replace(/^#/, "").split("&").filter((x) => !/^(login|invite)=/.test(x)).join("&");
      hist.replaceState(hist.state, "", loc.pathname + loc.search + (rest ? `#${rest}` : ""));
    }
    if (back !== null) {
      const l = parseLogin(back);
      const p = pending.get();
      if (!l || !p || !p.cred) problem = "このタブで始めたログインではありません。もう一度ログインしてください。";
      else if (!stored.set({ cred: `${l.user}:${p.cred}`, expires: l.expires })) problem = "このブラウザはログインを保存できません(サイトデータがブロックされている)。";
      pending.clear();
    } else if (invite) {
      pending.set({ invite });
    }
    const s = stored.get();
    if (s && !(s.expires > now())) stored.clear();
    publish();
  }

  // providers: the names to show a button for; [] when the server has none.
  async function providers() {
    const r = await fetch("/oidc/providers");
    if (!r.ok) return [];
    return (await r.json()).providers;
  }

  async function start(provider) {
    const pair = bridge.loginKey();
    if (pair.error) throw new Error(pair.error);
    const p = pending.get();
    const invite = (p && p.invite) || "";
    if (!pending.set({ cred: pair.cred, invite })) throw new Error("このブラウザはログインを保存できません(サイトデータがブロックされている)。");
    const r = await fetch("/oidc/start", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider, pubkey: pair.pubkey, mode: "page", invite }),
    });
    const a = await r.json();
    if (!r.ok) throw new Error(a.error);
    loc.assign(a.url);
  }

  // dropInvite: the reader keeps the login they have.
  function dropInvite() { pending.clear(); publish(); }

  function forget() { stored.clear(); pending.clear(); loc.reload(); }

  async function logout() { await bridge.logout(); forget(); }

  return { open, providers, start, dropInvite, forget, logout };
}
