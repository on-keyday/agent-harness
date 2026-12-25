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
//   a later back goes where it should. That step is asynchronous: a dialog
//   opened before it lands (a menu item that closes the menu and opens an
//   editor) gets its entry when it has landed. Pushed at once, that entry is
//   what the step would go back off, closing the new dialog.
// - Esc needs nothing here: the browser sends cancel to the newest modal only.

export function createDialogStack({ history, addEventListener }) {
  const open = []; // { token, onBack, pushed }, oldest first
  let seq = 0;
  let stepping = false; // our own history.back() has not landed yet

  function push(e) {
    history.pushState({ kitDialog: e.token }, "");
    e.pushed = true;
  }

  addEventListener("popstate", (ev) => {
    const at = ev && ev.state && typeof ev.state.kitDialog === "number" ? ev.state.kitDialog : 0;
    stepping = false;
    const waiting = open.filter((e) => !e.pushed); // always the newest ones
    open.length -= waiting.length;
    while (open.length && open[open.length - 1].token > at) {
      const top = open.pop();
      try { top.onBack(); } catch (e) { console.error("dialog onBack", e); }
    }
    for (const e of waiting) { push(e); open.push(e); }
  });

  // opened(onBack) → token. onBack is called when history goes back past it.
  function opened(onBack) {
    const token = ++seq;
    const e = { token, onBack, pushed: false };
    open.push(e);
    if (!stepping) push(e);
    return token;
  }

  // closed(token): the dialog closed by its own means.
  function closed(token) {
    const i = open.findIndex((e) => e.token === token);
    if (i < 0) return; // already closed by a back
    const [e] = open.splice(i, 1);
    if (e.pushed && !stepping && history.state && history.state.kitDialog === token) {
      stepping = true;
      history.back();
    }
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
