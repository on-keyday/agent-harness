// A browser's login through an identity provider
// (docs/superpowers/specs/2026-12-29-oidc-login-design.md, "WebUI").
//
//   start()  makes a key pair in the wasm, keeps the private half in this tab,
//            and sends the browser to the provider with the public half;
//   open()   takes what the page was opened with, out of the address bar at
//            once: /#login=<code> is the provider's answer coming back,
//            /#invite=<text> an invitation;
//   finish() turns that code into a login, signed with this tab's key. A code
//            that reached any other tab or browser is good for nothing;
//   logout() ends the key on the server, then forget() drops it here.
//
// The private half never enters the URL. No Preact here, so login_test.mjs
// drives it under node.

// createLogin: bridge has loginKey / loginSign / logout; stored / pending are prefs.js's
// slots; onState receives {invited, stored,
// linked, expires, problem}; linked: the address itself names who connects.
export function createLogin({ bridge, loc, hist, stored, pending, fetch, onState, now = Date.now }) {
  let problem = "";
  let code = null; // from open() to finish()
  const params = () => new URLSearchParams(String(loc.hash || "").replace(/^#/, ""));
  // What the link names wins over the stored login (connauth.ActiveCredential).
  const linkNames = () => { const q = params(); return q.has("cred") || !!q.get("psk"); };

  function publish() {
    const s = stored.get();
    const p = pending.get();
    onState({ invited: !!(p && p.invite), stored: !!s && !linkNames(), linked: linkNames(), expires: (s && s.expires) || 0, problem });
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
      code = back;
    } else if (invite) {
      pending.set({ invite });
    }
    const s = stored.get();
    if (s && !(s.expires > now())) stored.clear();
    publish();
  }

  // finish runs once the wasm is there and before the page connects, which it
  // then does with the new login.
  async function finish() {
    if (code === null) return;
    const text = code;
    code = null;
    const p = pending.get();
    pending.clear();
    try {
      if (!p || !p.cred) throw new Error("このタブで始めたログインではありません。もう一度ログインしてください。");
      const r = await fetch("/oidc/finish", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ code: text, sig: bridge.loginSign(p.cred, text) }),
      });
      const a = await r.json();
      if (!r.ok) throw new Error(a.error);
      if (!stored.set({ cred: `${a.user_id}:${p.cred}`, expires: Date.parse(a.expires_at) })) throw new Error("このブラウザはログインを保存できません(サイトデータがブロックされている)。");
      problem = "";
    } catch (e) { problem = `ログインできませんでした: ${e.message}`; }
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

  return { open, finish, providers, start, dropInvite, forget, logout };
}
