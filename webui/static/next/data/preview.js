// File preview overlay (Text / Image / Binary Hex / Rendered HTML + Pinned API)
// and remote text file editor (architecture spec §8 item 6).
//
// This is the ONLY file in next/ allowed to write an iframe `sandbox` attribute
// (kernel/ratchet_test.mjs).
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Dialog, askConfirm } from "../kit/dialog.js";
import { Badge } from "../kit/badge.js";
import { writeText, writeImage, selectNodeText } from "../kit/clipboard.js";
import { pushNotice } from "../kit/notice.js";
import { useSlice, useStore } from "../kernel/use_store.js";
import { taskTag } from "../kit/task_row_model.js";
import { claimKeyed } from "../kernel/hooks.js";
import { invoke } from "../kernel/intents.js";
import { previewShimSource, injectPreviewShim, previewFetchAnswerer, pushBytesWithPrompts } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { previewReq, editorReq, fileSavedSeq } from "./slices.js";
import {
  sandboxAttr, classifyPreview, parsePinTarget, pullPreview, missingNote, classifyResponse, responseNotes,
} from "./preview_model.js";
import { formatFileSize } from "./files_model.js";
import { beginTransfer, TransferList } from "./transfers.js";
import { fileUI } from "./file_ui.js";

let nextPinSeq = 1;

// A dialog's title with whose file or page it is: the dialog covers the view
// that says so.
function TitleOfTask({ text, taskId }) {
  const tag = useStore((s) => taskTag(taskId, s.snap && s.snap.tasks));
  return html`${text}${tag ? html` <span class="data-title-task" title=${taskId}>${tag}</span>` : null}`;
}

export function openPreviewOverlay(spec) {
  previewReq.set({ ...spec, _seq: Date.now() });
}

export function openEditorOverlay(taskId, rel, isNew = false) {
  editorReq.set({ taskId, rel, isNew, _seq: Date.now() });
}

