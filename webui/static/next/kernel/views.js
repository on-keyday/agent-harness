// The view declaration: every screen's id, name and owner, the two navs, the
// management hub's contents, the default view and the task list's default
// order. A change to the information architecture is a change to this file
// alone — shell.js, the router and the hub read everything from here.
//
// Source: the IA spec (docs/superpowers/specs/2026-12-09-webui-next-ia-design.md
// §3, §4.2, §6.1, §9), which is PROPOSED — not confirmed by the operator. Its
// open USER decisions that land here: U1 (default order: state), U3 (the five
// narrow-nav items).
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
  issues:      { title: "Issues",      icon: "⚑",  owner: "manage" },
  credentials: { title: "Credentials", icon: "🔑", owner: "manage" },
  actions:     { title: "Actions",     icon: "⚙",  owner: "manage" },
  runners:     { title: "Runners",     icon: "🖥",  owner: "manage" },
  perms:       { title: "権限",        icon: "🛡",  owner: "manage" },
  files:       { title: "ファイル",    icon: "📁", owner: "data" },
  git:         { title: "Git",         icon: "⎇",  owner: "data" },
  conns:       { title: "接続",        icon: "🔌", owner: "data" },
  board:       { title: "Board",       icon: "💬", owner: "data" },
};

// The groups both the wide nav and the hub show (IA §6.1, §9).
const MANAGE = ["schedules", "issues", "credentials", "actions", "runners", "perms"];
const DATA = ["files", "git", "conns"];

// Narrow screens: a bottom nav of five (IA N1 / U3).
export const NAV_NARROW = ["tasks", "terminal", "notify", "board", "hub"];

// Wide screens: a left nav with every destination (IA N5 / §9).
export const NAV_WIDE = [
  { title: "", items: ["tasks", "terminal", "notify", "board"] },
  { title: "管理", items: MANAGE },
  { title: "データ", items: DATA },
];

// The hub (narrow only): a table of contents, no content of its own (IA §6.1).
export const HUB = [
  { title: "管理", items: MANAGE },
  { title: "データ", items: DATA },
];

export const DEFAULT_VIEW = "tasks";

// The task list's default order, a cli.OrderTasks mode name (IA §4.2 / U1).
export const DEFAULT_TASK_ORDER = "state";

// Narrow vs wide. 600px is the breakpoint 17 of the old style.css's 21
// @media rules use.
export const NARROW_QUERY = "(max-width: 600px)";
