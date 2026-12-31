// Runners (manage:#36-45; IA §6.2, §15.8): one screen for what the old page
// split between the Runners panel, its h2's two buttons and the Runner keys
// dialog — the connected runners (with ⏏ Kick and 📜 Log), 📜 Server log, the
// enrolled keys (＋ Enroll / ✕ Unenroll / ⧉) and the dial records (＋ Dial
// record / ✕ Remove / ⇄ Dial once). Every write is the bridge function the
// command line's verb calls; its line goes to the command output. Unenroll and
// Kick never force on the first request: an in_use refusal (cli.ForceOffer) is
// offered again, with force, naming what is in the way (forceStep).
import { repoLabel } from "../kernel/repo_label.js";
import { useEffect, useRef, useState } from "preact/hooks";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { Card } from "../kit/card.js";
import { Badge } from "../kit/badge.js";
import { Dialog, askConfirm } from "../kit/dialog.js";
import { Field } from "../kit/field.js";
import { writeText } from "../kit/clipboard.js";
import { invoke } from "../kernel/intents.js";
import { useStore } from "../kernel/use_store.js";
import {
  runnerRowModel, runnerTasks, runnerKeyRowModel, runnerDialRowModel, forceStep, enrollFormErrors, dialFormErrors, relayChoices, } from "../kernel/classic.js";
import { harness } from "./bridge.js";
import { report, errorText } from "./state.js";
import { runnersInOrder, runnersEmptyText, runnersLimitedText, servesChoices } from "./runners_model.js";
import { useLoad, Loading } from "./screen.js";
import { TaskChecklist } from "./authority.js";
import { maintChoices } from "./maint_model.js";
import { RootsDialog } from "./runner_roots.js";
import { buildBadge, buildGroupLines } from "./build_model.js";
import { logView, withOlder, olderState } from "./host_log_model.js";

const statusTone = (s) => (s === "Idle" ? "ok" : s === "Busy" || s === "Draining" ? "warn" : s === "Offline" ? "muted" : "info");
const snapRunners = (s) => (s.snap && s.snap.runners) || [];
const snapTasks = (s) => (s.snap && s.snap.tasks) || [];

// runForceFlow: a destructive request, then — only on an in_use refusal and
// the operator's yes — once more with force.
async function runForceFlow(call) {
  try {
    let o = await call(false);
    report(o.text.trimEnd());
    const s = forceStep(o);
    if (!s.done && await askConfirm({ title: "force?", message: s.confirmForce, danger: true, confirmLabel: "force" })) {
      o = await call(true);
      report(o.text.trimEnd());
    }
  } catch (e) {
    report(errorText(e), "error");
  }
}

