// The frame every view is drawn in (architecture spec §4.10): header,
// connection pill and banner, the ⋯ menu, the two navs, the view host, and the
// one dialog host / notice host / keep-awake video.
//
// What views exist, in which order, under which names, is kernel/views.js —
// nothing here names a view. A unit fills a view with registerView(); a
// declared view nobody registered draws as 「準備中」.
import { useEffect, useState } from "preact/hooks";
import { render } from "preact";
import { html } from "../kit/html.js";
import { Button, useRefusal } from "../kit/button.js";
import { Dialog, DialogHost, askConfirm } from "../kit/dialog.js";
import { Row } from "../kit/row.js";
import { Card } from "../kit/card.js";
import { NoticeHost } from "../kit/notice_host.js";
import { pushNotice } from "../kit/notice.js";
import { VIEWS, NAV_NARROW, NAV_WIDE, HUB, NARROW_QUERY, TERMINAL_CHIP, CAPS_REQUEST_BADGE } from "./views.js";
import { navBadge, hubCountText } from "./caps_requests.js";
import { defineSlice } from "./store.js";
import { useStore, useSlice } from "./use_store.js";
import { VIDEO_STYLE, VIDEO_SOURCES } from "./keepawake.js";
import { appHost } from "./app_host.js";
import { getLayers, subscribeLayers } from "./layers.js";
import { principalText, userNameOf } from "./connection.js";
import { LoginView, LoginDialog, loginNeeded, loginReplacesError } from "./login.js";
import {
  route, navigate, mobileMode, lowBandwidthOn, keepAwakeState, keepAwake,
  toggleMobile, toggleLowBandwidth, loginState, loginProviders,
} from "./runtime.js";

// ---- view registry --------------------------------------------------------

const components = new Map();
const registered = defineSlice("kernel", "registeredViews", {});

// registerView(unit, id, Component): Component({param}) fills view id. The
// unit must be the view's declared owner; an undeclared id or a second
// registration throws.
export function registerView(unit, id, Component) {
  const v = VIEWS[id];
  if (!v) throw new Error(`shell: view ${id} is not declared in kernel/views.js`);
  if (v.owner !== unit) throw new Error(`shell: view ${id} belongs to ${v.owner}, not ${unit}`);
  if (components.has(id)) throw new Error(`shell: view ${id} is already registered`);
  components.set(id, Component);
  registered.set({ ...registered.get(), [id]: true });
}

// ---- small hooks ----------------------------------------------------------

