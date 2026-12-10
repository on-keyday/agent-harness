// Git view (data unit: T-052, D-006..D-009).
//
// Held to the old page's Git tab (git_model.js says how): the working tree,
// the staged changes, the status listing, the commits and the nested
// repositories as rows; a diff drawn in the line classes of cli.ClassifyGitLine,
// unwrapped and scrolled inside its own box; a file header opening that file
// whole from the side the diff shows; a refresh that keeps the row and the
// scroll position.
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { Field } from "../kit/field.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { harness } from "./bridge.js";
import { gitTarget } from "./slices.js";
import {
  gitTaskOptions, buildGitRows, gitSummary, gitRowKey, gitRowQuery, gitFileQuery,
  gitDiffLines, gitStatusText, gitEmptyText, gitInitialKey, gitFindRow,
} from "./git_model.js";

const EMPTY = { text: "", kind: "", clickable: false, truncated: false, query: null, empty: false };

export function GitView() {
  const tasks = useStore((s) => (s.snap && s.snap.tasks) || []);
  const target = useSlice(gitTarget);
  const options = gitTaskOptions(tasks);

  const [taskId, setTaskId] = useState(target.taskId || "");
  const [baseRev, setBaseRev] = useState("");
  // One entry per nested repository entered, not per path segment: "pkg/inner"
  // is one repository two directories deep, and up from it is the worktree.
  const [subrepos, setSubrepos] = useState([]);
  const [submodule, setSubmodule] = useState(false);
  const [rows, setRows] = useState([]);
  const [activeKey, setActiveKey] = useState("worktree");
  const [out, setOut] = useState(EMPTY);
  const [fileView, setFileView] = useState(""); // path whose whole content is showing
  const [note, setNote] = useState("");
  // Which runner answered the latest query (cli.otherRunnerNote, or ""): kept
  // apart from note, which each view rewrites.
  const [answerNote, setAnswerNote] = useState("");
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");
  const preRef = useRef(null);
  const keepScroll = useRef(null); // {top, left} to put back after the next draw
  const gen = useRef(0); // a slow answer for a root the operator left is dropped

  // Every query goes through here, so the root and the submodule setting are
  // attached in one place.
  const query = async (tid, kind, opts, ctx) => {
    const res = await harness.gitQuery(tid, kind, {
      subrepo: ctx.subrepos.join("/"), submodule: ctx.submodule, ...opts,
    });
    setAnswerNote(res.note || "");
    return res;
  };

  const show = async (tid, row, ctx, g) => {
    const q = gitRowQuery(row, ctx.baseRev);
    if (!q) return;
    const res = await query(tid, q.kind, q.opts, ctx);
    if (g !== gen.current) return;
    if (!res.ok) throw new Error(res.stderr || res.status);
    const text = q.kind === "status" ? gitStatusText(res.entries) : (res.text || "");
    setFileView("");
    setOut({ text: text || gitEmptyText(q.kind), kind: q.kind, clickable: q.kind !== "status" && !!text,
      truncated: !!res.truncated, query: q, empty: !text });
    setNote(res.truncated ? "truncated — raise --max-bytes on the command line to see more" : "");
  };

  // load reads the rows, then opens the row named by want (a gitRowKey).
  const load = async (tid, want, ctx, { preserveScroll = false } = {}) => {
    const g = ++gen.current;
    if (!tid) { setRows([]); setOut(EMPTY); return; }
    if (preserveScroll && preRef.current) keepScroll.current = { top: preRef.current.scrollTop, left: preRef.current.scrollLeft };
    setLoading(true);
    setErr("");
    try {
      const [log, status, subs] = await Promise.all([
        query(tid, "log", {}, ctx), query(tid, "status", {}, ctx),
        query(tid, "subrepos", {}, ctx).catch(() => null),
      ]);
      if (g !== gen.current) return;
      const list = buildGitRows(gitSummary(log, status, ctx.baseRev, subs));
      setRows(list);
      let idx = gitFindRow(list, want);
      if (idx < 0 && want.startsWith("show:")) {
        // A commit older than the listed ones: shown all the same.
        setActiveKey(want);
        await show(tid, { kind: "show", rev: want.slice(5) }, ctx, g);
        return;
      }
      if (idx < 0) idx = 0;
      setActiveKey(gitRowKey(list[idx]));
      await show(tid, list[idx], ctx, g);
    } catch (e) {
      if (g === gen.current) setErr(e.message || String(e));
    } finally {
      if (g === gen.current) setLoading(false);
    }
  };

  const ctxOf = (over = {}) => ({ baseRev, subrepos, submodule, ...over });

  useLayoutEffect(() => {
    const k = keepScroll.current;
    if (k && preRef.current) {
      preRef.current.scrollTop = k.top;
      preRef.current.scrollLeft = k.left;
      keepScroll.current = null;
    }
  }, [out]);

  useEffect(() => {
    if (target.taskId) {
      const opts = target.opts || {};
      const ctx = {
        baseRev: opts.baseRev && target.sub !== "show" ? opts.baseRev : "",
        subrepos: opts.subrepo ? [opts.subrepo] : [],
        submodule: !!opts.submodule,
      };
      setTaskId(target.taskId);
      setBaseRev(ctx.baseRev);
      setSubrepos(ctx.subrepos);
      setSubmodule(ctx.submodule);
      load(target.taskId, gitInitialKey(target.sub, opts), ctx);
    }
  }, [target.seq]);

  const openRow = async (row) => {
    if (!row || !taskId) return;
    if (row.kind === "subrepo") {
      // A [REPO] row is a destination, not content.
      const next = [...subrepos, row.subrepo];
      setSubrepos(next);
      setBaseRev("");
      await load(taskId, "worktree", ctxOf({ subrepos: next, baseRev: "" }));
      return;
    }
    const g = ++gen.current;
    setActiveKey(gitRowKey(row));
    setLoading(true);
    setErr("");
    try {
      await show(taskId, row, ctxOf(), g);
    } catch (e) {
      if (g === gen.current) setErr(e.message || String(e));
    } finally {
      if (g === gen.current) setLoading(false);
    }
  };

  // openFile shows one file whole, from the side the diff on screen shows.
  const openFile = async (path) => {
    if (!taskId || !path || !out.query) return;
    const g = ++gen.current;
    const q = gitFileQuery(out.query, path);
    setLoading(true);
    setErr("");
    try {
      const res = await query(taskId, q.kind, q.opts, ctxOf());
      if (g !== gen.current) return;
      if (!res.ok) throw new Error(res.stderr || res.status);
      setFileView(path);
      setOut({ text: res.text || gitEmptyText("file"), kind: "file", clickable: false, truncated: !!res.truncated, query: out.query, empty: !res.text });
      setNote(`${path} — ${res.truncated ? "truncated" : "whole file"}`);
    } catch (e) {
      if (g === gen.current) setErr(e.message || String(e));
    } finally {
      if (g === gen.current) setLoading(false);
    }
  };

  const activeRow = rows[gitFindRow(rows, activeKey)];
  const lines = out.empty ? [] : gitDiffLines(out.text, out.clickable);

  return html`<div class="data-view">
    <${Card} title="Git">
      <div class="data-toolbar">
        <${Field} label="対象 task">
          <select class="kit-select" value=${taskId} onChange=${(e) => {
            const v = e.currentTarget.value;
            setTaskId(v); setBaseRev(""); setSubrepos([]); setSubmodule(false);
            load(v, "worktree", { baseRev: "", subrepos: [], submodule: false });
          }}>
            <option value="">(task を選択)</option>
            ${options.map((o) => html`<option key=${o.id} value=${o.id}>${o.label}</option>`)}
          </select>
        <//>
      </div>
      <div class="data-bar">
        <${RefreshButton} disabled=${!taskId} onRefresh=${() => load(taskId, activeKey, ctxOf(), { preserveScroll: true })} />
        <span class="data-muted">Base: <code>${baseRev ? baseRev.slice(0, 12) : "HEAD"}</code></span>
        <${Button} size="sm" disabled=${!taskId || !baseRev} onClick=${() => { setBaseRev(""); load(taskId, activeKey, ctxOf({ baseRev: "" })); }}>Base を HEAD に戻す<//>
        <span class="data-muted">Repo: <code>${subrepos.length ? subrepos.join("/") : "(root)"}</code></span>
        ${subrepos.length ? html`<${Button} size="sm" onClick=${() => {
          const next = subrepos.slice(0, -1);
          setSubrepos(next); setBaseRev("");
          load(taskId, "worktree", ctxOf({ subrepos: next, baseRev: "" }));
        }}>↰ 親 repo へ<//>` : null}
        ${fileView ? html`<${Button} size="sm" onClick=${() => openRow(activeRow || { kind: activeKey.split(":")[0], rev: activeKey.slice(5) })}>← 差分に戻る<//>` : null}
        <label class="data-check">
          <input type="checkbox" checked=${submodule} onChange=${(e) => { const v = e.currentTarget.checked; setSubmodule(v); load(taskId, activeKey, ctxOf({ submodule: v })); }} />
          submodule 差分を含む
        </label>
      </div>
      ${err ? html`<p class="data-error" role="alert">${err}</p>` : null}
      ${loading ? html`<p class="data-muted">読み込み中…</p>` : null}
      <div class="data-split data-git-split">
        <div class="data-list">
          ${rows.map((r) => html`<${Row} key=${gitRowKey(r)}
            class=${gitRowKey(r) === activeKey ? "data-row-selected" : ""}
            title=${r.label}
            badges=${r.meta ? [html`<${Badge} key="m" tone="neutral">${r.meta}<//>`] : []}
            meta=${r.subject ? [html`<span key="s">${r.subject}</span>`] : []}
            onOpen=${() => openRow(r)}
            actions=${r.kind === "show" ? [
              html`<${Button} key="base" size="sm" variant="ghost" title="diff the working tree against this commit" onClick=${() => { setBaseRev(r.rev); load(taskId, activeKey, ctxOf({ baseRev: r.rev })); }}>set base<//>`,
            ] : []} />`)}
        </div>
        <div class="data-pane">
          ${answerNote ? html`<div class="data-git-note">${answerNote}</div>` : null}
          ${note ? html`<div class="data-git-note">${note}</div>` : null}
          <pre class="data-pre data-git-pre" ref=${preRef}>${out.empty
            ? html`<span class="data-muted">${out.text}</span>`
            : lines.map((ln) => html`<span key=${ln.key}
                class=${[ln.cls ? `data-gd-${ln.cls}` : "", ln.filePath ? "data-git-link" : ""].filter(Boolean).join(" ") || undefined}
                title=${ln.filePath ? `open ${ln.filePath} whole` : undefined}
                onClick=${ln.filePath ? () => openFile(ln.filePath) : undefined}>${ln.line}${"\n"}</span>`)}</pre>
        </div>
      </div>
    <//>
  </div>`;
}
