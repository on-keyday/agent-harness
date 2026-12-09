// The open dialogs, newest last, and how the browser's back closes them
// (architecture spec §17, A24). No Preact import, so node --test can drive it;
// kit/dialog.js uses the one instance (dialogStack()).
//
// - Opening a dialog pushes a history entry with the SAME url (pushState with
//   no url keeps the fragment, so psk= stays — kernel/router.js) carrying a
//   token that grows with every open.
// - On popstate the current entry's token says how far history went back:
//   every open dialog with a larger token is closed, newest first, through its
//   onBack. One back closes the newest dialog. An entry with no token (a route
//   change: kernel/router writes location.hash) closes them all.
// - Closing a dialog by its own means (✕, Esc, an action) while its entry is
//   the current one steps history back once, so the entry does not linger and
//   a later back goes where it should.
// - Esc needs nothing here: the browser sends cancel to the newest modal only.

export function createDialogStack({ history, addEventListener }) {
  const open = []; // { token, onBack }, oldest first
  let seq = 0;

  addEventListener("popstate", (ev) => {
    const at = ev && ev.state && typeof ev.state.kitDialog === "number" ? ev.state.kitDialog : 0;
    while (open.length && open[open.length - 1].token > at) {
      const top = open.pop();
      try { top.onBack(); } catch (e) { console.error("dialog onBack", e); }
    }
  });

  // opened(onBack) → token. onBack is called when history goes back past it.
  function opened(onBack) {
    const token = ++seq;
    history.pushState({ kitDialog: token }, "");
    open.push({ token, onBack });
    return token;
  }

  // closed(token): the dialog closed by its own means.
  function closed(token) {
    const i = open.findIndex((e) => e.token === token);
    if (i < 0) return; // already closed by a back
    open.splice(i, 1);
    if (history.state && history.state.kitDialog === token) history.back();
  }

  return { opened, closed, depth: () => open.length, tokens: () => open.map((e) => e.token) };
}

let instance = null;
export function dialogStack() {
  if (!instance) {
    instance = createDialogStack({
      history: globalThis.history,
      addEventListener: (t, fn) => globalThis.addEventListener(t, fn),
    });
  }
  return instance;
}
