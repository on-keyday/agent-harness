// Board view (data unit: D-013..D-019; architecture spec §8 item 5, IA §8.6).
// STRICT RULE (structure_test.mjs C3): NO Number(), parseInt(), or parseFloat()
// anywhere in data/board*.js — board seq values are 64-bit decimal strings.
import { useEffect, useRef, useState } from "preact/hooks";
import { isKey } from "../kit/keys.js";
import { html } from "../kit/html.js";
import { Button, RefreshButton } from "../kit/button.js";
import { Row } from "../kit/row.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { Dialog, askConfirm, askText } from "../kit/dialog.js";
import { TaskPick } from "../kit/task_pick.js";
import { writeText } from "../kit/clipboard.js";
import { pushNotice } from "../kit/notice.js";
import { useStore } from "../kernel/use_store.js";
import { principalText } from "../kernel/connection.js";
import {
  triggerDownload,
  boardOlderCursor,
  boardSendRequest,
  boardSendDefaults,
  boardComposeReplyDefault,
  boardComposeTarget,
  boardSendResultLine,
  boardOpenTopicName,
  boardFlushResultLine,
  boardArchiveResultLine,
  boardTimeLabel,
  boardRetainButtonLabel,
  boardRetainResultLine,
  boardPatternLabel,
  boardRowRemoval,
} from "../kernel/classic.js";
import { harness } from "./bridge.js";
import {
  seqString,
  mergeTopicsAndSubscribers,
  chainExportFile,
  topicMessageText,
  chainSections,
  chainMeta,
  boardMsgMeta,
  contactsLabel,
  contactsTotal,
} from "./board_model.js";

