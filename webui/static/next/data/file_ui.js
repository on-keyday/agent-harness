// What the shared file verbs (webui/static/files.js) ask of this page: a local
// file, a progress row, a yes/no, the editor. The Files view uses the same.
import { useEffect, useRef } from "preact/hooks";
import { html } from "../kit/html.js";
import { askConfirm } from "../kit/dialog.js";
import { beginTransfer } from "./transfers.js";
import { openEditorOverlay } from "./preview.js";

let input = null;   // the hidden <input type="file">, drawn once by FilePickHost
let waiting = null; // resolve of the pick in progress

function settle(file) {
  const done = waiting;
  waiting = null;
  if (done) done(file);
}

export function FilePickHost() {
  const ref = useRef(null);
  useEffect(() => {
    input = ref.current;
    // A dismissed chooser fires "cancel", which Preact has no prop for here.
    const onCancel = () => settle(null);
    input.addEventListener("cancel", onCancel);
    return () => { input.removeEventListener("cancel", onCancel); input = null; };
  }, []);
  return html`<input ref=${ref} type="file" class="data-file-hidden" onChange=${(e) => settle(e.currentTarget.files[0] || null)} />`;
}

export function pickFile() {
  settle(null);
  input.value = ""; // the same file chosen twice still changes it
  return new Promise((resolve) => { waiting = resolve; input.click(); });
}

const ASK = {
  delete: { title: "削除", confirmLabel: "削除" },
  overwrite: { title: "上書き確認", confirmLabel: "上書き" },
  parents: { title: "親ディレクトリ作成", confirmLabel: "作成して再試行" },
};

export function fileUI() {
  return {
    pick: pickFile,
    progress: beginTransfer,
    confirm: (message, kind) => askConfirm({ ...ASK[kind], message, danger: kind !== "parents" }),
    openEditor: openEditorOverlay,
  };
}
