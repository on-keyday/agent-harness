// The command screen (tasks:H1-H20, IA N8 / §8.5): a multi-line box for the
// `harness-cli …` lines agents print (UR-9), the run history, and the output
// one block per run. Every line runs through kernel/command.js runCommand —
// the classic runVerbCommand with the kernel's ctx, as the old page and
// cmd_test.mjs run it.
import { useEffect, useRef, useState } from "preact/hooks";
import { isKey } from "../kit/keys.js";
import { html } from "../kit/html.js";
import { Button } from "../kit/button.js";
import { writeText } from "../kit/clipboard.js";
import { pushNotice } from "../kit/notice.js";
import { useSlice } from "../kernel/use_store.js";
import { runCommand, commandOutput, commandHistory, clearOutput, clearHistory, echo } from "../kernel/command.js";
import { parsePaste, historyLabel, blocksOf, FOLD_LINES } from "./command_model.js";

function Block({ b, last, again }) {
  const [open, setOpen] = useState(false);
  const long = b.out.length > FOLD_LINES;
  const shown = long && !open ? b.out.slice(0, FOLD_LINES) : b.out;
  const copy = async () => {
    const ok = await writeText([b.line ? `> ${b.line}` : "", ...b.out].filter(Boolean).join("\n"));
    pushNotice({ level: ok ? "info" : "warn", text: ok ? "コピーした" : "copy failed" });
  };
  return html`<section class=${`tasks-cmd-block${b.error ? " tasks-cmd-block-error" : ""}`} data-last=${last ? "1" : undefined}>
    <div class="tasks-cmd-block-head">
      <span class="tasks-cmd-line">${b.line ? `> ${b.line}` : "(結果)"}</span>
      <span class=${b.error ? "tasks-err" : "tasks-dim"}>${b.error ? "✗" : "✓"}</span>
      ${b.line ? html`<${Button} variant="ghost" size="sm" title="このコマンドを入力欄に戻す (まだ実行しない)" onClick=${() => again(b.line)}>↻ 入力欄へ<//>` : null}
      <${Button} variant="ghost" size="sm" title="この結果をコピー" onClick=${copy}>⧉<//>
    </div>
    ${shown.length ? html`<pre class="tasks-cmd-out">${shown.join("\n")}</pre>` : null}
    ${long ? html`<${Button} variant="ghost" size="sm" onClick=${() => setOpen(!open)}>${open ? "畳む" : `残り ${b.out.length - FOLD_LINES} 行を表示`}<//>` : null}
  </section>`;
}

export function CommandView() {
  const lines = useSlice(commandOutput) || [];
  const [text, setText] = useState("");
  const history = useSlice(commandHistory) || [];
  const end = useRef(null);
  const input = useRef(null);
  const again = (line) => { setText(line); if (input.current) input.current.focus(); };
  const blocks = blocksOf(lines);
  const commands = parsePaste(text);
  const blocked = commands.find((c) => c.shell);

  useEffect(() => { if (end.current) end.current.scrollIntoView({ block: "end" }); }, [lines.length]);

  const runAll = async () => {
    if (!commands.length || blocked) return;
    for (const c of commands) {
      const ok = await runCommand(c.line);
      if (c.stripped) echo("(先頭の harness-cli を省いて実行した)");
      // Stop at the first failure (K3).
      if (!ok) break;
    }
    setText("");
  };

  const plan = !text.trim() ? "harness-cli で始まる行をそのまま貼れる。改行で区切ると複数のコマンド、行末の \\ は次の行へ続く"
    : blocked ? `実行しない: シェルの構文 "${blocked.shell}" がある(この欄はシェルではない)`
    : `${commands.length} 件のコマンド${commands.some((c) => c.stripped) ? "(先頭の harness-cli は省く)" : ""}`;

  return html`<div class="tasks-cmd">
    <div class="tasks-cmd-blocks" aria-live="polite">
      ${blocks.length ? blocks.map((b, i) => html`<${Block} key=${i} b=${b} last=${i === blocks.length - 1} again=${again} />`)
        : html`<p class="tasks-empty">help で全コマンドの一覧</p>`}
      <div ref=${end}></div>
    </div>
    ${history.length || lines.length ? html`<div class="tasks-cmd-history" aria-label="履歴">
      ${history.slice(0, 8).map((h) => html`<${Button} key=${h} size="sm" title=${h} onClick=${() => again(h)}>${historyLabel(h)}<//>`)}
      ${history.length ? html`<${Button} variant="ghost" size="sm" title="入力欄の履歴をすべて消す (↑ キーで戻る行も消える)" onClick=${clearHistory}>履歴を消す<//>` : null}
      ${lines.length ? html`<${Button} variant="ghost" size="sm" title="上に並ぶ実行結果をすべて消す" onClick=${clearOutput}>結果を消す<//>` : null}
    </div>` : null}
    <textarea ref=${input} class="tasks-cmd-input" rows="3" value=${text} aria-label="コマンド" spellcheck="false" autocapitalize="off"
      placeholder="例: harness-cli ls"
      onInput=${(e) => setText(e.currentTarget.value)}
      onKeyDown=${(e) => {
        if (isKey(e) && (e.ctrlKey || e.metaKey)) { e.preventDefault(); runAll(); return; }
        if (e.key === "ArrowUp" && !text && history.length) { e.preventDefault(); setText(history[0]); }
      }}></textarea>
    <div class="tasks-cmd-bar">
      <span class=${`tasks-cmd-plan${blocked ? " tasks-err" : ""}`}>${plan}</span>
      <${Button} variant="primary" disabled=${!commands.length || !!blocked} onClick=${runAll}>
        ${commands.length > 1 ? `${commands.length} 件を実行` : "実行"}<//>
    </div>
  </div>`;
}
