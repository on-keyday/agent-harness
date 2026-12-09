// The issue list's state chips and empty note. Which rows a chip admits, and
// how many, is decided in Go (verb.ParseIssueStateFilter through the bridge's
// issueList({state, query})): the chips are drawn from the answer's `chips`,
// one per state the filter offers, so the page holds no state vocabulary of
// its own and its counts are the ones `issue ls --state` lists.
export function issueListView(data, state) {
  const chips = ((data && data.chips) || []).map((c) => ({ state: c.state, count: c.count, pressed: c.state === state }));
  const rows = (data && data.rows) || [];
  const total = (data && data.total) || 0;
  let note = "";
  if (data && !rows.length) note = total ? `一致する issue はありません(全 ${total} 件)` : "no issues";
  return { chips, rows, note };
}
