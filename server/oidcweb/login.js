// The page a CLI or TUI login opens: #key=<hex public key>[&invite=<secret>].
"use strict";
(async () => {
  const $ = (id) => document.getElementById(id);
  const fail = (text) => { $("problem").textContent = text; };
  const args = new URLSearchParams(location.hash.slice(1));
  const key = args.get("key") || "";
  if (!/^[0-9a-f]{64}$/.test(key)) return fail("This link has no key. Copy the whole link from your terminal.");
  // As connauth.LoginKeyCheck: 40 bits of SHA-256 in base32.
  const raw = Uint8Array.from(key.match(/../g), (h) => parseInt(h, 16));
  const sum = new Uint8Array(await crypto.subtle.digest("SHA-256", raw)).slice(0, 5);
  const bits = [...sum].map((b) => b.toString(2).padStart(8, "0")).join("");
  const text = bits.match(/.{5}/g).map((b) => "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"[parseInt(b, 2)]).join("");
  $("check").textContent = text.slice(0, 4) + "-" + text.slice(4);

  const conf = await (await fetch("/oidc/providers")).json();
  for (const name of conf.providers) {
    const b = document.createElement("button");
    b.textContent = "Log in with " + name;
    b.addEventListener("click", async () => {
      fail("");
      const r = await fetch("/oidc/start", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ provider: name, pubkey: key, mode: "code", invite: args.get("invite") || "" }),
      });
      const a = await r.json();
      if (!r.ok) return fail(a.error);
      location.assign(a.url);
    });
    $("providers").append(b);
  }
})().catch((e) => { document.getElementById("problem").textContent = "Failed: " + e.message; });