// param: a topic name to open straight away (the task detail's 💬 Board).
export function BoardView({ param = "" } = {}) {
  const connPhase = useStore((s) => s.conn.phase);
  const allTasks = useStore((s) => (s.snap && s.snap.tasks) || []);
  const [mode, setMode] = useState("topics"); // "topics" | "chains" | "archives"
  const [topics, setTopics] = useState([]);
  const [activeTopic, setActiveTopic] = useState(param);
  const [topicMeta, setTopicMeta] = useState(null);
  const [msgs, setMsgs] = useState([]);
  const [subs, setSubs] = useState([]);
  const me = useStore((s) => principalText(s.conn.principal));
  const [subsOpen, setSubsOpen] = useState(false);
  const [opsOpen, setOpsOpen] = useState(false);
  const [memberOpen, setMemberOpen] = useState(false);
  const [memberOp, setMemberOp] = useState("join"); // "join" | "leave"
  const [memberTaskId, setMemberTaskId] = useState("");
  const [openTopicInput, setOpenTopicInput] = useState("");
  const [composeBody, setComposeBody] = useState("");
  const [replySeq, setReplySeq] = useState("");
  const [wakeChecked, setWakeChecked] = useState(() => boardSendDefaults({}).wake);
  const [keepChecked, setKeepChecked] = useState(() => boardSendDefaults({}).keep);
  // reply-to: where an answer to this message goes. Without one an agent's
  // answer is refused (no_reply_route), which reads here as an agent that never
  // answered. It starts at chat.operator and follows the open topic's default
  // (boardComposeReplyDefault: the topic itself when every subscriber is a
  // member) only while it still holds what the composer last set by itself, so
  // what the operator typed is never overwritten; empty sends none. The
  // classic board's behaviour, which this view had dropped (it sent "").
  const [replyTo, setReplyTo] = useState(() => boardSendDefaults({}).replyTo);
  const autoReplyTo = useRef(boardSendDefaults({}).replyTo);

  const [chains, setChains] = useState(null);
  const [exportOpen, setExportOpen] = useState(false);
  const [exportFormat, setExportFormat] = useState("text"); // "text" | "json"
  const [archives, setArchives] = useState([]);
  const [archiveFilter, setArchiveFilter] = useState("");
  const [activeArchive, setActiveArchive] = useState(null);
  const [archiveMsgs, setArchiveMsgs] = useState([]);
  // The id of the archive on screen, so a reply for one left since is dropped.
  const openArchiveId = useRef("");
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");

  const loadTopics = async () => {
    setLoading(true);
    setErr("");
    try {
      const [ts, ss] = await Promise.all([
        harness.boardTopics(),
        harness.boardSubscribers("").catch(() => []),
      ]);
      setTopics(mergeTopicsAndSubscribers(ts, ss));
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  const loadTopic = async (name) => {
    if (!name) return;
    setActiveTopic(name);
    setLoading(true);
    setErr("");
    try {
      const [r, ss, ts] = await Promise.all([
        harness.boardRead(name),
        harness.boardSubscribers(name).catch(() => []),
        harness.boardTopics().catch(() => []),
      ]);
      setMsgs((r && r.msgs) || []);
      setSubs(ss || []);
      const def = boardComposeReplyDefault(name, ss || []);
      setReplyTo((cur) => {
        if (cur !== autoReplyTo.current) return cur;
        autoReplyTo.current = def;
        return def;
      });
      const found = (ts || []).find((t) => t.name === name) || null;
      setTopicMeta(found);
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  const loadOlderMsgs = async () => {
    if (!activeTopic) return;
    // With nothing on screen the cursor is "0", from the newest: after a flush
    // the disk log is all a retained topic has.
    const cursor = boardOlderCursor(msgs.map((m) => seqString(m.seq)));
    try {
      // The bridge reads beforeSeq only with a limit after it; without one it
      // answers every retained message again. 64 is the old page's page.
      const r = await harness.boardRead(activeTopic, cursor, 64);
      const older = (r && r.msgs) || [];
      if (!older.length) { pushNotice({ level: "info", text: "これ以上古いメッセージはありません" }); return; }
      setMsgs((prev) => [...older, ...prev]);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const loadChains = async () => {
    setLoading(true);
    setErr("");
    try {
      const r = await harness.boardThread();
      setChains(r);
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  const closeArchive = () => {
    openArchiveId.current = "";
    setActiveArchive(null);
    setArchiveMsgs([]);
  };

  const purgeArchiveMsg = async (seq) => {
    const a = activeArchive;
    const s = seqString(seq);
    const ok = await askConfirm({ title: "Archive Purge", message: `メッセージ #${s} をアーカイブ ${a.id} から完全削除しますか?`, danger: true, confirmLabel: "Purge" });
    if (!ok) return;
    try {
      await harness.boardArchivePurge(a.id, s);
      await openArchive(a);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const loadArchives = async (topicFilter = archiveFilter) => {
    setLoading(true);
    setErr("");
    closeArchive();
    try {
      const list = await harness.boardArchives(topicFilter || undefined);
      setArchives(list || []);
    } catch (e) {
      setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  const openArchive = async (row) => {
    openArchiveId.current = row.id;
    setActiveArchive(row);
    setArchiveMsgs([]);
    setLoading(true);
    setErr("");
    try {
      // "0" is "from the newest": the bridge parses beforeSeq as a decimal and refuses "".
      const r = await harness.boardArchiveRead(row.id, "0", 64);
      if (openArchiveId.current !== row.id) return;
      if (!r.found) setErr("このアーカイブはもうありません");
      else setArchiveMsgs(r.msgs || []);
    } catch (e) {
      if (openArchiveId.current === row.id) setErr(e.message || String(e));
    } finally {
      setLoading(false);
    }
  };

  const loadOlderArchiveMsgs = async () => {
    if (!activeArchive || !archiveMsgs.length) return;
    const id = activeArchive.id;
    try {
      const r = await harness.boardArchiveRead(id, boardOlderCursor(archiveMsgs.map((m) => seqString(m.seq))), 64);
      if (openArchiveId.current !== id) return;
      const older = (r && r.msgs) || [];
      if (!older.length) { pushNotice({ level: "info", text: "これ以上古いメッセージはありません" }); return; }
      setArchiveMsgs((prev) => [...older, ...prev]);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  useEffect(() => {
    if (connPhase !== "connected") return;
    if (mode === "chains") loadChains();
    else if (mode === "archives") loadArchives();
    else if (activeTopic) loadTopic(activeTopic);
    else loadTopics();
  }, [connPhase, mode]);

  const sendMsg = async () => {
    const body = composeBody.trim();
    if (!activeTopic || !body) return;
    // A reply names its parent only: the server routes it, and the open topic
    // is not necessarily where the answer belongs.
    const req = boardSendRequest({
      ...boardComposeTarget(activeTopic, replySeq),
      replyTo: replyTo.trim(),
      wake: wakeChecked,
      keep: keepChecked,
      body,
    });
    try {
      const res = await harness.boardSend(req);
      pushNotice({ level: "info", text: boardSendResultLine(res, req) });
      setComposeBody("");
      setReplySeq("");
      // Back to the defaults, so a reply-to cleared for one message does not
      // silently carry over to the next.
      const d = boardSendDefaults({});
      const def = boardComposeReplyDefault(activeTopic, subs);
      autoReplyTo.current = def;
      setReplyTo(def);
      setWakeChecked(d.wake);
      setKeepChecked(d.keep);
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: `送信失敗: ${e.message || e}` });
    }
  };

  const retractMsg = async (seq) => {
    const s = seqString(seq);
    const ok = await askConfirm({ title: "取り下げ", message: `メッセージ #${s} を取り下げますか?`, confirmLabel: "取り下げ" });
    if (!ok) return;
    try {
      await harness.boardRetract(activeTopic, s);
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const purgeMsg = async (seq) => {
    const s = seqString(seq);
    const ok = await askConfirm({ title: "完全削除 (Purge)", message: `メッセージ #${s} を "${activeTopic}" から完全削除しますか?`, danger: true, confirmLabel: "Purge" });
    if (!ok) return;
    try {
      await harness.boardPurge(activeTopic, s);
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const doRetain = async () => {
    setOpsOpen(false);
    const val = await askText({
      title: "Retain 設定",
      message: `"${activeTopic}" の保持期限 (例: forever / 168h / 24h)`,
      defaultValue: "forever",
      validate: (v) => (v.trim() ? "" : "期限を入力してください"),
    });
    if (!val) return;
    try {
      const r = await harness.boardRetain(activeTopic, val.trim());
      pushNotice({ level: "info", text: boardRetainResultLine(activeTopic, r && r.label) });
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const doUnretain = async () => {
    setOpsOpen(false);
    const ok = await askConfirm({ title: "Retain 解除", message: `"${activeTopic}" の保持を解除しますか? disk の写しを消し、最後の投稿から 30 分で消える通常の topic に戻ります。`, danger: true, confirmLabel: "解除" });
    if (!ok) return;
    try {
      const r = await harness.boardUnretain(activeTopic);
      pushNotice({ level: "info", text: boardRetainResultLine(activeTopic, r && r.label) });
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const doFlush = async () => {
    setOpsOpen(false);
    const ok = await askConfirm({ title: "Flush", message: `"${activeTopic}" のメモリ上のメッセージを、未読も含めて空にしますか? disk の log には全部残り、「古いメッセージを読む」で読めます。`, confirmLabel: "Flush" });
    if (!ok) return;
    try {
      const r = await harness.boardFlush(activeTopic);
      pushNotice({ level: "info", text: boardFlushResultLine(activeTopic, r) });
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const doArchive = async () => {
    setOpsOpen(false);
    try {
      const r = await harness.boardArchive(activeTopic);
      pushNotice({ level: "info", text: boardArchiveResultLine(activeTopic, r) });
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const doWake = async () => {
    setOpsOpen(false);
    try {
      const r = await harness.boardWake(activeTopic);
      pushNotice({ level: "info", text: `Wake: ${(r && r.woken) || 0} 件` });
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const doPurgeTopic = async () => {
    setOpsOpen(false);
    const ok = await askConfirm({ title: "Topic Purge", message: `"${activeTopic}" の全メッセージを完全削除しますか?`, danger: true, confirmLabel: "Purge topic" });
    if (!ok) return;
    try {
      await harness.boardPurge(activeTopic, "0"); // seq 0 = the whole topic; "" is refused
      pushNotice({ level: "info", text: `Purge 完了: ${activeTopic}` });
      setActiveTopic("");
      await loadTopics();
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const submitMember = async () => {
    if (!activeTopic || !memberTaskId) return;
    try {
      await harness.boardMembership(memberTaskId, activeTopic, memberOp);
      pushNotice({ level: "info", text: `${memberOp}: ${memberTaskId.slice(0, 8)} → ${activeTopic}` });
      setMemberOpen(false);
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const clearContacts = async (taskId, topic = "") => {
    const what = topic ? `contact ${topic}` : "contact を全部";
    const ok = await askConfirm({ title: "Contact 削除", message: `${taskId.slice(0, 8)} の ${what} を削除しますか? board_peer が無ければ、そこへ再び宛てられるまで publish できなくなります。`, danger: true, confirmLabel: "削除" });
    if (!ok) return;
    try {
      await harness.boardContactsClear(taskId, topic);
      await loadTopic(activeTopic);
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  // ↩ on a chain row: open that row's topic with the reply target armed (the
  // composer lives in the topic view).
  const replyFromChain = (r) => {
    setReplySeq(seqString(r.seq));
    setMode("topics");
    loadTopic(r.topic);
  };

  const threadOp = async (key, kind) => {
    const ok = await askConfirm({
      title: kind === "purge" ? "スレッド Purge" : "スレッド取り下げ",
      message: kind === "purge"
        ? `スレッド ${key} の全メッセージを、全 topic から完全削除しますか? 元に戻せず、board の外に写しはありません。残すなら先に Export してください。`
        : `スレッド ${key} の全メッセージを取り下げますか? agent には届かなくなり、ここでは読めます。`,
      danger: kind === "purge",
      confirmLabel: kind === "purge" ? "Purge" : "取り下げ",
    });
    if (!ok) return;
    try {
      const r = kind === "purge"
        ? await harness.boardPurgeThread(key)
        : await harness.boardRetractThread(key);
      pushNotice({ level: "info", text: (r && r.summary) || `${kind} 完了` });
      if (r && r.stoppedBy) pushNotice({ level: "error", text: `${kind} は途中で止まりました: ${r.stoppedBy}` });
      await loadChains();
    } catch (e) {
      pushNotice({ level: "error", text: e.message || String(e) });
    }
  };

  const retainable = activeTopic ? !!harness.boardRetainable(activeTopic) : false;
  const joinable = activeTopic ? !!harness.boardJoinable(activeTopic) : false;
  const exportText = exportOpen ? chainExportFile(chains, exportFormat, new Date()).text : "";

  return html`<div class="data-view">
    <${Card} title="Board">
      <div class="data-bar">
        <${Button} size="sm" pressed=${mode === "topics"} onClick=${() => { setMode("topics"); setActiveTopic(""); loadTopics(); }}>Topics<//>
        <${Button} size="sm" pressed=${mode === "chains"} onClick=${() => { setMode("chains"); setActiveTopic(""); loadChains(); }}>Chains<//>
        <${Button} size="sm" pressed=${mode === "archives"} onClick=${() => { setMode("archives"); setArchiveFilter(""); loadArchives(""); }}>🗄 Archives<//>
        <${RefreshButton} onRefresh=${() => {
          if (mode === "chains") return loadChains();
          if (mode === "archives") return loadArchives();
          if (activeTopic) return loadTopic(activeTopic);
          return loadTopics();
        }} />
        ${mode === "chains" && chains ? html`<${Button} size="sm" onClick=${() => setExportOpen(true)}>⭳ Export<//>` : null}
      </div>
      ${err ? html`<p class="data-error">${err}</p>` : null}
      ${loading ? html`<p class="data-muted">読み込み中…</p>` : null}

      ${mode === "topics" && !activeTopic ? html`<div>
        <div class="data-bar">
          <input class="kit-input data-grow" value=${openTopicInput} placeholder="topic 名を直接開く (例: chat.12345678)"
            onInput=${(e) => setOpenTopicInput(e.currentTarget.value)}
            onKeyDown=${(e) => { if (isKey(e)) { const n = boardOpenTopicName(openTopicInput); if (n) loadTopic(n); } }} />
          <${Button} size="sm" onClick=${() => { const n = boardOpenTopicName(openTopicInput); if (n) loadTopic(n); }}>開く<//>
        </div>
        <div class="data-list">
          ${!loading && topics.length === 0 ? html`<p class="data-muted">(topics はありません)</p>` : null}
          ${topics.map((t) => html`<${Row} key=${t.name}
            title=${t.name}
            badges=${[
              t.published ? html`<${Badge} key="c" tone="info">${t.msgCount} msgs<//>` : html`<${Badge} key="u" tone="neutral">未発行<//>`,
              // Apart from msgs, which counts what a subscriber would receive: a
              // topic emptied by retraction still holds something to read.
              t.retractedCount ? html`<${Badge} key="x" tone="warn">${t.retractedCount} retracted<//>` : null,
              t.retain ? html`<${Badge} key="r" tone="warn">${t.retain}<//>` : null,
            ].filter(Boolean)}
            meta=${[
              t.lastPublishedAtMs ? html`<span key="t">${boardTimeLabel(t.lastPublishedAtMs)}</span>` : null,
              t.subCount ? html`<span key="s">subs: ${t.subCount}</span>` : null,
            ].filter(Boolean)}
            onOpen=${() => loadTopic(t.name)} />`)}
        </div>
      </div>` : null}

      ${mode === "topics" && activeTopic ? html`<div class="data-topic">
        <div class="data-bar">
          <${Button} size="sm" onClick=${() => { setActiveTopic(""); loadTopics(); }}>← Topics<//>
          <strong class="data-topic-name">${activeTopic}</strong>
          <${Button} size="sm" onClick=${() => setSubsOpen((v) => !v)}>購読者 (${subs.length}) · contacts ${contactsTotal(subs)}<//>
          <${Button} size="sm" onClick=${() => setOpsOpen(true)}>⋯ 運用<//>
        </div>
        ${subsOpen ? html`<${Card} title="購読者" actions=${joinable ? [
          html`<${Button} key="j" size="sm" needs="BoardMembership" onClick=${() => { setMemberOp("join"); setMemberOpen(true); }}>＋ 参加<//>`,
        ] : []}>
          ${subs.length === 0 ? html`<p class="data-muted">購読者なし</p>` : subs.map((s) => html`<${Row} key=${s.taskId}
            title=${`${String(s.taskId || "").slice(0, 8)} ${s.hostname || ""} ${s.agentProfile || ""}`}
            meta=${[
              ...(s.patterns || []).map((p, idx) => html`<${Badge} key=${idx} tone="neutral">${boardPatternLabel(p)}<//>`),
              html`<${Badge} key="ct" tone=${(s.contacts || []).length ? "info" : "neutral"}>${contactsLabel(s.contacts)}<//>`,
              ...(s.contacts || []).map((ct) => html`<${Button} key=${`c-${ct}`} size="sm" variant="ghost" needs="BoardContactsClear" onClick=${() => clearContacts(s.taskId, ct)}>${ct} ×<//>`),
            ]}
            actions=${[
              // A member leaves (membership and subscription); anyone else is
              // unsubscribed -- on every topic, joinable or not, as the
              // classic panel did.
              (() => {
                const removal = boardRowRemoval(s, activeTopic);
                return html`<${Button} key="rm" size="sm" variant="ghost" needs="BoardMembership"
                  title=${removal.op === "leave"
                    ? `End ${s.taskId}'s membership of ${activeTopic} and its subscription (board leave)`
                    : `Unsubscribe ${s.taskId} from ${activeTopic} (board unsubscribe)`}
                  onClick=${async () => {
                    await harness.boardMembership(s.taskId, activeTopic, removal.op);
                    await loadTopic(activeTopic);
                  }}>${removal.label}<//>`;
              })(),
              (s.contacts && s.contacts.length) ? html`<${Button} key="cl" size="sm" variant="danger" needs="BoardContactsClear" onClick=${() => clearContacts(s.taskId, "")}>全消去 (${s.contacts.length})<//>` : null,
            ].filter(Boolean)} />`)}
        <//>` : null}
        <div class="data-bar">
          <${Button} size="sm" onClick=${loadOlderMsgs}>古いメッセージを読む<//>
        </div>
        <div class="data-list">
          ${!loading && msgs.length === 0 ? html`<p class="data-muted">(メッセージはありません)</p>` : null}
          ${msgs.map((m) => {
            const s = seqString(m.seq);
            return html`<${Card} key=${s}
              title=${`#${s} ${m.senderParty || "-"}`}
              badges=${[
                m.agentProfile ? html`<${Badge} key="a" tone="info">${m.agentProfile}<//>` : null,
                m.retracted ? html`<${Badge} key="r" tone="warn">retracted${m.retractedBy ? " by=" + m.retractedBy : ""}<//>` : null,
              ].filter(Boolean)}
              actions=${[
                html`<${Button} key="rep" size="sm" variant="ghost" onClick=${() => setReplySeq(s)}>↩ 返信<//>`,
                !m.retracted ? html`<${Button} key="ret" size="sm" variant="ghost" needs="BoardRetract" onClick=${() => retractMsg(s)}>取り下げ<//>` : null,
                html`<${Button} key="prg" size="sm" variant="danger" needs="BoardPurge" onClick=${() => purgeMsg(s)}>Purge<//>`,
              ].filter(Boolean)}>
              <p class="data-chain-meta">${boardMsgMeta(m, boardTimeLabel(m.receivedAtMs))}</p>
              <pre class="data-pre">${topicMessageText(m)}</pre>
            <//>`;
          })}
        </div>
        <div class="data-compose">
          ${replySeq ? html`<div class="data-bar">
            <${Badge} tone="info">返信先: #${replySeq}<//>
            <${Button} size="sm" variant="ghost" onClick=${() => setReplySeq("")}>× 解除<//>
          </div>` : null}
          <textarea class="kit-textarea" rows="3" value=${composeBody}
            placeholder=${`${me} として送信（Enter 送信 / Shift+Enter 改行）`}
            onInput=${(e) => setComposeBody(e.currentTarget.value)}
            onKeyDown=${(e) => { if (isKey(e) && !e.shiftKey) { e.preventDefault(); sendMsg(); } }} />
          <div class="data-bar">
            <label class="data-check" title="返事の届け先 (--reply-to)。空なら返事を求めない">reply-to <input class="kit-input" value=${replyTo} placeholder="なし" onInput=${(e) => setReplyTo(e.currentTarget.value)} /></label>
            <label class="data-check"><input type="checkbox" checked=${wakeChecked} onChange=${(e) => setWakeChecked(e.currentTarget.checked)} /> wake</label>
            <label class="data-check"><input type="checkbox" checked=${keepChecked} onChange=${(e) => setKeepChecked(e.currentTarget.checked)} /> 返信後も残す</label>
            <${Button} size="sm" variant="primary" needs="BoardSend" disabled=${!composeBody.trim()} onClick=${sendMsg}>送信<//>
          </div>
        </div>
      </div>` : null}

      ${mode === "chains" ? html`<div class="data-list">
        ${chains && chains.window ? html`<p class="data-muted">${chains.window}</p>` : null}
        ${!loading && chainSections(chains).length === 0 ? html`<p class="data-muted">(チェーンはありません)</p>` : null}
        ${chainSections(chains).map((c) => html`<${Card} key=${c.key}
          title=${c.header}
          badges=${[html`<${Badge} key="n" tone="info">${c.rows.length} msgs<//>`]}
          actions=${[
            html`<${Button} key="rt" size="sm" needs="BoardRetract" onClick=${() => threadOp(c.key, "retract")}>スレッド取り下げ<//>`,
            html`<${Button} key="pg" size="sm" variant="danger" needs="BoardPurge" onClick=${() => threadOp(c.key, "purge")}>スレッド Purge<//>`,
          ]}>
          ${c.rows.map((r) => html`<div key=${r.topic + "#" + r.seq} class=${"data-chain-row" + (r.retracted ? " is-retracted" : "")}>
            <div class="data-chain-head">
              <span class="data-chain-gutter">${r.gutter || ""}</span>
              <span class="data-chain-meta">${chainMeta(r)}</span>
              ${r.orphan ? html`<${Badge} tone="warn" title="親がリテンション窓の外、またはこの画面で読めない topic にあります">ORPHAN<//>` : null}
              ${r.retracted ? html`<${Badge} tone="warn">retracted${r.retractedBy ? " by=" + r.retractedBy : ""}<//>` : null}
              <${Button} size="sm" variant="ghost" title=${`#${r.seq} に ${me} として返信`} onClick=${() => replyFromChain(r)}>↩<//>
            </div>
            <pre class="data-pre">${topicMessageText({ payload: r.body })}</pre>
          </div>`)}
        <//>`)}
      </div>` : null}

      ${mode === "archives" && !activeArchive ? html`<div class="data-list">
        ${!loading && archives.length === 0 ? html`<p class="data-muted">(アーカイブはありません)</p>` : null}
        ${archives.map((a) => html`<${Row} key=${a.id}
          title=${`${a.topic || ""} (${a.id})`}
          badges=${[html`<${Badge} key="c" tone="neutral">${a.count || 0} msgs<//>`]}
          meta=${[a.atMs ? html`<span key="t">${boardTimeLabel(a.atMs)}</span>` : null].filter(Boolean)}
          onOpen=${() => openArchive(a)}
          actions=${[
            html`<${Button} key="p" size="sm" variant="danger" needs="BoardArchivePurge" onClick=${async () => {
              const ok = await askConfirm({ title: "Archive Purge", message: `アーカイブ ${a.id} (${a.topic || ""}、${a.count || 0} 件) を削除しますか? ファイルごと消え、元に戻せません。`, danger: true, confirmLabel: "削除" });
              if (!ok) return;
              try {
                await harness.boardArchivePurge(a.id, "0"); // seq 0 = the whole archive; "" is refused
                await loadArchives();
              } catch (e) {
                pushNotice({ level: "error", text: e.message || String(e) });
              }
            }}>Purge<//>`,
          ]} />`)}
      </div>` : null}

      ${mode === "archives" && activeArchive ? html`<div>
        <div class="data-bar">
          <${Button} size="sm" onClick=${() => { setErr(""); closeArchive(); }}>← Archives<//>
          <strong>${activeArchive.topic} (${activeArchive.id})</strong>
          <${Button} size="sm" disabled=${archiveMsgs.length === 0} onClick=${loadOlderArchiveMsgs}>古いメッセージを読む<//>
        </div>
        <div class="data-list">
          ${archiveMsgs.map((m) => html`<${Card} key=${seqString(m.seq)} title=${`#${seqString(m.seq)} ${m.senderParty || "-"}`}
            badges=${[
              m.agentProfile ? html`<${Badge} key="a" tone="info">${m.agentProfile}<//>` : null,
              m.receivedAtMs ? html`<span key="t">${boardTimeLabel(m.receivedAtMs)}</span>` : null,
              m.retracted ? html`<${Badge} key="r" tone="warn">retracted${m.retractedBy ? " by=" + m.retractedBy : ""}<//>` : null,
            ].filter(Boolean)}
            actions=${[html`<${Button} key="prg" size="sm" variant="danger" needs="BoardArchivePurge" onClick=${() => purgeArchiveMsg(m.seq)}>Purge<//>`]}>
            <p class="data-chain-meta">${boardMsgMeta(m, "", { shown: false })}</p>
            <pre class="data-pre">${topicMessageText(m)}</pre>
          <//>`)}
        </div>
      </div>` : null}
    <//>

    <${Dialog} open=${opsOpen} size="sm" title=${`Topic 運用: ${activeTopic}`} onClose=${() => setOpsOpen(false)}>
      <div class="data-menu">
        ${retainable ? html`<${Button} needs="BoardRetain" onClick=${doRetain}>⏳ ${boardRetainButtonLabel(!!(topicMeta && topicMeta.retain))}<//>` : null}
        ${retainable && topicMeta && topicMeta.retain ? html`<${Button} needs="BoardRetain" onClick=${doUnretain}>Retain 解除<//>` : null}
        <${Button} needs="BoardFlush" onClick=${doFlush}>⇣ Flush (メモリを空に)<//>
        <${Button} needs="BoardArchive" onClick=${doArchive}>🗄 Archive 作成<//>
        <${Button} onClick=${() => { setOpsOpen(false); setMode("archives"); setArchiveFilter(activeTopic); loadArchives(activeTopic); }}>アーカイブ一覧<//>
        <${Button} needs="BoardWake" onClick=${doWake}>⏰ Wake<//>
        <${Button} variant="danger" needs="BoardPurge" onClick=${doPurgeTopic}>Purge topic<//>
      </div>
    <//>

    <${Dialog} open=${memberOpen} form size="md" title="購読者の追加" onClose=${() => setMemberOpen(false)}
        actions=${[
          html`<${Button} key="no" onClick=${() => setMemberOpen(false)}>キャンセル<//>`,
          html`<${Button} key="ok" variant="primary" needs="BoardMembership" disabled=${!memberTaskId} onClick=${submitMember}>適用<//>`,
        ]}>
      <${TaskPick} tasks=${allTasks} mode="radio" frozen value=${memberTaskId ? [memberTaskId] : []}
        onChange=${(ids) => setMemberTaskId(ids[0] || "")} />
    <//>

    <${Dialog} open=${exportOpen} size="lg" title="Board Chains Export" onClose=${() => setExportOpen(false)}
        actions=${[
          html`<${Button} key="text" size="sm" pressed=${exportFormat === "text"} onClick=${() => setExportFormat("text")}>Text<//>`,
          html`<${Button} key="json" size="sm" pressed=${exportFormat === "json"} onClick=${() => setExportFormat("json")}>JSON<//>`,
          html`<${Button} key="cp" size="sm" onClick=${async () => {
            const ok = await writeText(exportText);
            pushNotice({ level: ok ? "info" : "warn", text: ok ? "コピーしました" : "コピーできませんでした" });
          }}>⧉ コピー<//>`,
          html`<${Button} key="dl" size="sm" onClick=${() => {
            const f = chainExportFile(chains, exportFormat, new Date());
            triggerDownload(new TextEncoder().encode(f.text), f.name);
          }}>⤓ Download<//>`,
        ]}>
      <pre class="data-pre">${exportText || "(empty)"}</pre>
    <//>
  </div>`;
}
