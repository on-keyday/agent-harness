// The route, kept in the URL fragment NEXT TO the secret (psk= or
// cred=): #psk=<secret>&v=task/<id>.
//
// Not #/task/<id>: the wasm reads the operator secret from location.hash on
// every dial, reconnects included (cli/client.go resolveBinderPSK →
// cli/psk_js.go GetOperatorPSK parses the whole fragment as a query). A route
// that replaced the fragment would drop psk=, and the next reconnect would
// fail authentication. url.ParseQuery ignores the v= key.
//
// Writing location.hash keeps the browser's back button working (a hashchange
// per navigation). The reload in connection.js compares the secrets only, so a
// route change never reloads the page.
import { VIEWS, DEFAULT_VIEW } from "./views.js";

// parseRoute: fragment → { view, param }. An unknown view is the default one.
export function parseRoute(hash) {
  const q = new URLSearchParams(String(hash || "").replace(/^#/, ""));
  const v = q.get("v") || "";
  const slash = v.indexOf("/");
  const id = slash < 0 ? v : v.slice(0, slash);
  const param = slash < 0 ? "" : decodeURIComponent(v.slice(slash + 1));
  if (!Object.hasOwn(VIEWS, id)) return { view: DEFAULT_VIEW, param: "" };
  return { view: id, param };
}

// buildHash: the fragment for a route. Every part other than v= is kept BYTE
// FOR BYTE — not re-serialized through URLSearchParams, which re-encodes, so
// the psk= the wasm parses stays exactly what the operator pasted.
export function buildHash(hash, view, param) {
  const parts = String(hash || "").replace(/^#/, "").split("&")
    .filter((p) => p !== "" && !p.startsWith("v="));
  if (!(view === DEFAULT_VIEW && !param)) {
    parts.push(`v=${param ? `${view}/${encodeURIComponent(param)}` : view}`);
  }
  return parts.length ? `#${parts.join("&")}` : "";
}