function useMedia(query) {
  const mq = globalThis.matchMedia ? matchMedia(query) : null;
  const [match, setMatch] = useState(mq ? mq.matches : false);
  useEffect(() => {
    if (!mq) return undefined;
    const on = () => setMatch(mq.matches);
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, [query]);
  return match;
}

// ---- connection ------------------------------------------------------------

const PHASE_LABEL = {
  connecting: "接続中…",
  connected: "connected",
  reconnecting: "再接続中",
  closed: "切断",
};

function ConnPill() {
  const conn = useStore((s) => s.conn);
  const noLogin = loginReplacesError(conn, useSlice(loginState), useSlice(loginProviders));
  const label = conn.bridge === "loading" ? "wasm 読込中"
    : conn.bridge === "failed" ? "wasm 失敗"
    : noLogin ? "未ログイン"
    : PHASE_LABEL[conn.phase] || conn.phase;
  const tone = conn.bridge === "failed" || conn.phase === "closed" && !noLogin ? "danger"
    : conn.phase === "connected" ? "ok" : "warn";
  // On a credential the pill says so for as long as it is up: the page then
  // shows and does only what that credential may.
  const cred = conn.principal.kind === "credential";
  const user = useStore((s) => userNameOf(s.conn.principal, s.snap && s.snap.tasks));
  const mine = useSlice(loginState).stored;
  const [dialog, setDialog] = useState(false);
  const pill = html`<span class=${`shell-pill kit-tone-${tone}`} data-phase=${conn.phase} data-bridge=${conn.bridge}
    title=${cred ? `${user ? `user ${user}` : principalText(conn.principal)} として接続(見えるもの・できることはその caps と scope まで)` : undefined}
    role="status">${cred && conn.phase === "connected" ? (user ? `👤 ${user}` : `🔑 ${conn.principal.taskId.slice(0, 8)}`) : label}</span>`;
  if (!mine) return pill;
  return html`<button type="button" class="shell-pill-btn" title="ログインの情報・ログアウト" onClick=${() => setDialog(true)}>${pill}</button>
    <${LoginDialog} open=${dialog} user=${user} up=${conn.phase === "connected"} onClose=${() => setDialog(false)} />`;
}

// The banner shows only while reconnecting or disconnected: the pill already
// says "connected" (IA N6 — the old page showed it twice).
function ConnBanner() {
  const conn = useStore((s) => s.conn);
  const noLogin = loginReplacesError(conn, useSlice(loginState), useSlice(loginProviders));
  if (noLogin) return null;
  if (conn.bridge === "failed") {
    return html`<div class="shell-banner kit-tone-danger" role="alert">wasm を起動できません: ${conn.error}</div>`;
  }
  if (conn.phase === "reconnecting") {
    const secs = conn.nextRetryMs ? Math.round(conn.nextRetryMs / 1000) : "?";
    return html`<div class="shell-banner kit-tone-warn" role="status">再接続中(試行 ${conn.attempt}、次は ${secs} 秒後)</div>`;
  }
  // The first connect failed: a bad address, or the 30s budget (still retried).
  if (conn.phase === "connecting" && conn.error) {
    return html`<div class="shell-banner kit-tone-danger" role="alert">接続できません: ${conn.error}</div>`;
  }
  if (conn.phase === "closed") {
    return html`<div class="shell-banner kit-tone-danger" role="alert">${conn.error ? `切断: ${conn.error}` : "切断"}</div>`;
  }
  return null;
}

// ---- the ⋯ menu (IA N7) ----------------------------------------------------

function Markers() {
  const mobile = useSlice(mobileMode);
  const lowbw = useSlice(lowBandwidthOn);
  const ka = useSlice(keepAwakeState);
  const marks = [mobile && "📱", lowbw && "🐢", ka.want && "☕"].filter(Boolean);
  if (!marks.length) return null;
  return html`<span class="shell-markers" title="有効な設定">${marks.join(" ")}</span>`;
}

function Menu({ open, onClose }) {
  const mobile = useSlice(mobileMode);
  const lowbw = useSlice(lowBandwidthOn);
  const ka = useSlice(keepAwakeState);
  const app = appHost();
  const kaLabel = !ka.want ? "画面の自動消灯を抑止" : ka.engaged ? "消灯を抑止中" : "抑止を待機中(タップで再試行)";
  const toggleKeepAwake = async () => {
    const ok = await keepAwake.toggle();
    if (!ok) pushNotice({ level: "warn", title: "消灯抑止を有効化できませんでした", text: "端末の自動再生制限の可能性。もう一度タップしてください。" });
  };
  const reload = async () => {
    if (await askConfirm({ title: "再読み込み", message: "ページを再読み込みしますか?(端末セッションの表示はリセットされます)", confirmLabel: "再読み込み" })) {
      // Settling the confirm closes its dialog, and kit/dialog_stack.js closed()
      // then steps history back — an asynchronous traversal. A location.reload()
      // issued in the same task is superseded by it: the page navigated (a
      // popstate) and never reloaded. Reload once the traversal has landed; the
      // timer covers a dialog whose entry was already gone (no popstate comes).
      await new Promise((resolve) => {
        const done = () => { removeEventListener("popstate", done); resolve(); };
        addEventListener("popstate", done);
        setTimeout(done, 500);
      });
      location.reload();
    }
  };
  return html`<${Dialog} open=${open} size="sm" title="設定" onClose=${onClose}>
    <div class="shell-menu">
      <${Button} pressed=${mobile} onClick=${toggleMobile}>📱 モバイルモード(一覧の自動更新を 60 秒に)<//>
      <${Button} pressed=${lowbw} onClick=${toggleLowBandwidth}>🐢 低帯域モード(attach で scrollback を取らない)<//>
      <${Button} pressed=${ka.want} onClick=${toggleKeepAwake}>☕ ${kaLabel}<//>
      <${Button} onClick=${reload}>↻ 再読み込み<//>
      ${app ? html`<${Button} onClick=${() => { onClose(); app.openSettings(); }}>📲 アプリの設定(URL・常駐)<//>` : null}
    </div>
  <//>`;
}

// ---- views -----------------------------------------------------------------

function Pending({ id }) {
  const v = VIEWS[id];
  return html`<${Card} title=${`${v.icon} ${v.title}`} badges=${[]}>
    <p class="shell-pending">準備中(担当: ${v.owner})</p>
  <//>`;
}

// The attached task's id, from the session unit's slice (TERMINAL_CHIP), or "".
function attachedId(s) {
  const a = s.slices[TERMINAL_CHIP.slice];
  return a && a.taskId ? String(a.taskId) : "";
}

function HubCount({ id }) {
  const text = useStore((s) => {
    if (id === TERMINAL_CHIP.view) {
      const a = attachedId(s);
      return a ? `⌨ ${a.slice(0, 8)}` : "attach なし";
    }
    if (id === CAPS_REQUEST_BADGE.view) return hubCountText(s.capsReq);
    const snap = s.snap;
    if (!snap) return "";
    if (id === "runners") return snap.runnersWithheld ? "runner_view なし" : `${(snap.runners || []).length} 接続${snap.runnersLimited ? " (一部だけ表示)" : ""}`;
    if (id === "conns") return `forward ${(snap.forwards || []).length} · exec ${(snap.execs || []).length}`;
    return "";
  });
  return text ? html`<span class="shell-hub-count">${text}</span>` : null;
}

function HubRow({ id }) {
  const v = VIEWS[id];
  if (useRefusal(v.needs)) return null;
  return html`<${Row} title=${`${v.icon} ${v.title}`} meta=${[html`<${HubCount} id=${id} />`]} onOpen=${() => navigate(id)} />`;
}

// The hub: a table of contents with counts the poll already has, no RPC of its
// own (IA §6.1).
function Hub() {
  return html`<div class="shell-hub">
    ${HUB.map((g) => html`<section key=${g.title} class="shell-hub-group">
      <h2 class="shell-hub-title">${g.title}</h2>
      ${g.items.map((id) => html`<${HubRow} key=${id} id=${id} />`)}
    </section>`)}
  </div>`;
}
components.set("hub", Hub);

function ViewHost() {
  const r = useSlice(route);
  useSlice(registered); // re-render when a unit registers
  const bridge = useStore((s) => s.conn.bridge);
  const C = components.get(r.view);
  if (!C) return html`<${Pending} id=${r.view} />`;
  if (bridge === "loading" && r.view !== "hub") return html`<p class="shell-pending">読み込み中…</p>`;
  return html`<${C} key=${`${r.view}/${r.param}`} param=${r.param} />`;
}

// ---- navs --------------------------------------------------------------------

// NavItem: the pending caps-request count rides on the view that lists them
// (and on the narrow nav's hub, which leads there): kernel/caps_requests.js.
function NavItem({ id, current, narrow }) {
  const v = VIEWS[id];
  const refusal = useRefusal(v.needs);
  const active = current === id || VIEWS[current]?.back === id;
  const badge = useStore((s) => navBadge(id, s.capsReq, narrow));
  const label = badge ? `${v.title}(承認待ちの caps request ${badge})` : undefined;
  if (refusal) return null;
  return html`<button type="button" class=${`shell-nav-item${active ? " shell-nav-active" : ""}`}
    aria-current=${active ? "page" : undefined} aria-label=${label} title=${label} onClick=${() => navigate(id)}>
    <span class="shell-nav-icon" aria-hidden="true">${v.icon}</span>
    <span class="shell-nav-label">${v.title}</span>
    ${badge ? html`<span class="shell-nav-badge" aria-hidden="true">${badge}</span>` : null}
  </button>`;
}

function NarrowNav({ current }) {
  return html`<nav class="shell-nav-narrow" aria-label="画面">
    ${NAV_NARROW.map((id) => html`<${NavItem} key=${id} id=${id} current=${current} narrow />`)}
  </nav>`;
}

function WideNav({ current }) {
  return html`<nav class="shell-nav-wide" aria-label="画面">
    ${NAV_WIDE.map((g, i) => html`<div key=${i} class="shell-nav-group">
      ${g.title ? html`<div class="shell-nav-group-title">${g.title}</div>` : null}
      ${g.items.map((id) => html`<${NavItem} key=${id} id=${id} current=${current} />`)}
    </div>`)}
  </nav>`;
}

// ---- the frame ---------------------------------------------------------------

// The units' layers (kernel/layers.js, A24): always mounted, whatever the
// route, in LAYER_UNITS order, before the DialogHost — so an askConfirm a
// unit's dialog raises opens over it (the top layer stacks by open order).
function Layers() {
  const [list, setList] = useState(getLayers());
  useEffect(() => subscribeLayers(() => setList(getLayers())), []);
  return list.map(({ unit, Component }) => html`<div key=${unit} class="shell-layer" data-unit=${unit}><${Component} /></div>`);
}

// The terminal chip (IA N1): its slot is always in the header at a fixed
// width, so the chip appearing or going away moves nothing else (IA §12-15).
function TerminalChip() {
  const id = useStore(attachedId);
  return html`<span class="shell-chip-slot">
    ${id ? html`<${Button} variant="ghost" size="sm" class="shell-chip" title=${`端末: ${id}`}
        onClick=${() => navigate(TERMINAL_CHIP.view)}>⌨ ${id.slice(0, 8)}<//>` : null}
  </span>`;
}

function KeepAwakeVideo() {
  // preload="none": nothing is fetched until the toggle plays it.
  return html`<video class="shell-keepawake" ref=${(el) => keepAwake.attachVideo(el)} playsinline loop
      preload="none" aria-hidden="true" style=${VIDEO_STYLE}>
    ${VIDEO_SOURCES.map((s) => html`<source key=${s.type} src=${s.src} type=${s.type} />`)}
  </video>`;
}

function Shell() {
  const narrow = useMedia(NARROW_QUERY);
  const r = useSlice(route);
  const [menu, setMenu] = useState(false);
  const v = VIEWS[r.view];
  const conn = useStore((s) => s.conn);
  const closed = conn.phase === "closed";
  const wantLogin = loginNeeded(conn, useSlice(loginState));
  return html`<div class=${`shell${narrow ? " shell-narrow" : " shell-wide"}`}>
    <header class="shell-header">
      ${v.back ? html`<${Button} variant="ghost" size="sm" title="戻る" onClick=${() => navigate(v.back, v.back === "task" ? r.param : "")}>←<//>` : null}
      <h1 class="shell-title">${v.title}</h1>
      <${Markers} />
      <${TerminalChip} />
      <${ConnPill} />
      <${Button} variant="ghost" size="sm" title="コマンド" onClick=${() => navigate("command")}>›_<//>
      <${Button} variant="ghost" size="sm" title="設定" onClick=${() => setMenu(true)}>⋯<//>
    </header>
    <${ConnBanner} />
    <div class="shell-body">
      ${narrow ? null : html`<${WideNav} current=${r.view} />`}
      <main class="shell-main" data-view=${r.view}>${wantLogin ? html`<${LoginView} closed=${closed}><${ViewHost} /><//>` : html`<${ViewHost} />`}</main>
    </div>
    ${narrow ? html`<${NarrowNav} current=${r.view} />` : null}
    <${Menu} open=${menu} onClose=${() => setMenu(false)} />
    <${Layers} />
    <${DialogHost} />
    <${NoticeHost} />
    <${KeepAwakeVideo} />
  </div>`;
}

export function mountShell(root) {
  render(html`<${Shell} />`, root);
}
