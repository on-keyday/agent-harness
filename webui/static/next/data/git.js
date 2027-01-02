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
import { TaskField } from "../kit/task_field.js";
import { useStore, useSlice } from "../kernel/use_store.js";
import { harness } from "./bridge.js";
import { gitTarget } from "./slices.js";
import {
  buildGitRows, gitPartialSummary, gitRowKey, gitRowQuery, gitFileQuery, gitRowFromKey,
  gitDiffLines, gitStatusText, gitEmptyText, gitInitialKey, gitFindRow,
  gitTargetQuery, gitTargetLabel, gitNoDiffText,
} from "./git_model.js";

const EMPTY = { text: "", kind: "", clickable: false, truncated: false, query: null, empty: false };

export function GitView() {
  const tasks = useStore((s) => (s.snap && s.snap.tasks) || []);
  const target = useSlice(gitTarget);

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
  const [listNote, setListNote] = useState("");
  // The narrower question the view was opened with (gitTargetQuery), until a row
  // is chosen: a refresh asks it again.
  const [special, setSpecial] = useState(null);
  const maxCommits = useRef(0);
  // Which runner answered the latest query (cli.otherRunnerNote, or ""): kept
  // apart from note, which each view rewrites.
  const [answerNote, setAnswerNote] = useState("");
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");
  const preRef = useRef(null);
  const keepScroll = useRef(null); // {top, left} to put back after the next draw
  // A slow answer for a root the operator left is dropped: gen for the row list,
  // shown for the content, as choosing a row must not stop the list loading.
  const gen = useRef(0);
  const shown = useRef(0);

  // Every query goes through here, so the root and the submodule setting are
  // attached in one place.
  const query = async (tid, kind, opts, ctx) => {
    const res = await harness.gitQuery(tid, kind, {
      subrepo: ctx.subrepos.join("/"), submodule: ctx.submodule, ...opts,
    });
    setAnswerNote(res.note || "");
    return res;
  };

  const show = (tid, row, ctx, g) => ask(tid, gitRowQuery(row, ctx.baseRev), ctx, g);

  // ask puts one question's answer on screen.
  const ask = async (tid, q, ctx, g) => {
    if (!q) return;
    const res = await query(tid, q.kind, q.opts, ctx);
    if (g !== shown.current) return;
    if (!res.ok) throw new Error(res.stderr || res.status);
    let text = q.kind === "status" ? gitStatusText(res.entries)
      : q.kind === "subrepos" ? (res.subrepos || []).join("\n") : (res.text || "");
    let empty = gitEmptyText(q.kind);
    if (!text && q.kind === "diff" && q.opts.path) {
      const st = await query(tid, "status", { path: q.opts.path }, ctx);
      if (g !== shown.current) return;
      empty = gitNoDiffText(q.opts.path, st.entries);
    }
    setFileView("");
    setOut({ text: text || empty, kind: q.kind, clickable: (q.kind === "diff" || q.kind === "show") && !!text,
      truncated: !!res.truncated, query: q, empty: !text });
    setNote(res.truncated ? "truncated — raise --max-bytes on the command line to see more" : "");
  };

  // load opens the content and fills the row list beside it. The content is
  // asked for first and each list answer is drawn as it comes: finding nested
  // repositories walks the whole tree, seconds on a Windows runner.
  const load = async (tid, want, ctx, { preserveScroll = false, narrowed = null } = {}) => {
    const g = ++gen.current;
    const c = ++shown.current;
    setSpecial(narrowed);
    if (!tid) { setRows([]); setOut(EMPTY); return; }
    if (preserveScroll && preRef.current) keepScroll.current = { top: preRef.current.scrollTop, left: preRef.current.scrollLeft };
    setLoading(true);
    setErr("");
    setListNote("");
    setActiveKey(narrowed ? "" : want);
    const got = {};
    const part = (kind, opts) => query(tid, kind, opts, ctx).then((r) => {
      if (g !== gen.current) return;
      got[kind] = r;
      const sum = gitPartialSummary(got, ctx.baseRev);
      setRows(buildGitRows(sum));
      if (sum.commitsTruncated) setListNote(`コミットの一覧は新しい ${sum.commits.length} 件までです`);
    });
    if (!preserveScroll) setRows(buildGitRows(gitPartialSummary({}, ctx.baseRev)));
    const fail = (e) => { if (g === gen.current) setErr(e.message || String(e)); };
    const content = (narrowed ? ask(tid, narrowed, ctx, c) : show(tid, gitRowFromKey(want), ctx, c)).catch(fail);
    const list = [
      part("log", maxCommits.current ? { maxCommits: maxCommits.current } : {}).catch(fail),
      part("status", {}).catch(fail),
      part("subrepos", {}).catch(() => {}), // no rows for them, not an error
    ];
    await content;
    if (c === shown.current) setLoading(false);
    await Promise.all(list);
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
      maxCommits.current = opts.max || 0;
      load(target.taskId, gitInitialKey(target.sub, opts), ctx, { narrowed: gitTargetQuery(target.sub, opts) });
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
    const g = ++shown.current;
    setSpecial(null);
    setActiveKey(gitRowKey(row));
    setLoading(true);
    setErr("");
    try {
      await show(taskId, row, ctxOf(), g);
    } catch (e) {
      if (g === shown.current) setErr(e.message || String(e));
    } finally {
      if (g === shown.current) setLoading(false);
    }
  };

  // openFile shows one file whole, from the side the diff on screen shows.
  const openFile = async (path) => {
    if (!taskId || !path || !out.query) return;
    const g = ++shown.current;
    const q = gitFileQuery(out.query, path);
    setLoading(true);
    setErr("");
    try {
      const res = await query(taskId, q.kind, q.opts, ctxOf());
      if (g !== shown.current) return;
      if (!res.ok) throw new Error(res.stderr || res.status);
      setFileView(path);
      setOut({ text: res.text || gitEmptyText("file"), kind: "file", clickable: false, truncated: !!res.truncated, query: out.query, empty: !res.text });
      setNote(`${path} — ${res.truncated ? "truncated" : "whole file"}`);
    } catch (e) {
      if (g === shown.current) setErr(e.message || String(e));
    } finally {
      if (g === shown.current) setLoading(false);
    }
  };

  const activeIx = activeKey ? gitFindRow(rows, activeKey) : -1;
  // again re-asks what is on screen: the narrowed question, or the row.
  const again = (ctx, opts = {}) => load(taskId, activeKey || "worktree", ctx, { ...opts, narrowed: special });
  const lines = out.empty ? [] : gitDiffLines(out.text, out.clickable);

  return html`<div class="data-view">
    <${Card} title="Git">
      <div class="data-toolbar">
        ${/* Every task, the finished included: a retained branch stays readable (IA §5.2). */ null}
        <${TaskField} tasks=${tasks} value=${taskId} onChange=${(id) => {
          maxCommits.current = 0;
          setTaskId(id); setBaseRev(""); setSubrepos([]); setSubmodule(false);
          load(id, "worktree", { baseRev: "", subrepos: [], submodule: false });
        }} />
      </div>
      <div class="data-bar">
        <${RefreshButton} disabled=${!taskId} onRefresh=${() => again(ctxOf(), { preserveScroll: true })} />
        <span class="data-muted">Base: <code>${baseRev ? baseRev.slice(0, 12) : "HEAD"}</code></span>
        <${Button} size="sm" disabled=${!taskId || !baseRev} onClick=${() => { setBaseRev(""); load(taskId, activeKey || "worktree", ctxOf({ baseRev: "" })); }}>Base を HEAD に戻す<//>
        <span class="data-muted">Repo: <code>${subrepos.length ? subrepos.join("/") : "(root)"}</code></span>
        ${subrepos.length ? html`<${Button} size="sm" onClick=${() => {
          const next = subrepos.slice(0, -1);
          setSubrepos(next); setBaseRev("");
          load(taskId, "worktree", ctxOf({ subrepos: next, baseRev: "" }));
        }}>↰ 親 repo へ<//>` : null}
        ${fileView ? html`<${Button} size="sm" onClick=${() => again(ctxOf())}>← 差分に戻る<//>` : null}
        <label class="data-check">
          <input type="checkbox" checked=${submodule} onChange=${(e) => { const v = e.currentTarget.checked; setSubmodule(v); again(ctxOf({ submodule: v })); }} />
          submodule 差分を含む
        </label>
      </div>
      ${err ? html`<p class="data-error" role="alert">${err}</p>` : null}
      ${loading ? html`<p class="data-muted">読み込み中…</p>` : null}
      <div class="data-split data-git-split">
        <div class="data-list">
          ${rows.map((r, i) => html`<${Row} key=${gitRowKey(r)}
            class=${i === activeIx ? "data-row-selected" : ""}
            title=${r.label}
            badges=${r.meta ? [html`<${Badge} key="m" tone="neutral">${r.meta}<//>`] : []}
            meta=${r.subject ? [html`<span key="s">${r.subject}</span>`] : []}
            onOpen=${() => openRow(r)}
            actions=${r.kind === "show" ? [
              html`<${Button} key="base" size="sm" variant="ghost" title="diff the working tree against this commit" onClick=${() => { setBaseRev(r.rev); load(taskId, activeKey || "worktree", ctxOf({ baseRev: r.rev })); }}>set base<//>`,
            ] : []} />`)}
          ${listNote ? html`<p class="data-muted">${listNote}</p>` : null}
        </div>
        <div class="data-pane">
          ${answerNote ? html`<div class="data-git-note">${answerNote}</div>` : null}
          ${special ? html`<div class="data-git-note">${gitTargetLabel(special)}</div>` : null}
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
