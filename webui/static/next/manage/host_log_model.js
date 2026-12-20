// A process log view (📜 Log, 📜 Server log) that reads older parts on request:
// the text shown, the byte it starts at, and whether anything before it can be
// read. The bridge answers a read with {before} with the part ending exactly at
// that byte (cli.HostLogBeforeWith), so prepending it joins without a gap.

// logView is the view of a first (tail) read.
export function logView(res) {
  return { header: res.header || "", text: res.text || "", start: Number(res.startOffset || 0), oldest: !!res.oldest };
}

// withOlder prepends an older read to the view it was asked for. A view that
// moved on meanwhile (reloaded, or another older read landed) is left alone.
export function withOlder(view, asked, res) {
  if (!view || view.start !== asked) return view;
  return { ...view, text: (res.text || "") + view.text, start: Number(res.startOffset || 0), oldest: !!res.oldest };
}

// olderState: what the ⇡ button says and whether it reads. The start of a
// --log-file is byte 0; a log kept only in the process's 1 MiB ring loses its
// oldest bytes as it writes, so "nothing older" there is not the log's start.
export function olderState(view) {
  if (!view) return { enabled: false, label: "⇡ 前を読む", note: "" };
  if (!view.oldest) return { enabled: true, label: "⇡ 前を読む (64 KiB)", note: `表示の先頭: byte ${view.start}` };
  return {
    enabled: false,
    label: "⇡ 前を読む",
    note: view.start === 0 ? "ログの先頭です" : `byte ${view.start} より前は残っていません (--log-file 無しで動いている process の 1 MiB の輪から消えた分)`,
  };
}
