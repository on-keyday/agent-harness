// Which build each machine runs, against the server's: the server is updated
// first, so it is taken as the newest, and a runner that differs is one still
// to update. Only equality is known (a revision carries no order). The
// comparison itself is the bridge's (cli.RunnerBuildVsServer, cli.BuildGroups).

const UNCOMPARABLE = "cannot be compared with the server's build";

// buildBadge is a card's build badge from the snapshot's revShort and
// revVsServer ("same" / "differs" / "unknown").
export function buildBadge(revShort, vs) {
  const text = revShort || "-";
  if (vs === "same") return { text, tone: "ok", title: "the server's build" };
  if (vs === "differs") {
    return { text: `${text} ≠ server`, tone: "warn",
      title: "not the server's build: still to update (the server is taken as the newest)" };
  }
  return { text, tone: "neutral", title: UNCOMPARABLE };
}

// buildGroupLines is the Runners screen's build summary from the snapshot's
// buildGroups: one line per build, the server's first and "ok", every other
// comparable one "warn". With no server build to compare with, none is marked.
export function buildGroupLines(groups) {
  const gs = groups || [];
  const ref = gs.find((g) => g.server && !g.uncomparable);
  return gs.map((g) => ({
    rev: g.rev,
    tone: !ref || g.uncomparable ? "neutral" : g === ref ? "ok" : "warn",
    members: g.members.join(", "),
  }));
}
