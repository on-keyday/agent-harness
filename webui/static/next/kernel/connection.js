// Connection: connect with persist, the connection state, registerOnConnected,
// the wake reconnect, low-bandwidth, and the #psk / #cred reload (architecture spec
// §4.1; copied from the old page's main.js:3-5, 224-238, 255, 268-342,
// 482-494, which stays as it is while both pages run).
import { getState, kernelWrite } from "./store.js";
import { installWakeReconnect, lowBandwidthSetting } from "./classic.js";

// The server the page came from: ws:// over http, wss:// over https. A URL and
// not a CID, so that a host name reaches the browser as one: Go has no resolver
// here, and a certificate or a proxy goes by the name.
export function serverUrl(loc) {
  return `${loc.protocol.startsWith("https") ? "wss" : "ws"}://${loc.host}/ws`;
}

export function pskOf(hash) {
  return new URLSearchParams(String(hash || "").replace(/^#/, "")).get("psk");
}

// loginOf is what the page authenticates with: #psk= (the operator) and
// #cred= (a credential task, which wins: connauth ActiveCredential).
export function loginOf(hash) {
  const cred = new URLSearchParams(String(hash || "").replace(/^#/, "")).get("cred");
  return JSON.stringify([pskOf(hash), cred]);
}

// principalText names who the page connects as.
export function principalText(p) {
  return p && p.kind === "credential" ? `credential ${p.taskId.slice(0, 8)}` : "operator";
}

// userNameOf: the user's name when the login is a user's, which its own row in
// the snapshot says; "" otherwise.
export function userNameOf(p, tasks) {
  const me = p && p.kind === "credential" && (tasks || []).find((t) => t.id === p.taskId);
  return me && me.isUser ? me.name : "";
}

// createConnection: bridge is a facade with connect / onConnectionChange /
// reconnectNow / setPageVisible / probeConnection / setLowBandwidth / principal; storage
// is a getItem/setItem pair (prefs.storageFor). write defaults to the store.
export function createConnection({ bridge, storage, write = kernelWrite, read = getState }) {
  let up = false;
  const handlers = [];
  const lowBandwidth = lowBandwidthSetting(storage);

  const setConn = (patch) => write("conn", { ...read().conn, ...patch });

  // registerOnConnected: fn runs at every 'connected'. If the connection is
  // already up it also runs NOW — the connection can come up during start(),
  // before a late registration (main.js:268-277). Answers an unregister.
  function registerOnConnected(fn) {
    handlers.push(fn);
    if (up) {
      try { fn(); } catch (e) { console.error("connected handler (late)", e); }
    }
    return () => { const i = handlers.indexOf(fn); if (i >= 0) handlers.splice(i, 1); };
  }

  // onChange receives the bridge's {phase, attempt, nextRetryMs, error}.
  function onChange(s) {
    setConn({ phase: s.phase, attempt: s.attempt || 0, nextRetryMs: s.nextRetryMs || 0, error: s.error || "" });
    if (s.phase === "connected") {
      up = true;
      for (const fn of [...handlers]) {
        try { fn(); } catch (e) { console.error("connected handler", e); }
      }
    } else if (s.phase === "closed" || s.phase === "reconnecting") {
      up = false;
    }
  }

  // start runs once the bridge is ready. The connect is NOT awaited: a first
  // connect slower than the bridge's 30s budget used to stop the page's init
  // there while the persist loop connected moments later (main.js:482-488).
  function start({ win, doc, loc }) {
    lowBandwidth.attach(bridge);
    bridge.onConnectionChange(onChange);
    installWakeReconnect(win, doc, bridge, () => up);
    installLoginReload(win, loc, () => up);
    setConn({ bridge: "ready", principal: bridge.principal() });
    bridge.connect(serverUrl(loc), { persist: true }).catch((e) => {
      if (!up) setConn({ error: `connect failed: ${e.message}` });
    });
  }

  return { start, registerOnConnected, isUp: () => up, lowBandwidth, onChange };
}

// A rejected login is fatal to the persist loop, so after it nothing re-reads
// the fragment until a reload. Reload when psk= or cred= changes while NOT connected,
// never while connected (a live session would drop) and never for a route
// change (the v= key) — main.js:326-342.
function installLoginReload(win, loc, isUp) {
  let last = loginOf(loc.hash);
  win.addEventListener("hashchange", () => {
    // An invitation or a finished login pasted into an open page.
    if (/(^#|&)(login|invite)=/.test(loc.hash)) { loc.reload(); return; }
    const now = loginOf(loc.hash);
    if (now !== last && !isUp()) { loc.reload(); return; }
    last = now;
  });
}
