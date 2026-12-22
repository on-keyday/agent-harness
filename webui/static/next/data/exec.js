// execToOutput intent implementation (ported from main.js:4618-4675).
import { harness } from "./bridge.js";
import { echo } from "../kernel/command.js";
import { createLineSink, formatExecResult } from "./exec_model.js";

export async function execToOutput(taskId, argv, flags = {}) {
  const { shell = false, sshdParent = false, host = false, action = "", valueSpecs = [] } = flags || {};
  const out = createLineSink("1| ", (line) => echo(line));
  const err = createLineSink("2| ", (line) => echo(line));
  const argvText = action ? "" : harness.execArgvText(argv || []);
  try {
    const res = await harness.execRun(taskId, argv || [], {
      onStdout: (c) => out.write(c),
      onStderr: (c) => err.write(c),
      shell,
      sshdParent,
      // The runner's host (exec_host), not where the task's agent runs.
      host,
      ...(action ? { action, valueSpecs } : {}),
    });
    out.flush();
    err.flush();
    return formatExecResult(taskId, argvText, action, res);
  } catch (e) {
    out.flush();
    err.flush();
    throw e;
  }
}