// LogDialog: the tail of a process log, and ⇡ 前を読む at the top of it to
// prepend the part before (host_log_model.js), keeping the line in view where
// it was. ↻ 更新 reads the tail again and drops what was prepended.
function LogDialog({ target, onClose }) {
  const read = (opts) => (target.runner ? harness.runnerLog(target.runner.id, opts) : harness.serverLog(opts));
  const st = useLoad(() => read({ lines: true }), [target]);
  const [view, setView] = useState(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const pre = useRef(null);
  const fromBottom = useRef(null);
  useEffect(() => { setView(st.data ? logView(st.data) : null); setErr(""); }, [st.data]);
  useEffect(() => {
    const el = pre.current;
    if (!el) return;
    el.scrollTop = fromBottom.current == null ? el.scrollHeight : el.scrollHeight - fromBottom.current;
    fromBottom.current = null;
  }, [view]);
  const older = async () => {
    if (!view || view.oldest || busy) return;
    const asked = view.start;
    setBusy(true);
    setErr("");
    try {
      const res = await read({ before: asked });
      if (pre.current) fromBottom.current = pre.current.scrollHeight - pre.current.scrollTop;
      setView((v) => withOlder(v, asked, res));
    } catch (e) {
      setErr(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  const o = olderState(view);
  const title = target.runner ? `Runner log (${String(target.runner.id || "").slice(0, 8)} ${target.runner.hostname || ""})` : "Server log";
  return html`<${Dialog} open size="lg" title=${title} onClose=${onClose}
      actions=${[html`<${Button} key="r" onClick=${st.reload}>↻ 更新<//>`, html`<${Button} key="c" onClick=${onClose}>閉じる<//>`]}>
    <${Loading} st=${st} />
    ${view ? html`<p class="manage-note">${view.header}</p>
      <div class="manage-row-inline">
        <${Button} size="sm" disabled=${!o.enabled || busy} onClick=${older}>${busy ? "読み込み中…" : o.label}<//>
        <span class="manage-note">${o.note}</span>
      </div>
      ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
      <pre ref=${pre} class="manage-pre manage-log">${view.text || "(empty)"}</pre>` : null}
  <//>`;
}

// MachineGauges is one machine reading (runnerRowModel's machine, or the
// snapshot's serverHost): load / cpu / mem / disk / tmp bars with their numbers,
// a crossed threshold in the warn colour, one upright bar per logical CPU (the
// same percents are in the detail lines), how old the reading is, then every
// detail line. Every number and judgement is the bridge's (cli.HostReading); null is
// "machine: unreported", never nothing.
function MachineGauges({ machine }) {
  if (!machine) return html`<p class="manage-note">machine: unreported</p>`;
  const detail = machine.detail || [];
  return html`<div class=${"manage-host-gauges" + (machine.stale ? " is-stale" : "")}>
      ${(machine.gauges || []).map((g) => html`<span key=${g.name} class=${"manage-host-gauge" + (g.warn ? " is-warn" : "") + (g.present ? "" : " is-absent")}>
        <span class="manage-host-gauge-name">${g.name}</span>
        <span class="manage-host-gauge-bar"><span class="manage-host-gauge-fill" style=${`width:${g.fill}%`}></span></span>
        <span class="manage-host-gauge-text">${g.text}</span>
      </span>`)}
    </div>
    ${machine.cores ? html`<div class=${"manage-host-cores" + (machine.stale ? " is-stale" : "")} role="img" aria-label="logical CPU ごとの使用率">
      ${machine.cores.map((p, i) => html`<span key=${i} class="manage-host-core" title=${`cpu${i} ${p}%`}><span class="manage-host-core-fill" style=${`height:${p}%`}></span></span>`)}
    </div>` : null}
    <dl class="manage-kv">${detail.map((l) => html`<dt key=${`t${l[0]}`}>${l[0]}</dt><dd key=${`d${l[0]}`}>${l[1]}</dd>`)}</dl>`;
}

// machineAccent is a card's edge for its reading: warn when stale or past a
// threshold.
const machineAccent = (machine) => (machine && (machine.stale || machine.warn) ? "warn" : undefined);

// MaintMenu is a machine's maintenance operations (runner maint / server
// maint; maintenance-operations spec §4.7): ⟳ Maintenance…, in the card's
// header beside Log and Kick, lists what the machine offers in a dialog (the
// header has no room for a list opening under the button; the operator asked
// for it back there, 2026-12-20). One that restarts asks once, listing the tasks that end, and
// is sent forced; one that does not restart is sent on the click. One
// operation goes straight to it. None: a runner machine asks the server what
// it offers (the snapshot can be stale); the server's maintenance.json that
// does not read is said and nothing is sent.
function MaintMenu({ machine, runners, tasks }) {
  const [open, setOpen] = useState(false);
  const c = maintChoices(machine, runners, tasks);
  const offer = (name, force) => (machine.server ? harness.serverMaintOffer(name, force)
    : harness.runnerMaintOffer(machine.runner.id, name, force));
  const run = async (op) => {
    setOpen(false);
    try {
      if (op.question && !await askConfirm({ title: "maintenance", danger: true, confirmLabel: `⟳ ${op.name}`, message: op.question })) return;
      const o = await offer(op.name, !!op.question);
      report(o.text.trimEnd(), o.ok ? undefined : "error");
    } catch (e) {
      report(errorText(e), "error");
    }
    invoke("refreshSnapshot").catch(() => {});
  };
  const click = async () => {
    if (c.ops.length === 1) return run(c.ops[0]);
    if (c.ops.length > 1) return setOpen(!open);
    if (machine.server && machine.server.error) return report(c.reason, "error");
    try {
      const o = await offer("", false);
      report(o.text.trimEnd(), o.ok ? undefined : "error");
    } catch (e) {
      report(errorText(e), "error");
    }
  };
  const who = machine.server ? "server" : (machine.runner.hostname || String(machine.runner.id || "").slice(0, 8));
  return html`<span class="manage-maint">
    <${Button} size="sm" needs=${machine.server ? "ServerMaint" : "RunnerMaint"} title="this machine's maintenance operations (runner maint / server maint)" onClick=${click}>⟳ Maintenance…<//>
    <${Dialog} open=${open} onClose=${() => setOpen(false)} title=${`maintenance — ${who}`} size="sm">
      <div class="manage-list">${c.ops.map((op) => html`<div key=${op.name} class="manage-row-inline">
        <${Button} size="sm" variant=${op.restarts ? "danger" : undefined}
          title=${op.restarts ? "restarts the machine's daemon: asks first, listing the tasks that end" : "does not restart: runs on the click"}
          onClick=${() => run(op)}>⟳ ${op.name}<//>
        <span class="manage-note">${op.restarts ? "restarts the daemon: asks first, listing the tasks that end" : "no restart: runs on the click"}</span>
      </div>`)}</div>
    <//>
  </span>`;
}

// MaintRecords is a machine's maintenance lines: what it offers and each
// operation's last record (ls maint= / last_<name>=).
function MaintRecords({ text, records }) {
  return html`<dt>maint</dt><dd>${text}</dd>
    ${records.length ? records.map((x) => html`<dt key=${`t${x.name}`}>last ${x.name}</dt><dd key=${`d${x.name}`}>${x.text}</dd>`)
      : html`<dt>last</dt><dd>none since the server started</dd>`}`;
}

// ServesChecks: whose tasks a runner takes, as a checklist. picked holds words
// `runner serves` takes.
function ServesChecks({ picked, onChange }) {
  const tasks = useStore(snapTasks);
  return html`<div class="manage-list" role="group" aria-label="誰のタスクを受けるか">
    ${servesChoices(tasks, picked).map((c) => html`<label key=${c.word} class="manage-choice">
      <input type="checkbox" checked=${c.on} onChange=${(e) => onChange(e.currentTarget.checked ? [...picked, c.word] : picked.filter((w) => w !== c.word && w !== c.label))} />
      <span>${c.label}</span></label>`)}
  </div>`;
}

// ServesDialog is `runner serves` for one enrolled key.
function ServesDialog({ keyHex, title, serves, onClose, onDone }) {
  const [picked, setPicked] = useState(serves);
  return html`<${FormDialog} title=${`${title}: 誰のタスクを受けるか`} onClose=${onClose} onDone=${onDone}
      errsOf=${() => (picked.length ? [] : ["1 つは選ぶ。誰のも受けない runner は ✕ Unenroll"])}
      send=${() => harness.runnerServes(keyHex, picked.join(","))}>
    <${ServesChecks} picked=${picked} onChange=${setPicked} />
    <p class="manage-note">次に置くタスクから効く。いま動いているものはそのまま。その runner で agent を動かす人は、その機械の中身を読める</p>
  <//>`;
}

function RunnerCard({ r, tasks, runners, onLog }) {
  const m = runnerRowModel(r);
  const [roots, setRoots] = useState(false);
  const [serves, setServes] = useState(false);
  const kick = async () => {
    if (!await askConfirm({ title: "runner を退出させる", danger: true, confirmLabel: "⏏ Kick",
      message: `Kick runner ${String(r.id).slice(0, 8)} (${m.host})?\nIt ends its tasks and exits; it comes back after its host restarts unless its key is unenrolled.` })) return;
    await runForceFlow((force) => harness.runnerKickOffer(r.id, force));
    invoke("refreshSnapshot").catch(() => {});
  };
  const drain = async () => {
    try {
      const res = await harness.runnerDrain(r.id, m.draining);
      report(res.text.trimEnd(), res.ok ? undefined : "error");
    } catch (e) { report(errorText(e), "error"); }
    invoke("refreshSnapshot").catch(() => {});
  };
  return html`<${Card} title=${m.host} accent=${machineAccent(m.machine)} badges=${[
      html`<${Badge} key="s" tone=${statusTone(m.status)}>${m.status}<//>`,
      html`<${Badge} key="l" tone=${m.full ? "warn" : "neutral"}>${m.load}<//>`,
      html`<${Badge} key="o">${m.os}<//>`,
      ((b) => html`<${Badge} key="b" tone=${b.tone} title=${b.title}>${b.text}<//>`)(buildBadge(r.revShort, r.revVsServer, r.revVsLabel, r.revVsDetail)),
      // A runner that refuses a route: a file transfer or port forward can fail
      // for that alone. The value is in the list below on every runner.
      ...(r.dataRoutes === "no-direct" || r.dataRoutes === "no-splice" ? [html`<${Badge} key="r" tone="info" title=${r.dataRoutesHelp}>file/forward: ${r.dataRoutes}<//>`] : []),
    ]} actions=${[
      html`<${MaintMenu} key="maint" machine=${{ runner: r }} runners=${runners} tasks=${tasks} />`,
      html`<${Button} key="roots" size="sm" title="this runner's roots, max tasks and file / forward routes (runner roots / runner max-tasks / runner file-and-forward-routes)" onClick=${() => setRoots(true)}>📁 Roots…<//>`,
      html`<${Button} key="serves" size="sm" needs="RunnerServes" title="whose tasks this runner takes (runner serves)" onClick=${() => setServes(true)}>👥 Serves…<//>`,
      html`<${Button} key="log" size="sm" needs="HostLog" title="read this runner's process log (runner log)" onClick=${() => onLog({ runner: r })}>📜 Log<//>`,
      html`<${Button} key="drain" size="sm" needs="RunnerDrain" title=${m.drainTitle} onClick=${drain}>${m.drainLabel}<//>`,
      html`<${Button} key="kick" size="sm" variant="danger" needs="RunnerKick" title="make this runner leave (runner kick)" onClick=${kick}>⏏ Kick<//>`,
    ]}>
    <${MachineGauges} machine=${m.machine} />
    <div class="manage-chips-static">${m.agents.map((a) => html`<${Badge} key=${a} tone="info">${a}<//>`)}</div>
    ${m.agentsFileError ? html`<p class="manage-warn">agents file: not reread — ${m.agentsFileError}</p>` : null}
    <div class="manage-mono">${m.roots.map((x) => html`<div key=${x}>${x}</div>`)}</div>
    ${m.rootsFileError ? html`<p class="manage-warn">roots file: not reread — ${m.rootsFileError}</p>` : null}
    ${roots ? html`<${RootsDialog} r=${r} tasks=${tasks} onClose=${() => setRoots(false)} />` : null}
    ${serves ? html`<${ServesDialog} keyHex=${r.key} title=${m.host} serves=${r.servesWords || []} onClose=${() => setServes(false)}
        onDone=${() => invoke("refreshSnapshot").catch(() => {})} />` : null}
    <dl class="manage-kv">
      <dt>id</dt><dd><code>${m.id}…</code></dd>
      <dt>build</dt><dd><code>${m.revDetail}</code></dd>
      <dt>build order</dt><dd>${r.revOrder || "-"}</dd>
      <dt>vs server</dt><dd>${r.revVsDetail || "-"}</dd>
      <dt>key</dt><dd>${m.key}</dd>
      <${MaintRecords} text=${m.maint} records=${m.lastMaint} />
      <dt>remote edit</dt><dd>${r.remoteEdit || "-"}</dd>
      <dt>file / forward routes</dt><dd>${r.dataRoutes || "-"} <span class="manage-note">${r.dataRoutesHelp || ""}</span></dd>
      <dt>routes</dt><dd>${(r.routeLines || []).map((l) => html`<div key=${l}>${l}</div>`)}
        <span class="manage-note">この画面からは direct を試せない (ブラウザは udp を使えない)。harness-cli runner reach か TUI の r で試す</span></dd>
      <dt>binding</dt><dd>${m.binding}</dd>
      <dt>serves</dt><dd>${r.serves || "-"}</dd>
      <dt>link</dt><dd>${m.link}${m.target ? `  target=${m.target}` : ""}${m.relay ? `  relay=${m.relay}` : ""}</dd>
      <dt>cid</dt><dd><code>${m.cid}</code></dd>
    </dl>
    ${runnerTasks(tasks, r.id).map((t) => html`<button key=${t.id} type="button" class="manage-link" onClick=${() => invoke("navigate", "task", t.id)}>
      <${Badge} tone=${t.status}>${t.status}<//> <code>${t.id.slice(0, 8)}…</code> ${t.agent} ${repoLabel(t.repoPath)} →
    </button>`)}
  <//>`;
}

function KeyCard({ k, onChanged }) {
  const m = runnerKeyRowModel(k);
  const [said, setSaid] = useState("");
  const [serves, setServes] = useState(false);
  const unenroll = async () => {
    if (!await askConfirm({ title: "鍵の登録を外す", danger: true, confirmLabel: "✕ Unenroll",
      message: `Unenroll key ${m.prefix}${m.hasLabel ? ` (${m.label})` : ""}?\nA runner holding it can no longer register; the dial records on it are removed.` })) return;
    await runForceFlow((force) => harness.runnerUnenrollOffer(m.key, force));
    invoke("refreshSnapshot").catch(() => {});
    onChanged();
  };
  const copy = async () => { setSaid((await writeText(m.key)) ? "✓ copied" : "copy failed"); setTimeout(() => setSaid(""), 1200); };
  return html`<${Card} title=${m.hasLabel ? m.label : m.prefix} badges=${[
      ...(m.hasLabel ? [html`<code key="p" title=${m.key}>${m.prefix}</code>`] : [html`<span key="u" class="manage-note">(unlabeled)</span>`]),
      html`<${Badge} key="b" tone=${m.unbound ? "muted" : "info"}>${m.unbound ? "unbound" : `bound (${m.bound.length})`}<//>`,
      html`<${Badge} key="r" tone=${m.active ? "ok" : "muted"}>${m.active ? `● ${m.runners.length} ${m.runners.length === 1 ? "runner" : "runners"}` : "0 runners"}<//>`,
    ]} actions=${[
      ...(m.key ? [html`<${Button} key="c" size="sm" onClick=${copy}>${said || "⧉ Copy key"}<//>`] : []),
      html`<${Button} key="s" size="sm" needs="RunnerServes" title="whose tasks the runners on this key take (runner serves)" onClick=${() => setServes(true)}>👥 Serves…<//>`,
      html`<${Button} key="u" size="sm" variant="danger" needs="RunnerUnenroll" onClick=${unenroll}>✕ Unenroll<//>`,
    ]}>
    <p class="manage-note">Serves: ${m.serves.join(", ") || "nobody"}</p>
    ${serves ? html`<${ServesDialog} keyHex=${m.key} title=${m.hasLabel ? m.label : m.prefix} serves=${m.serves} onClose=${() => setServes(false)}
        onDone=${() => { invoke("refreshSnapshot").catch(() => {}); onChanged(); }} />` : null}
    ${m.runners.length ? html`<p class="manage-note">Runners: ${m.runners.join(", ")}</p>` : null}
    ${m.bound.length ? html`<p class="manage-note">Bound tasks: ${m.bound.map((b) => html`<code key=${b.id} title=${b.id}>${b.short} </code>`)}</p>` : null}
    <p class="manage-note">Enrolled by ${m.enrolledBy}${m.enrolledAt ? ` · ${m.enrolledAt}` : ""}</p>
  <//>`;
}