export function FilePreviewHost() {
  const req = useSlice(previewReq);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");
  const [view, setView] = useState(null); // { kind, text?, hex?, mime?, bytes, size, rel, notes }
  // Pull the file again whenever the page is rebuilt (view, pin, dialogs).
  const [refetch, setRefetch] = useState(false);
  const [htmlMode, setHtmlMode] = useState("render"); // "render" | "source"
  const [allowInterrupting, setAllowInterrupting] = useState(false);
  const [apiInput, setApiInput] = useState("");
  // Where the pinned API is reached from: the task's environment, or the
  // runner's host when ticked. Set anew for each preview opened.
  const [apiOnHost, setApiOnHost] = useState(false);
  const [pinKey, setPinKey] = useState("");
  const [pinObj, setPinObj] = useState(null);
  // The frame on screen: which pin its shim was written for, and a number that
  // makes a new frame of it. The sandbox is read when a frame is made and a
  // page's scripts run once in it, so a changed pin, permission or file is a new
  // frame; a pin that is cut leaves the page as it is.
  const [frame, setFrame] = useState({ n: 0, pin: null });
  const newFrame = (pin) => setFrame((f) => ({ n: f.n + 1, pin }));
  const [imgUrl, setImgUrl] = useState("");
  const iframeRef = useRef(null);
  const pinKeyRef = useRef("");
  // ↻ Reload: pull the file (or fetch the page) again. An agent rewrites the
  // file while the preview is open (old index.html:619). reloadDone settles the
  // RefreshButton when that load ends; keepMode keeps 描画/ソース as it was.
  const [reloadTick, setReloadTick] = useState(0);
  const reloadDone = useRef(null);
  const keepMode = useRef(false);
  // The API target the operator asked for, kept across a reload, which renders a
  // new page that needs the pin again.
  const wanted = useRef(null);
  const bodyRef = useRef(null);
  const reload = () => new Promise((resolve) => {
    reloadDone.current = resolve;
    keepMode.current = true;
    setReloadTick((t) => t + 1);
  });

  const releasePin = () => {
    const k = pinKeyRef.current;
    if (k) {
      pinKeyRef.current = "";
      setPinKey("");
      setPinObj(null);
      harness.previewPinClose(k).catch(() => {});
    }
  };

  useEffect(() => {
    return () => {
      releasePin();
      if (imgUrl) URL.revokeObjectURL(imgUrl);
    };
  }, []);

  useEffect(() => {
    if (!req) {
      releasePin();
      if (imgUrl) { URL.revokeObjectURL(imgUrl); setImgUrl(""); }
      keepMode.current = false;
      setView(null);
      setErr("");
      setApiOnHost(false);
      // What one page was allowed is not carried to the next.
      setAllowInterrupting(false);
      setRefetch(false);
      setApiInput("");
      wanted.current = null;
      return undefined;
    }
    let cancelled = false;
    const reloading = keepMode.current;
    const load = async () => {
      setLoading(true);
      setErr("");
      // A page's API is usually where the page is. A reload keeps the choice.
      const onHost = reloading ? apiOnHost : !!(req.http && req.http.onHost);
      if (!reloading) {
        setApiOnHost(onHost);
        setAllowInterrupting(false);
        setApiInput(req.http ? `${req.http.host}:${req.http.port}` : "");
        wanted.current = req.http ? parsePinTarget(`${req.http.host}:${req.http.port}`) : null;
      }
      const name = req.http ? `${req.http.host}:${req.http.port}${req.http.path}` : String(req.rel || "").split("/").pop();
      const tr = beginTransfer(name);
      try {
        let next;
        if (req.http) {
          const { taskId, host, port, path } = req.http;
          const res = await harness.httpFetch(taskId, host, port, { method: "GET", path, headers: "", body: "" }, !!req.http.onHost);
          const cls = classifyResponse(path, res.headers, new Uint8Array(res.body || 0));
          const pin = parsePinTarget(`${host}:${port}`);
          next = { ...cls, size: cls.bytes.length, rel: `${pin ? pin.origin : `${host}:${port}`}${path}`, notes: responseNotes(res, cls) };
        } else if (req.bytes) {
          const cls = classifyPreview(req.rel || "file.txt", req.bytes);
          next = { ...cls, size: cls.bytes.length, rel: req.rel || "", notes: [] };
        } else {
          const r = await pullPreview(name, async (offset, length) => {
            const part = await harness.filePullBytesRange(req.taskId, req.rel, offset, length, tr.onProgress);
            return { bytes: new Uint8Array(part.bytes || 0), total: Number(part.total) };
          });
          next = { ...classifyPreview(req.rel, r.bytes), size: r.total, rel: req.rel, notes: [missingNote(r.bytes.length, r.total, formatFileSize)].filter(Boolean) };
        }
        if (cancelled) return;
        // Before the page is rendered: its scripts run once, and the first thing
        // they do is ask the API.
        const target = next.kind === "html" ? wanted.current : null;
        const key = target ? await openPinKey(target, onHost) : "";
        if (cancelled) { if (key) harness.previewPinClose(key).catch(() => {}); return; }
        adoptPin(key, target);
        if (imgUrl) URL.revokeObjectURL(imgUrl);
        setImgUrl(next.kind === "image" ? URL.createObjectURL(new Blob([next.bytes], { type: next.mime })) : "");
        setView(next);
        if (!reloading) setHtmlMode("render");
      } catch (e) {
        if (!cancelled) { setView(null); setErr(e.message || String(e)); }
      } finally {
        tr.end();
        if (!cancelled) { setLoading(false); keepMode.current = false; }
        if (reloadDone.current) { const done = reloadDone.current; reloadDone.current = null; done(); }
      }
    };
    load();
    return () => { cancelled = true; };
  }, [req, reloadTick]);

  // openPinKey registers the reach to one API and answers its key, "" when it
  // was refused.
  const openPinKey = async (target, onHost) => {
    const key = `pin:${nextPinSeq++}`;
    try {
      await harness.previewPinOpen(key, req.http ? req.http.taskId : req.taskId, target.host, target.port, onHost);
      return key;
    } catch (e) {
      wanted.current = null;
      pushNotice({ level: "error", text: `API pin 失敗: ${e.message || e} — ページはネットワークを使えません` });
      return "";
    }
  };

  // adoptPin puts a key in force in place of the one before, with a new frame.
  const adoptPin = (key, target) => {
    releasePin();
    pinKeyRef.current = key;
    setPinKey(key);
    setPinObj(key ? target : null);
    newFrame(key ? target : null);
    if (key) invoke("refreshSnapshot").catch(() => {}); // the forward list shows the reach now
  };

  // The API target typed by the operator; empty takes the reach away. For a
  // fetched page the target is where the page is from, so a new one fetches that
  // server's page rather than wiring this one to another's API.
  const openPin = async () => {
    if (!req) return;
    const text = apiInput.trim();
    const parsed = parsePinTarget(text);
    if (text && !parsed) { pushNotice({ level: "warn", text: "API 先は host:port または port で指定してください" }); return; }
    wanted.current = parsed;
    if (req.http && parsed && (parsed.host !== req.http.host || parsed.port !== req.http.port)) {
      openPreviewOverlay({ http: { ...req.http, host: parsed.host, port: parsed.port, onHost: apiOnHost } });
      return;
    }
    if (refetch && canRefetch) { await reload(); return; }
    const key = parsed ? await openPinKey(parsed, apiOnHost) : "";
    if (previewReq.get() !== req) { if (key) harness.previewPinClose(key).catch(() => {}); return; }
    adoptPin(key, parsed);
  };
  const canRefetch = !!(req && !req.bytes && !req.http);
  const rebuild = () => { if (refetch && canRefetch) reload(); };

  useEffect(() => {
    if (!pinKey) return undefined;
    return claimKeyed("harness_previewPinClosed", pinKey, (_k, reason) => {
      pinKeyRef.current = "";
      wanted.current = null;
      setPinKey("");
      setPinObj(null);
      pushNotice({ level: "warn", text: `API pin 切断: ${reason || "closed"}` });
    });
  }, [pinKey]);

  // Answer the page's fetch()/XHR through the pin. A layout effect: it is in
  // place before the page rendered by the same commit can run a script. What a
  // new srcdoc loads has the same contentWindow and starts its ids over, so a
  // reply to the page before it is dropped here.
  useLayoutEffect(() => {
    if (!view || view.kind !== "html" || htmlMode !== "render") return undefined;
    let live = true;
    const answer = previewFetchAnswerer(
      () => (pinKeyRef.current ? pinObj : null),
      (spec) => harness.previewPinFetch(pinKeyRef.current, spec),
      (msg) => {
        if (live && iframeRef.current && iframeRef.current.contentWindow) iframeRef.current.contentWindow.postMessage(msg, "*");
      });
    const onMsg = (ev) => {
      if (iframeRef.current && ev.source === iframeRef.current.contentWindow) answer(ev.data);
    };
    window.addEventListener("message", onMsg);
    return () => { live = false; window.removeEventListener("message", onMsg); };
  }, [view, htmlMode, pinObj, frame]);

  const close = () => {
    releasePin();
    previewReq.set(null);
  };

  const copyContent = async () => {
    if (!view) return;
    if (view.kind === "image") {
      const done = await writeImage(new Blob([view.bytes], { type: view.mime }));
      pushNotice({ level: done ? "info" : "warn", text: done ? "コピーしました" : "画像のコピーには https と、ブラウザが対応する形式が必要です" });
      return;
    }
    const ok = await writeText(view.text !== undefined ? view.text : view.hex || "");
    if (!ok && bodyRef.current) selectNodeText(bodyRef.current.querySelector("pre") || bodyRef.current);
    pushNotice({ level: ok ? "info" : "warn", text: ok ? "コピーしました" : "コピーできませんでした。選択したので、手でコピーしてください" });
  };

  const srcdoc = view && view.kind === "html" && htmlMode === "render"
    ? (frame.pin ? injectPreviewShim(view.text, previewShimSource(frame.pin, view.rel, req && req.http ? "http" : "html-file")) : view.text)
    : "";

  const actions = [];
  // A file or page that can be fetched again (not bytes handed to the preview).
  if (req && !req.bytes) {
    actions.push(html`<${RefreshButton} key="reload" onRefresh=${reload} title="もう一度取得する(開いている間に agent が書き換えたかもしれない)" />`);
  }
  if (view && view.kind === "html") {
    actions.push(html`<${Button} key="mode" size="sm" onClick=${() => { setHtmlMode((m) => (m === "render" ? "source" : "render")); rebuild(); }}>
      ${htmlMode === "render" ? "ソース表示" : "HTML 描画"}
    <//>`);
  }
  if (view) {
    actions.push(html`<${Button} key="copy" size="sm" onClick=${copyContent}>⧉ コピー<//>`);
  }
  if (req && !req.http && req.taskId && req.rel && view && (view.kind === "text" || view.kind === "html")) {
    actions.push(html`<${Button} key="edit" size="sm" needs="file push" onClick=${() => { const { taskId, rel } = req; close(); openEditorOverlay(taskId, rel, false); }}>✎ 編集<//>`);
  }

  const title = req ? `${(view && view.rel) || req.title || req.rel || (req.http ? `${req.http.host}:${req.http.port}${req.http.path}` : "プレビュー")}${view ? ` (${formatFileSize(view.size)})` : ""}` : "プレビュー";
  return html`<${Dialog} open=${!!req} size="full" title=${html`<${TitleOfTask} text=${title} taskId=${req ? (req.http ? req.http.taskId : req.taskId) : ""} />`} onClose=${close} actions=${actions}>
    <div ref=${bodyRef}>
    ${loading ? html`<${TransferList} />` : null}
    ${err ? html`<p class="data-error">${err}</p>` : null}
    ${((view && view.notes) || []).map((n) => html`<p key=${n} class="data-git-note">${n}</p>`)}
    ${view && view.kind === "html" && htmlMode === "render" ? html`<div class="data-preview-bar">
      <input class="kit-input data-pin-input" value=${apiInput} placeholder="API pin (例: 8080 または 127.0.0.1:8080)"
        onInput=${(e) => setApiInput(e.currentTarget.value)} />
      <${Button} size="sm" onClick=${openPin}>${pinObj ? `Pin済: ${pinObj.port}` : "API Pin"}<//>
      <label class="data-check"><input type="checkbox" checked=${apiOnHost}
        onChange=${(e) => { wanted.current = null; releasePin(); setApiOnHost(e.currentTarget.checked); }} /> API は runner のホスト (forward_local_host; 既定は task の環境)</label>
      <label class="data-check"><input type="checkbox" checked=${allowInterrupting}
        onChange=${(e) => { setAllowInterrupting(e.currentTarget.checked); newFrame(pinObj); rebuild(); }} /> dialogs/popups 許可</label>
      ${canRefetch ? html`<label class="data-check" title="表示を作り直すとき (ソース表示の切り替え、API Pin、dialogs) にファイルも取り直す"><input type="checkbox" checked=${refetch}
        onChange=${(e) => setRefetch(e.currentTarget.checked)} /> refetch</label>` : null}
    </div>` : null}
    ${view && view.kind === "image" && imgUrl ? html`<img class="data-preview-img" src=${imgUrl} alt=${view.rel} />` : null}
    ${view && view.kind === "binary" ? html`<div>
      <${Badge} tone="warn">バイナリ (先頭 hex dump)<//>
      <pre class="data-pre">${view.hex}</pre>
    </div>` : null}
    ${view && (view.kind === "text" || (view.kind === "html" && htmlMode === "source"))
      ? html`<pre class="data-pre">${view.text}</pre>` : null}
    ${view && view.kind === "html" && htmlMode === "render"
      ? html`<iframe key=${frame.n} ref=${iframeRef} class="data-preview-frame" sandbox=${sandboxAttr(allowInterrupting)} srcdoc=${srcdoc} title=${view.rel} />` : null}
    </div>
  <//>`;
}

