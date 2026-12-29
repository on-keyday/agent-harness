// The tasks unit (一覧・詳細・ツリー / reach / what-if の表示・コマンドの画面).
//
// register() runs once the wasm bridge is ready (app.js). It fills this unit's
// views (shell.registerView), provides its intents (intents.provide) and
// contributes its command-line ctx keys (command.contribute) — architecture
// spec §3, §4.6, §4.8, §4.10.
import { html } from "../kit/html.js";
import { registerView } from "../kernel/shell.js";
import { provide, invoke } from "../kernel/intents.js";
import { contribute } from "../kernel/command.js";
import { TasksScreen } from "./list.js";
import { CommandView } from "./command_view.js";
import { listMemory, setUi } from "./state.js";
import { filteredText } from "./list_model.js";
import { enterReach, showInTree, showWhatIf } from "./actions.js";

// The two task views share one screen: the list alone, the detail alone (a
// narrow screen), or both side by side (a wide one).
function TasksView() { return html`<${TasksScreen} taskId="" />`; }
function TaskView({ param }) { return html`<${TasksScreen} taskId=${param || ""} />`; }

export function register() {
  registerView("tasks", "tasks", TasksView);
  registerView("tasks", "task", TaskView);
  registerView("tasks", "command", CommandView);

  // revealTask / openTaskActions: a task named from elsewhere (the tree, a
  // runner row, a notification, the overview's old rows) opens its detail —
  // the screen every action of a task is on (IA §5; the old fixed-place
  // dialog, main.js:7493, is dropped, D-3).
  provide("tasks", "revealTask", (taskId) => invoke("navigate", "task", taskId));
  provide("tasks", "openTaskActions", (taskId) => invoke("navigate", "task", taskId));
  provide("tasks", "showInTree", (taskId, opts) => showInTree(taskId, opts));
  provide("tasks", "enterReach", (taskId) => enterReach(taskId));
  provide("tasks", "showWhatIf", (result, opts) => showWhatIf(result, opts));
  provide("tasks", "showUserTasks", (userId) => { setUi({ user: userId, chip: "all", tree: false }); return invoke("navigate", "tasks"); });

  // `ls --filtered`: the rows the list shows, in its order (tasks:H3) — from
  // the list's model, where the old page read the rows' textContent.
  contribute("tasks", { filteredTaskRows: () => filteredText(listMemory.shown) });
}