function DialCard({ d, keys, onChanged }) {
  const m = runnerDialRowModel(d, keys);
  const remove = async () => {
    if (!await askConfirm({ title: "dial record を削除", danger: true, confirmLabel: "✕ Remove",
      message: `Remove dial record ${m.id}?\nThe server stops dialing ${m.candidates.join(", ")}.` })) return;
    try { report((await harness.runnerDialRemove(m.id)).text.trimEnd()); } catch (e) { report(errorText(e), "error"); }
    onChanged();
  };
  const tone = m.stateKind === "ok" ? "ok" : m.stateKind === "warn" ? "warn" : "muted";
  return html`<${Card} title=${m.label || m.id} badges=${[html`<${Badge} key="s" tone=${tone}>● ${m.state}<//>`, ...(m.label ? [html`<code key="i">${m.id}</code>`] : [])]}
      actions=${[html`<${Button} key="r" size="sm" variant="danger" needs="RunnerDialRemove" onClick=${remove}>✕ Remove<//>`]}>
    <p class="manage-note">Key: <code title=${m.keyPrefix}>${m.keyDisplay}</code></p>
    ${m.viaRecord ? html`<p class="manage-note">Via record: <code>${m.viaRecord}</code></p>` : null}
    ${m.candidates.length ? html`<p class="manage-note">Candidates: ${m.candidates.map((c) => html`<code key=${c}>${c} </code>`)}</p>` : null}
    ${m.lastError ? html`<p class="manage-warn">${m.lastError}</p>` : null}
  <//>`;
}

