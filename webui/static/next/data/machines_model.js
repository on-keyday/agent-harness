// The machines screen's words and its tree, over harness.topology() (the object
// `topology --json` prints: cli.BuildTopology). What is relayed, inferred or
// unknown is decided there; this only names it. No Preact, no DOM.

// How many of a runner's tasks show before 「さらに」, as cli.TopologyTaskRows.
export const TASK_ROWS = 5;

// machineTree nests top.machines (in drawing order, each naming its parent):
// [{machine, children}].
export function machineTree(top) {
  const nodes = new Map(top.machines.map((m) => [m.key, { machine: m, children: [] }]));
  const roots = [];
  for (const n of nodes.values()) {
    const up = nodes.get(n.machine.parent);
    (up ? up.children : roots).push(n);
  }
  return roots;
}

export function transportText(link) { return link.transport || "transport 不明"; }

// addrText: the address the server sees, or the dial record's behind a relay.
export function addrText(link) { return link.addr || "アドレス不明"; }

export function dialedText(link) {
  return link.dialed === "runner" ? "← runner から接続" : "→ server 側から接続";
}

// relayText names the relay between the server and this runner; warn marks what
// the listing does not settle.
export function relayText(link) {
  switch (link.relay) {
    case "runner": return { text: `${link.relay_name} が中継`, warn: false };
    case "withheld": return { text: "中継あり(中継役は表示範囲の外)", warn: true };
    case "maybe": return { text: "表示範囲の外の中継役を通っている可能性あり", warn: true };
    case "absent": return { text: `${link.relay_id.slice(0, 8)} が中継(一覧に居ない)`, warn: true };
    case "loop": return { text: `中継が循環している(${link.relay_name} 経由)`, warn: true };
    default: return { text: "直接", warn: false };
  }
}

// agentsText: agents_via_inferred is an inference, and the text says so.
export function agentsText(r) {
  return r.agents_via_inferred === "runner" ? "agent の接続: この runner 経由(推定)" : "agent の接続: server へ直接(推定)";
}

export function sameNameText(m) {
  return m.keys > 1 ? `名前と OS でまとめた箱。鍵が ${m.keys} 個あるので、別の機械かもしれない` : "";
}

// foldTasks: the rows to draw and how many are left out.
export function foldTasks(tasks, all) {
  const shown = all ? tasks : tasks.slice(0, TASK_ROWS);
  return { shown, more: tasks.length - shown.length };
}
