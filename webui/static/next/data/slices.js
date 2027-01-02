// Shared slices owned by the data unit (architecture spec §4.3).
import { defineSlice } from "../kernel/store.js";

export const fileTarget = defineSlice("data", "fileTarget", { taskId: "", dir: "", seq: 0 });
export const gitTarget = defineSlice("data", "gitTarget", { taskId: "", sub: "", opts: {}, seq: 0 });
export const previewReq = defineSlice("data", "previewReq", null);
export const editorReq = defineSlice("data", "editorReq", null);
export const fileSavedSeq = defineSlice("data", "fileSavedSeq", 0);
export const connsFocus = defineSlice("data", "connsFocus", { section: "", trsf: null, runner: "", client: "", watchMs: 0, watchLabel: "", seq: 0 });
export const transferState = defineSlice("data", "transferState", []);
export const rawState = defineSlice("data", "rawState", { panes: [], active: "" });
export const tapState = defineSlice("data", "tapState", { forwards: {}, execs: {} });
