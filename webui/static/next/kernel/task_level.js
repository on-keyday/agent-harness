// How a task's level reads on a page. The level itself is counted once, in Go
// (cli.TaskLevels, the counter `ls` and the TUI use), and arrives on each
// snapshot task as `level` (a number) and `levelLowerBound` (true when the
// chain left the snapshot at a creator the viewer cannot see). Both are absent
// for a task the count did not cover; this file never counts.
//
// It is NOT spawn-depth: that is how many more generations may be created
// below the task.

// LEVEL_HELP: the tooltip beside a level (cli.TaskLevelHelp).
export const LEVEL_HELP =
  "spawn-depth is how many more generations may be created below this task; " +
  "level is how many generations this task sits below a root";

// levelView: { label, help } for a snapshot task, "N" or "N+"; null when the
// task carries no level (absence is not level 0).
export function levelView(t) {
  if (!t || typeof t.level !== "number") return null;
  return { label: `${t.level}${t.levelLowerBound ? "+" : ""}`, help: LEVEL_HELP };
}
