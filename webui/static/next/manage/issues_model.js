import { agentOptions } from "./runners_model.js";

// The issue list's state chips, repo chips, groups and empty note. Which rows
// a chip admits, and how many, is decided in Go (verb.IssueLsAction through
// the bridge's issueList({state, repo, group, query})): the chips are drawn
// from the answer's `chips` (one per state the filter offers) and `repoChips`
// (all, then one per repo the list holds, "-" for no repo), and the groups
// from its `groups` (verb.GroupIssueRowsByRepo), so the page holds no state
// vocabulary, repo matching or group order of its own and its counts are the
// ones `issue ls --state / --repo` lists.
export function issueListView(data, state, repo = "") {
  const chips = ((data && data.chips) || []).map((c) => ({ state: c.state, count: c.count, pressed: c.state === state }));
  const repoChips = ((data && data.repoChips) || []).map((c) => ({ repo: c.repo, label: c.label, count: c.count, pressed: c.repo === repo }));
  const rows = (data && data.rows) || [];
  const groups = (data && data.groups) || null;
  const total = (data && data.total) || 0;
  let note = "";
  if (data && !rows.length) note = total ? `一致する issue はありません(全 ${total} 件)` : "no issues";
  return { chips, repoChips, rows, groups, note };
}

// issueAgentOptions: the decision form's agent selector (`issue decide
// --agent`). The first option, value "", keeps the issue's agent and says which
// it is; then every profile the runners report (runners_model.js agentOptions,
// the 新規作成 form's list), plus the current choice if no runner reports it.
export function issueAgentOptions(runners, issueAgent, current) {
  const keep = { value: "", label: `(issue: ${issueAgent || "-"})` };
  return [keep, ...agentOptions(runners, current).filter((o) => o.value !== "")];
}
