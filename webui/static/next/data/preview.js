// File preview overlay (Text / Image / Binary Hex / Rendered HTML + Pinned API)
// and remote text file editor (architecture spec §8 item 6).
//
// This is the ONLY file in next/ allowed to write an iframe `sandbox` attribute
// (kernel/ratchet_test.mjs).
import { useEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Dialog, askConfirm } from "../kit/dialog.js";
import { Badge } from "../kit/badge.js";
import { writeText } from "../kit/clipboard.js";
import { pushNotice } from "../kit/notice.js";
import { useSlice } from "../kernel/use_store.js";
import { claimKeyed } from "../kernel/hooks.js";
import { previewShimSource, previewFetchTargetAllowed } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { previewReq, editorReq, fileSavedSeq } from "./slices.js";
import {
  PREVIEW_MAX_BYTES, sandboxAttr, classifyPreview, parsePinTarget,
} from "./preview_model.js";

let nextPinSeq = 1;

function injectShimIntoHtml(rawHtml, scriptText) {
  const tag = `<script>${scriptText}<\/script>`;
  if (/<head\b[^>]*>/i.test(rawHtml)) {
    return rawHtml.replace(/<head\b[^>]*>/i, (m) => `${m}${tag}`);
  }
  return `${tag}${rawHtml}`;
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
  const [view, setView] = useState(null); // { kind, text?, hex?, mime?, bytes, size, rel }
  const [htmlMode, setHtmlMode] = useState("render"); // "render" | "source"
  const [allowInterrupting, setAllowInterrupting] = useState(false);
  const [apiInput, setApiInput] = useState("");
  // Where the pinned API is reached from: the task's environment, or the
  // runner's host when ticked. Set anew for each preview opened.
  const [apiOnHost, setApiOnHost] = useState(false);
  const [pinKey, setPinKey] = useState("");
  const [pinObj, setPinObj] = useState(null);
  const [imgUrl, setImgUrl] = useState("");
  const iframeRef = useRef(null);
  const pinKeyRef = useRef("");
  // ↻ Reload: pull the file (or fetch the page) again. An agent rewrites the
  // file while the preview is open (old index.html:619). reloadDone settles the
  // RefreshButton when that load ends; keepMode keeps 描画/ソース as it was.
  const [reloadTick, setReloadTick] = useState(0);
  const reloadDone = useRef(null);
  const keepMode = useRef(false);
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
      setView(null);
      setErr("");
      setApiOnHost(false);
      return undefined;
    }
    let cancelled = false;
    const load = async () => {
      setLoading(true);
      setErr("");
      releasePin();
      if (imgUrl) { URL.revokeObjectURL(imgUrl); setImgUrl(""); }
      // A page's API is usually where the page is. A reload keeps the choice.
      if (!keepMode.current) setApiOnHost(!!(req.http && req.http.onHost));
      try {
        if (req.http) {
          const { taskId, host, port, path: pagePath = "/", onHost = false } = req.http;
          const pin = parsePinTarget(`${host}:${port}`);
          setApiInput(`${host}:${port}`);
          const res = await harness.httpFetch(taskId, host, port, { method: "GET", path: pagePath, headers: [], body: new Uint8Array(0) }, onHost);
          if (cancelled) return;
          const bytes = res.body instanceof Uint8Array ? res.body : new Uint8Array(res.body || 0);
          const cls = classifyPreview(pagePath.endsWith("/") ? "index.html" : pagePath, bytes);
          if (cls.kind === "image") setImgUrl(URL.createObjectURL(new Blob([bytes], { type: cls.mime })));
          setView({ ...cls, size: bytes.length, rel: `${pin ? pin.origin : `${host}:${port}`}${pagePath}` });
          if (!keepMode.current) setHtmlMode("render");
        } else if (req.bytes) {
          const cls = classifyPreview(req.rel || "file.txt", req.bytes);
          if (cls.kind === "image") setImgUrl(URL.createObjectURL(new Blob([cls.bytes], { type: cls.mime })));
          setView({ ...cls, size: cls.bytes.length, rel: req.rel || "" });
        } else {
          const r = await harness.filePullBytesRange(req.taskId, req.rel, 0, PREVIEW_MAX_BYTES);
          if (cancelled) return;
          const bytes = r.bytes instanceof Uint8Array ? r.bytes : new Uint8Array(r.bytes || 0);
          const cls = classifyPreview(req.rel, bytes);
          if (cls.kind === "image") setImgUrl(URL.createObjectURL(new Blob([bytes], { type: cls.mime })));
          setView({ ...cls, size: r.total || bytes.length, rel: req.rel });
          if (!keepMode.current) setHtmlMode("render");
        }
      } catch (e) {
        if (!cancelled) setErr(e.message || String(e));
      } finally {
        if (!cancelled) setLoading(false);
        keepMode.current = false;
        if (reloadDone.current) { const done = reloadDone.current; reloadDone.current = null; done(); }
      }
    };
    load();
    return () => { cancelled = true; };
  }, [req, reloadTick]);

  // Pin target API when user enters host:port for rendered HTML.
  const openPin = async () => {
    if (!req) return;
    const taskId = req.http ? req.http.taskId : req.taskId;
    const parsed = parsePinTarget(apiInput);
    if (!parsed) { pushNotice({ level: "warn", text: "API 先は host:port または port で指定してください" }); return; }
    releasePin();
    const key = `pin:${nextPinSeq++}`;
    try {
      await harness.previewPinOpen(key, taskId, parsed.host, parsed.port, apiOnHost);
      pinKeyRef.current = key;
      setPinKey(key);
      setPinObj(parsed);
      pushNotice({ level: "info", text: `API pin 接続: ${parsed.origin}${apiOnHost ? " (runner のホスト)" : ""}` });
    } catch (e) {
      pushNotice({ level: "error", text: `pin 失敗: ${e.message}` });
    }
  };

  useEffect(() => {
    if (!pinKey) return undefined;
    return claimKeyed("harness_previewPinClosed", pinKey, (_k, reason) => {
      pinKeyRef.current = "";
      setPinKey("");
      setPinObj(null);
      pushNotice({ level: "warn", text: `API pin 切断: ${reason || "closed"}` });
    });
  }, [pinKey]);

  // Bridge postMessage fetch requests from the sandboxed iframe to previewPinFetch.
  useEffect(() => {
    if (!view || view.kind !== "html" || htmlMode !== "render") return undefined;
    const onMsg = async (ev) => {
      if (!iframeRef.current || ev.source !== iframeRef.current.contentWindow) return;
      const d = ev.data;
      if (!d || d.__harnessPreview !== "fetch") return;
      const reply = (payload) => {
        if (iframeRef.current && iframeRef.current.contentWindow) {
          iframeRef.current.contentWindow.postMessage({ __harnessPreview: "fetch-res", id: d.id, ...payload }, "*");
        }
      };
      if (!pinKeyRef.current || !pinObj) {
        reply({ error: "API target is not pinned" });
        return;
      }
      if (!previewFetchTargetAllowed(d.url, pinObj)) {
        reply({ error: `blocked by pinned origin (${pinObj.origin})` });
        return;
      }
      try {
        const res = await harness.previewPinFetch(pinKeyRef.current, {
          method: d.method || "GET",
          path: d.path || "/",
          headers: d.headers || [],
          body: d.body ? new Uint8Array(d.body) : new Uint8Array(0),
        });
        reply({ status: res.status, headers: res.headers, body: Array.from(res.body || []) });
      } catch (e) {
        reply({ error: e.message || String(e) });
      }
    };
    window.addEventListener("message", onMsg);
    return () => window.removeEventListener("message", onMsg);
  }, [view, htmlMode, pinObj]);

  const close = () => {
    releasePin();
    previewReq.set(null);
  };

  const copyContent = async () => {
    if (!view) return;
    const payload = view.text !== undefined ? view.text : view.hex || "";
    if (!payload) { pushNotice({ level: "warn", text: "画像は平文 HTTP 環境ではコピーできません" }); return; }
    const ok = await writeText(payload);
    pushNotice({ level: ok ? "info" : "warn", text: ok ? "コピーしました" : "コピーできませんでした" });
  };

  const srcdoc = view && view.kind === "html" && htmlMode === "render"
    ? (pinObj ? injectShimIntoHtml(view.text, previewShimSource(pinObj, view.rel, "file")) : view.text)
    : "";

  const actions = [];
  // A file or page that can be fetched again (not bytes handed to the preview).
  if (req && !req.bytes) {
    actions.push(html`<${RefreshButton} key="reload" onRefresh=${reload} title="もう一度取得する(開いている間に agent が書き換えたかもしれない)" />`);
  }
  if (view && view.kind === "html") {
    actions.push(html`<${Button} key="mode" size="sm" onClick=${() => setHtmlMode((m) => (m === "render" ? "source" : "render"))}>
      ${htmlMode === "render" ? "ソース表示" : "HTML 描画"}
    <//>`);
  }
  if (view && view.kind !== "image") {
    actions.push(html`<${Button} key="copy" size="sm" onClick=${copyContent}>⧉ コピー<//>`);
  }
  if (req && !req.http && req.taskId && req.rel && view && (view.kind === "text" || view.kind === "html")) {
    actions.push(html`<${Button} key="edit" size="sm" onClick=${() => { const { taskId, rel } = req; close(); openEditorOverlay(taskId, rel, false); }}>✎ 編集<//>`);
  }

  return html`<${Dialog} open=${!!req} size="full" title=${req ? (req.title || req.rel || "プレビュー") : "プレビュー"} onClose=${close} actions=${actions}>
    ${loading ? html`<p class="data-muted">読み込み中…</p>` : null}
    ${err ? html`<p class="data-error">${err}</p>` : null}
    ${view && view.kind === "html" && htmlMode === "render" ? html`<div class="data-preview-bar">
      <input class="kit-input data-pin-input" value=${apiInput} placeholder="API pin (例: 8080 または 127.0.0.1:8080)"
        onInput=${(e) => setApiInput(e.currentTarget.value)} />
      <${Button} size="sm" onClick=${openPin}>${pinObj ? `Pin済: ${pinObj.port}` : "API Pin"}<//>
      <label class="data-check"><input type="checkbox" checked=${apiOnHost}
        onChange=${(e) => { releasePin(); setApiOnHost(e.currentTarget.checked); }} /> API は runner のホスト (forward_local_host; 既定は task の環境)</label>
      <label class="data-check"><input type="checkbox" checked=${allowInterrupting}
        onChange=${(e) => setAllowInterrupting(e.currentTarget.checked)} /> dialogs/popups 許可</label>
    </div>` : null}
    ${view && view.kind === "image" && imgUrl ? html`<img class="data-preview-img" src=${imgUrl} alt=${view.rel} />` : null}
    ${view && view.kind === "binary" ? html`<div>
      <${Badge} tone="warn">バイナリ (先頭 hex dump)<//>
      <pre class="data-pre">${view.hex}</pre>
    </div>` : null}
    ${view && (view.kind === "text" || (view.kind === "html" && htmlMode === "source"))
      ? html`<pre class="data-pre">${view.text}</pre>` : null}
    ${view && view.kind === "html" && htmlMode === "render"
      ? html`<iframe ref=${iframeRef} class="data-preview-frame" sandbox=${sandboxAttr(allowInterrupting)} srcdoc=${srcdoc} title=${view.rel} />` : null}
  <//>`;
}

