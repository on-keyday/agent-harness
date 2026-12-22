// Which build each machine runs, against the server's. A revision carries no
// order, so which of two builds is the older one is known only when both were
// stamped with their place in the history and built from the trunk; the
// comparison itself is the bridge's (cli.RunnerBuildRelation, cli.BuildGroups),
// and so are its words (revVsLabel, revVsDetail). This file picks the tone.

const UNCOMPARABLE = "cannot be compared with the server's build";

// buildBadge is a card's build badge from the snapshot's revShort,
// revVsServer ("same" / "older" / "newer" / "diverged" / "differs" /
// "unknown"), revVsLabel ("3 older") and revVsDetail (the sentence).
export function buildBadge(revShort, vs, label, detail) {
  const text = revShort || "-";
  if (vs === "same") return { text, tone: "ok", title: "the server's build" };
  if (vs === "older" || vs === "diverged") {
    return { text: `${text} · ${label || vs}`, tone: "warn", title: detail || vs };
  }
  // Ahead of the server: the server is the one still to update.
  if (vs === "newer") return { text: `${text} · ${label || vs}`, tone: "info", title: detail || vs };
  if (vs === "differs") {
    return { text: `${text} ≠ server`, tone: "warn",
      title: detail || "not the server's build; which is older is not known" };
  }
  return { text, tone: "neutral", title: UNCOMPARABLE };
}

// buildGroupLines is the Runners screen's build summary from the snapshot's
// buildGroups: one line per build, the server's first and "ok"; a build ahead
// of the server's "info", every other comparable one "warn", each with how it
// stands to the server's (note: "3 older", "2 newer", "diverged", "differs").
// With no server build to compare with, none is marked.
export function buildGroupLines(groups) {
  const gs = groups || [];
  const ref = gs.find((g) => g.server && !g.uncomparable);
  return gs.map((g) => {
    const marked = ref && !g.uncomparable && g !== ref;
    return {
      rev: g.rev,
      tone: !ref || g.uncomparable ? "neutral" : g === ref ? "ok" : g.vs === "newer" ? "info" : "warn",
      note: marked ? g.vsLabel || "" : "",
      members: g.members.join(", "),
    };
  });
}
