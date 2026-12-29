// The view declaration: every screen's id, name and owner, the two navs, the
// management hub's contents, the default view and the task list's default
// order. A change to the information architecture is a change to this file
// alone — shell.js, the router and the hub read everything from here.
//
// Source: the IA spec (docs/superpowers/specs/2026-12-09-webui-next-ia-design.md,
// version 89f25105). What follows its DECIDED rows (operator, 2026-12-09):
//   N1 / U3 = B   the narrow nav and the terminal chip;
//   N4 / D-7      no overview screen (its content goes to the other screens);
//   N6            connection state in the header pill only (shell.js);
//   U1 = A        the default order "state".
// What follows its PROPOSED rows, kept as they were until the operator
// decides: N2 (the hub's contents), N5 / §9 W1 (the wide nav), N7 (the ⋯
// menu), N8 (command also from the header ›_).
//
// needs is the request a screen is drawn from: a caller sure to be refused it
// is not offered the screen in the navs and the hub (kit/refused.js).
//
// Overlays (preview, grid, file preview) and dialogs are not views: they are
// opened through intents (kernel/intents.js) and draw over the current view.

export const VIEWS = {
  tasks:       { title: "タスク",      icon: "☰",  owner: "tasks" },
  task:        { title: "詳細",        icon: "☰",  owner: "tasks",   param: "taskId", back: "tasks" },
  records:     { title: "記録",        icon: "▤",  owner: "session", param: "taskId", back: "task" },
  command:     { title: "コマンド",    icon: "›_", owner: "tasks" },
  terminal:    { title: "端末",        icon: "⌨",  owner: "session" },
  notify:      { title: "通知",        icon: "🔔", owner: "session" },
  compose:     { title: "新規作成",    icon: "＋", owner: "manage" },
  hub:         { title: "その他",      icon: "⋯",  owner: "kernel" },
  schedules:   { title: "Schedules",   icon: "⏱",  owner: "manage" },
  issues:      { title: "Issues",      icon: "⚑",  owner: "manage", needs: "IssueList" },
  // Reached from the Issues screen's 📈 統計 (issue-tracker spec, Amendment 10);
  // in no nav of its own, so the nav keeps Issues lit (back).
  issuestats:  { title: "Issue 統計",  icon: "📈", owner: "manage", back: "issues" },
  workspaces:  { title: "Workspaces",  icon: "🗂", owner: "manage", needs: "WorkspaceList" },
  credentials: { title: "Credentials", icon: "🔑", owner: "manage" },
  users:       { title: "Users",       icon: "👥", owner: "manage" },
  oidc:        { title: "ログイン(IdP)", icon: "🪪", owner: "manage", needs: "OidcShow" },
  actions:     { title: "Actions",     icon: "⚙",  owner: "manage", needs: "ActionList" },
  runners:     { title: "Runners",     icon: "🖥",  owner: "manage" },
  perms:       { title: "権限",        icon: "🛡",  owner: "manage" },
  files:       { title: "ファイル",    icon: "📁", owner: "data" },
  git:         { title: "Git",         icon: "⎇",  owner: "data" },
  conns:       { title: "接続",        icon: "🔌", owner: "data" },
  // Which machine runs which runner and task, and how each reaches the server;
  // 接続 is the logical connections.
  machines:    { title: "機械",        icon: "🗺",  owner: "data" },
  board:       { title: "Board",       icon: "💬", owner: "data", needs: "BoardTopics" },
};

// The groups both the wide nav and the hub show (IA §6.1, §9).
const MANAGE = ["schedules", "issues", "workspaces", "credentials", "users", "oidc", "actions", "runners", "perms"];
const DATA = ["files", "git", "conns", "machines"];

// Narrow screens: a bottom nav of five (IA N1, U3 = B, DECIDED). The terminal
// is not in it: while attached it is the header chip (TERMINAL_CHIP), and the
// hub's 「端末」 otherwise. The command line is not in it either: it is the
// header's ›_ on every screen (N8), so a nav slot for it said the same twice;
// Issues took the slot (operator, 2026-12-10).
export const NAV_NARROW = ["tasks", "notify", "issues", "board", "hub"];

// Wide screens: a left nav (IA N5 / §9 W1, PROPOSED — the order is the one
// phase 0 took and is not changed until W1 is decided).
export const NAV_WIDE = [
  { title: "", items: ["tasks", "terminal", "notify", "board"] },
  { title: "管理", items: MANAGE },
  { title: "データ", items: DATA },
];

// The hub (narrow only): a table of contents, no content of its own (IA §6.1).
// 「端末」 is the terminal's way in while nothing is attached (N1, DECIDED).
export const HUB = [
  { title: "管理", items: MANAGE },
  { title: "データ", items: DATA },
  { title: "セッション", items: ["terminal"] },
];

// The header chip for the terminal (IA N1, DECIDED; acceptance §12-15): a slot
// of fixed width that is always in the header, empty unless the slice names an
// attached task. The session unit owns the slice; the shell only reads it, so
// the chip shows once phase 1 defines it. Pressing the chip opens `view`.
export const TERMINAL_CHIP = { view: "terminal", slice: "session.attached" };

// The view that lists the caps requests (caps-request spec D13, amended
// 2026-12-10): its nav item carries the pending count, and so does the hub's
// item on the narrow nav, which has no slot for it (kernel/caps_requests.js).
export const CAPS_REQUEST_BADGE = { view: "perms" };

export const DEFAULT_VIEW = "tasks";

// The task list's default order, a cli.OrderTasks mode name (IA §4.2 / U1).
export const DEFAULT_TASK_ORDER = "state";

// Narrow vs wide. 600px is the breakpoint 17 of the old style.css's 21
// @media rules use.
export const NARROW_QUERY = "(max-width: 600px)";
