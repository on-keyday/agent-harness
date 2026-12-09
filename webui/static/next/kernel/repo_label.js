// The label of a repo path in a list, row title or dialog: its last segment,
// or more of it when another task's repo ends in the same name — so
// "C:/workspace" and "/home/user/workspace" are not both "workspace".
// The paths compared are the ones in the current snapshot's task list. The
// *_model.js files may not read the store, so a view passes knownRepoPaths()
// to them.
import { getState } from "./store.js";
import { repoLabelIn } from "./classic.js";

export function knownRepoPaths() {
  const snap = getState().snap;
  return snap && snap.tasks ? snap.tasks.map((t) => t.repoPath).filter(Boolean) : [];
}

export function repoLabel(path) {
  return repoLabelIn(path, knownRepoPaths());
}