// FormDialog: one runner-keys form; errsOf before sending, send() answers
// {ok, text}. A refusal keeps the form and what was typed.
function FormDialog({ title, onClose, errsOf, send, onDone, children }) {
  const [err, setErr] = useState("");
  const go = async () => {
    const errs = errsOf();
    if (errs.length) { setErr(errs.join(" / ")); return; }
    try {
      const r = await send();
      report(r.text.trimEnd(), r.ok ? "info" : "error");
      if (r.ok) { onDone(); onClose(); return; }
      setErr(r.text);
    } catch (e) { setErr(errorText(e)); }
  };
  return html`<${Dialog} open form size="md" title=${title} onClose=${onClose}
      actions=${[html`<${Button} key="c" onClick=${onClose}>キャンセル<//>`, html`<${Button} key="g" variant="primary" onClick=${go}>実行<//>`]}>
    ${children}
    ${err ? html`<p class="manage-warn" role="alert">${err}</p>` : null}
  <//>`;
}

function EnrollForm({ onClose, onDone }) {
  const [pub, setPub] = useState("");
  const [label, setLabel] = useState("");
  const [ids, setIds] = useState([]);
  const [serves, setServes] = useState(["operator"]);
  const users = useStore(snapTasks).some((t) => t.isUser);
  return html`<${FormDialog} title="runner enroll" onClose=${onClose} onDone=${onDone}
      errsOf=${() => [...enrollFormErrors({ pubkey: pub }), ...(serves.length ? [] : ["誰のタスクを受けるか"])]}
      send=${() => harness.runnerEnroll(pub.trim(), label, ids.length ? ids.join(",") : null, users ? serves.join(",") : "")}>
    <${Field} label="public key" hint="64 hex: agent-runner --print-pubkey on the runner host">
      <input type="text" value=${pub} autocomplete="off" spellcheck="false" onInput=${(e) => setPub(e.currentTarget.value)} /><//>
    <${Field} label="label (optional)"><input type="text" value=${label} onInput=${(e) => setLabel(e.currentTarget.value)} /><//>
    <p class="manage-note">${ids.length ? `bound to ${ids.length} task(s): the runner takes only them` : "none checked = unbound: the runner takes any task"}</p>
    <details class="manage-fold"><summary>bind (${ids.length})</summary><${TaskChecklist} ids=${ids} onChange=${setIds} /></details>
    ${users ? html`<p class="manage-label">誰のタスクを受けるか</p><${ServesChecks} picked=${serves} onChange=${setServes} />` : null}
  <//>`;
}

