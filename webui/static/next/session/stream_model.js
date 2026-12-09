// An event-stream session's transcript, without DOM (session inventory C1-C3,
// P9; old createStreamView, main.js:5301-5593).
//
// The chat and every grid cell over a stream session fold lines the same way,
// so an approval answered in a cell is the approval the chat would send. The
// WORDING of a line is Go's: the wasm pump hands a Display (cli.LineDisplay)
// with the text, its tone and what it does to the status line. The page only
// renders a decoded request itself, because its payload and choices go into
// the approval control, not onto a line. WRITING goes through the bridge's
// streamTurn / Approve / Answer / Interrupt / Finish (cli.EncodeStreamMsg),
// never a protocol line built here.

export const LINE_LIMIT = 400; // bounded transcript, like the TUI's

// createStreamLog: lines [{n, text, tone}], pending (the request awaiting an
// answer) and status. Every change calls onChange(snapshot).
export function createStreamLog(onChange = () => {}) {
  let lines = [];
  let pending = null;
  let status = "";
  let n = 0;
  const emit = () => onChange({ lines, pending, status });
  const api = {
    get: () => ({ lines, pending, status }),
    append(text, tone) {
      lines = [...lines, { n: ++n, text, tone: tone || "text" }];
      if (lines.length > LINE_LIMIT) lines = lines.slice(lines.length - LINE_LIMIT);
      emit();
    },
    setStatus(s) { status = s || ""; emit(); },
    setPending(req) { pending = req; emit(); },
    reset() { lines = []; pending = null; status = ""; emit(); },
    // line folds one stream line in. display is the bridge's Display or null;
    // summarize(req) words a question request (harness.questionSummary).
    // Answers "display" | "request" | "same-request" | "ignored".
    line(raw, display, summarize) {
      if (display) {
        if (display.text) api.append(display.text, display.tone || "muted");
        if (display.setStatus) api.setStatus(display.status || "");
        // A request settled anywhere — here, another client, or before this
        // view attached — no longer waits on anyone.
        if (display.resolves && pending && pending.id === display.resolves) api.setPending(null);
        return "display";
      }
      let msg = null;
      try { msg = JSON.parse(raw); } catch (_) { return "ignored"; }
      if (!msg || msg.kind !== "request") return "ignored";
      const req = msg.request || null;
      // The same request again is a replay after a reattach: a form half
      // filled in for it stays as it is.
      const same = !!(req && pending && pending.id === req.id);
      pending = req;
      if (req && req.questions && req.questions.length) api.append(summarize(req), "warn");
      else api.append("⚑ 承認待ち: " + ((req && req.tool) || "?"), "warn");
      emit();
      return same ? "same-request" : "request";
    },
  };
  return api;
}

// answersOf reads a question form's state into the answer map the bridge
// takes: {question: [labels]}. picks[i] is the checked labels of question i,
// other[i] its free text. A free text replaces a single-select's pick and
// joins a multi-select's (old main.js:5409-5418).
export function answersOf(questions, picks, other) {
  const out = {};
  (questions || []).forEach((q, i) => {
    const text = String((other && other[i]) || "").trim();
    let vals = [...((picks && picks[i]) || [])];
    if (text) vals = q.multi_select ? vals.concat([text]) : [text];
    if (vals.length) out[q.question] = vals;
  });
  return out;
}

// answerLine: what the transcript shows for a sent answer.
export function answerLine(questions, answers, reply) {
  const parts = (questions || []).filter((q) => answers[q.question])
    .map((q) => (q.header || q.question) + "=" + answers[q.question].join(", "));
  if (reply) parts.push("reply: " + reply);
  return "▶ 回答: " + parts.join("; ");
}

// suggestionLabel: one permission suggestion's button text.
export function suggestionLabel(sg) {
  return "＋ " + [sg.type, sg.mode, sg.destination ? "(" + sg.destination + ")" : ""].filter(Boolean).join(" ");
}