const EDIT_REFUSED = {
  too_large: "編集するには大きすぎます。Pull でダウンロードしてください。",
  not_text: "テキストとして編集できません。Preview で中身を確かめてください。",
};

export function FileEditorHost({ onSaved }) {
  const req = useSlice(editorReq);
  const [name, setName] = useState("");
  const [text, setText] = useState("");
  const [doc, setDoc] = useState(null); // { orig, crlf, bom }
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (!req) { setDoc(null); setText(""); setName(""); setErr(""); return undefined; }
    setName(req.rel || "");
    if (req.isNew) {
      setDoc({ orig: new Uint8Array(0), crlf: false, bom: false });
      setText("");
      setErr("");
      return undefined;
    }
    let cancelled = false;
    setLoading(true);
    setErr("");
    setDoc(null);
    const tr = beginTransfer(req.rel);
    harness.fileEditLoad(req.taskId, req.rel, tr.onProgress).then((loaded) => {
      if (cancelled) return;
      setDoc(loaded);
      setText(loaded.text || "");
    }).catch((e) => {
      if (!cancelled) setErr(EDIT_REFUSED[e.code] || e.message || String(e));
    }).finally(() => {
      tr.end();
      if (!cancelled) setLoading(false);
    });
    return () => { cancelled = true; };
  }, [req]);

  const close = () => editorReq.set(null);

  const save = async () => {
    if (!req || !doc) return;
    const targetRel = String(name || "").trim();
    if (!targetRel) { setErr("ファイル名を入力してください"); return; }
    setErr("");
    setSaving(true);
    const tr = beginTransfer(targetRel);
    try {
      let done = `保存しました: ${targetRel}`;
      if (req.isNew || targetRel !== req.rel) {
        // A new path has nothing to compare with, so a file already there is asked about.
        const buf = harness.fileEditEncode(text, !!doc.crlf, !!doc.bom);
        const res = await pushBytesWithPrompts(req.taskId, targetRel, buf, targetRel, tr.onProgress, {}, fileUI());
        if (!res.ok) return; // the buffer stays open
      } else {
        const commit = (force) => harness.fileEditCommit(req.taskId, targetRel, doc.orig, text, !!doc.crlf, !!doc.bom, force);
        let res = await commit(false);
        if (res.status === "conflict") {
          const force = await askConfirm({
            title: "ファイル競合",
            message: `${targetRel} は runner 側で変更されています。上書きしますか?`,
            danger: true,
            confirmLabel: "上書きする",
          });
          if (!force) { setErr("runner 側の変更を残しました。別の名前で保存するか、閉じてください。"); return; }
          res = await commit(true);
        }
        if (res.status === "unchanged") done = `変更はありません: ${targetRel}`;
      }
      pushNotice({ level: "info", text: done });
      fileSavedSeq.set(fileSavedSeq.get() + 1);
      close();
      if (onSaved) onSaved();
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      tr.end();
      setSaving(false);
    }
  };

  return html`<${Dialog} open=${!!req} form size="lg" title=${html`<${TitleOfTask} text=${req && req.isNew ? "新規テキストファイル" : "ファイル編集"} taskId=${req ? req.taskId : ""} />`} onClose=${close}
      actions=${[
        html`<${Button} key="cancel" onClick=${close}>キャンセル<//>`,
        html`<${Button} key="save" variant="primary" needs="file push" disabled=${loading || saving || !doc} onClick=${save}>保存<//>`,
      ]}>
    ${loading ? html`<p class="data-muted">読み込み中…</p>` : null}
    ${err ? html`<p class="data-error">${err}</p>` : null}
    <div class="data-editor">
      <input class="kit-input" value=${name} placeholder="相対パス (例: notes.txt)"
        onInput=${(e) => setName(e.currentTarget.value)} />
      <textarea class="kit-textarea data-editor-text" rows="16" value=${text}
        onInput=${(e) => setText(e.currentTarget.value)} />
    </div>
  <//>`;
}

// Single shell-level layer for the data unit (architecture spec §17 A24).
// Allows openFilePreview / FileEditorHost to open over any route.
export function DataLayer() {
  return html`<div>
    <${FilePreviewHost} />
    <${FileEditorHost} />
  </div>`;
}