function DialForm({ keys, dials, onClose, onDone }) {
  const [cands, setCands] = useState("");
  const [key, setKey] = useState(keys.length ? keys[0].key : "");
  const [label, setLabel] = useState("");
  const [relay, setRelay] = useState("");
  const relays = relayChoices(dials);
  return html`<${FormDialog} title="runner dial add" onClose=${onClose} onDone=${onDone}
      errsOf=${() => dialFormErrors({ candidates: cands, keyPrefix: keys.length ? key : "" })}
      send=${() => harness.runnerDialAdd(cands, key, label, relay)}>
    <${Field} label="candidates" hint="ws:host:port-*[,…] (transport:host:port-id), tried in order; ws:// and wss:// URLs too">
      <input type="text" value=${cands} autocomplete="off" spellcheck="false" onInput=${(e) => setCands(e.currentTarget.value)} /><//>
    <${Field} label="key">
      ${keys.length ? html`<select value=${key} onChange=${(e) => setKey(e.currentTarget.value)}>
        ${keys.map((k) => html`<option key=${k.key} value=${k.key}>${k.prefix}${k.label ? ` (${k.label})` : ""}</option>`)}</select>`
        : html`<p class="manage-warn">no enrolled key — ＋ Enroll one first</p>`}
    <//>
    <${Field} label="label (optional)"><input type="text" value=${label} onInput=${(e) => setLabel(e.currentTarget.value)} /><//>
    <${Field} label="relay" hint="reach the runner through the runner of one of these records (it stays registered across restarts); candidates must then be literal host:port-* addresses">
      <select value=${relay} onChange=${(e) => setRelay(e.currentTarget.value)}>
        <option value="">direct (the server dials it)</option>
        ${relays.map((c) => html`<option key=${c.value} value=${c.value}>through the runner of ${c.label}</option>`)}
      </select><//>
  <//>`;
}

