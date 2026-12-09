// Pure streaming line-buffer sink for execToOutput (ported from main.js:4618-4675).

export function createLineSink(prefix, onLine) {
  const dec = new TextDecoder();
  let buf = "";
  return {
    write(chunk) {
      const u8 = chunk instanceof Uint8Array ? chunk : new Uint8Array(chunk || 0);
      buf += dec.decode(u8, { stream: true });
      let i;
      while ((i = buf.indexOf("\n")) >= 0) {
        onLine(prefix + buf.slice(0, i).replace(/\r$/, ""));
        buf = buf.slice(i + 1);
      }
    },
    flush() {
      buf += dec.decode();
      if (buf) {
        onLine(prefix + buf);
        buf = "";
      }
    },
  };
}

export function formatExecResult(taskId, argvText, action, res) {
  const label = `exec ${String(taskId || "").slice(0, 12)}…: ${action ? `action ${action}` : argvText}`;
  if (res && res.exited) return `${label}: exit ${res.exitCode}`;
  const kind = (res && res.kind) || "done";
  const detail = res && res.detail ? `: ${res.detail}` : "";
  return `${label}: ${kind}${detail}`;
}