export function FileEditorHost({ onSaved }) {
  const req = useSlice(editorReq);
  const [name, setName] = useState("");
  const [text, setText] = useState("");
  const [doc, setDoc] = useState(null); // { orig, crlf, bom }
  const [loading, setLoading] = useState(false);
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
    harness.fileEditLoad(req.taskId, req.rel).then((loaded) => {
      if (cancelled) return;
      setDoc(loaded);
      setText(loaded.text || "");
    }).catch((e) => {
      if (!cancelled) setErr(e.message || String(e));
    }).finally(() => {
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
    try {
      if (req.isNew || targetRel !== req.rel) {
        const buf = harness.fileEditEncode(text, !!doc.crlf, !!doc.bom);
        await harness.filePushBytes(req.taskId, targetRel, buf, false, true);
      } else {
        let res = await harness.fileEditCommit(req.taskId, targetRel, doc.orig, text, !!doc.crlf, !!doc.bom, false);
        if (res && res.status === "conflict") {
          const force = await askConfirm({
            title: "ファイル競合",
            message: `${targetRel} は runner 側で変更されています。上書きしますか?`,
            danger: true,
            confirmLabel: "上書きする",
          });
          if (!force) return; // keep buffer open (files.js:118)
          res = await harness.fileEditCommit(req.taskId, targetRel, doc.orig, text, !!doc.crlf, !!doc.bom, true);
        }
      }
      pushNotice({ level: "info", text: `保存しました: ${targetRel}` });
      fileSavedSeq.set(fileSavedSeq.get() + 1);
      close();
      if (onSaved) onSaved();
    } catch (e) {
      setErr(e.message || String(e));
    }
  };

  return html`<${Dialog} open=${!!req} form size="lg" title=${req && req.isNew ? "新規テキストファイル" : "ファイル編集"} onClose=${close}
      actions=${[
        html`<${Button} key="cancel" onClick=${close}>キャンセル<//>`,
        html`<${Button} key="save" variant="primary" disabled=${loading} onClick=${save}>保存<//>`,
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