function DialOnceForm({ runners, onClose, onDone }) {
  const [cid, setCid] = useState("");
  const [via, setVia] = useState("");
  return html`<${FormDialog} title="server dial-runner" onClose=${onClose} onDone=${onDone}
      errsOf=${() => (cid.trim() ? [] : ["the runner's address"])}
      send=${() => harness.serverDialRunner(cid.trim(), via || undefined)}>
    <${Field} label="runner" hint="the listening runner's address, e.g. udp:host:7001 (not registered yet, so typed)">
      <input type="text" value=${cid} autocomplete="off" spellcheck="false" onInput=${(e) => setCid(e.currentTarget.value)} /><//>
    <${Field} label="route">
      <select value=${via} onChange=${(e) => setVia(e.currentTarget.value)}>
        <option value="">direct (the server dials it)</option>
        ${runners.map((r) => html`<option key=${r.id} value=${r.id}>via ${runnerRowModel(r).host} (${String(r.id).slice(0, 8)})</option>`)}
      </select><//>
  <//>`;
}

export function RunnersView() {
  const runners = runnersInOrder(useStore(snapRunners));
  const empty = useStore((s) => runnersEmptyText(s.snap));
  const limited = useStore((s) => runnersLimitedText(s.snap));
  const tasks = useStore(snapTasks);
  const serverHost = useStore((s) => (s.snap && s.snap.serverHost) || null);
  const serverMaint = useStore((s) => (s.snap && s.snap.serverMaint) || null);
  const serverRevDetail = useStore((s) => (s.snap && s.snap.serverRevDetail) || "");
  const serverRevShort = useStore((s) => (s.snap && s.snap.serverRevShort) || "");
  const serverRevOrder = useStore((s) => (s.snap && s.snap.serverRevOrder) || "");
  const builds = buildGroupLines(useStore((s) => (s.snap && s.snap.buildGroups) || null));
  const serverBuild = buildBadge(serverRevShort, builds.some((g) => g.tone === "ok") ? "same" : "unknown");
  const page = useStore((s) => (s.snap && s.snap.pageBuild) || null);
  const pageBadge = page && buildBadge(page.revShort, page.revVsServer, page.revVsLabel, page.revVsDetail);
  const keys = useLoad(() => harness.runnerKeyViews(), []);
  const dials = useLoad(() => harness.runnerDialViews(), []);
  const [log, setLog] = useState(null);
  const [form, setForm] = useState("");
  const reload = () => { keys.reload(); dials.reload(); };
  const keyViews = (keys.data && keys.data.views) || [];
  const dialViews = (dials.data && dials.data.views) || [];
  return html`<div class="manage-screen">
    <div class="manage-listhead">
      <span class="manage-label">接続中 (${runners.length})</span>
      <span class="manage-actions"><${Button} needs="HostLog" title="read the server's process log (needs host_log)" onClick=${() => setLog({ runner: null })}>📜 Server log<//></span>
    </div>
    ${limited ? html`<p class="manage-note">${limited}</p>` : null}
    ${page ? html`<div title=${`${page.revDetail}\n${page.revOrder}\n${pageBadge.title}`}>
      <${Badge} tone=${pageBadge.tone}>${pageBadge.text}<//> <span class="manage-note">WebUI (このページが読み込んだ wasm)</span>
    </div>` : null}
    ${builds.length ? html`<div class="manage-builds" title="the builds the machines run, each against the server: older or newer by its commit count, or differing with no known order">
      ${builds.map((g) => html`<div key=${g.rev}><${Badge} tone=${g.tone}>${g.rev}<//>${g.note ? html` <strong>${g.note}</strong>` : null} <span class="manage-note">${g.members}</span></div>`)}
    </div>` : null}
    ${serverHost || serverMaint ? html`<div class="manage-cards"><${Card} title="server" accent=${machineAccent(serverHost)}
        badges=${[html`<span key="w" class="manage-note">the machine the harness server runs on</span>`,
          html`<${Badge} key="b" tone=${serverBuild.tone} title=${serverBuild.title}>${serverBuild.text}<//>`]}
        actions=${serverMaint ? [html`<${MaintMenu} key="maint" machine=${{ server: serverMaint }} runners=${runners} tasks=${tasks} />`] : []}>
      <${MachineGauges} machine=${serverHost} />
      <dl class="manage-kv">
        <dt>build</dt><dd><code>${serverRevDetail}</code></dd>
        <dt>build order</dt><dd>${serverRevOrder || "-"}</dd>
        ${serverMaint ? html`<${MaintRecords} text=${serverMaint.text} records=${serverMaint.records || []} />` : null}
      </dl>
    <//></div>` : null}
    ${runners.length ? null : html`<p class="manage-note">${empty}</p>`}
    <div class="manage-cards">${runners.map((r) => html`<${RunnerCard} key=${r.id || r.cid} r=${r} tasks=${tasks} runners=${runners} onLog=${setLog} />`)}</div>

    <div class="manage-listhead">
      <span class="manage-label">登録鍵 (${keyViews.length})</span>
      <span class="manage-actions">
        <${Button} variant="primary" needs="RunnerEnroll" onClick=${() => setForm("enroll")}>＋ Enroll<//>
        <${Button} onClick=${reload}>↻ 更新<//>
      </span>
    </div>
    <${Loading} st=${keys} />
    ${keys.data && !keyViews.length ? html`<p class="manage-note">No enrolled keys — ＋ Enroll adds a runner's public key.</p>` : null}
    <div class="manage-cards">${keyViews.map((k) => html`<${KeyCard} key=${k.key || k.prefix} k=${k} onChanged=${reload} />`)}</div>

    <div class="manage-listhead">
      <span class="manage-label">dial (${dialViews.length})</span>
      <span class="manage-actions">
        <${Button} variant="primary" needs="RunnerDialAdd" onClick=${() => setForm("dial")}>＋ Dial record<//>
        <${Button} needs="DialRunner" onClick=${() => setForm("once")}>⇄ Dial once<//>
      </span>
    </div>
    <${Loading} st=${dials} />
    ${dials.data && !dialViews.length ? html`<p class="manage-note">No dial records — ＋ Dial record makes the server dial a listening runner.</p>` : null}
    <div class="manage-cards">${dialViews.map((d) => html`<${DialCard} key=${d.id} d=${d} keys=${keyViews} onChanged=${reload} />`)}</div>

    ${log ? html`<${LogDialog} target=${log} onClose=${() => setLog(null)} />` : null}
    ${form === "enroll" ? html`<${EnrollForm} onClose=${() => setForm("")} onDone=${() => { reload(); invoke("refreshSnapshot").catch(() => {}); }} />` : null}
    ${form === "dial" ? html`<${DialForm} keys=${keyViews} dials=${dialViews} onClose=${() => setForm("")} onDone=${reload} />` : null}
    ${form === "once" ? html`<${DialOnceForm} runners=${runners} onClose=${() => setForm("")} onDone=${reload} />` : null}
  </div>`;
}
