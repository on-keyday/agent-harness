// What the 統計 view draws from `issue stats`' figures (issue-tracker spec,
// amendment of 2026-12-31). The figures are counted in Go
// (cli/issue_stats_flow.go) and arrive as stats.figures; this file only words
// and lays them out. null is "the record does not say": it reads 不明, never 0.

const DAY = 86400;

export function duration(sec) {
  if (sec === null || sec === undefined) return "不明";
  if (sec < 60) return `${Math.round(sec)} 秒`;
  if (sec < 3600) return `${Math.round(sec / 60)} 分`;
  if (sec < DAY) return `${(sec / 3600).toFixed(1)} 時間`;
  return `${(sec / DAY).toFixed(1)} 日`;
}

export function percent(r) {
  if (r === null || r === undefined) return "不明";
  const p = r * 100;
  return `${p > 0 && p < 10 ? p.toFixed(1) : Math.round(p)}%`;
}

const num = (v, digits = 1) => (v === null || v === undefined ? "不明" : v.toFixed(digits));

// kindName: a key prefix as shown; "-" is the issues with none.
export const kindName = (k) => (k === "-" ? "種類なし" : k);

// kindTokens(off): the kinds switched off as `issue stats` flags.
export const kindTokens = (off = []) => off.flatMap((k) => ["--exclude-key-prefix", k]);

// toggleKind(off, k): k switched the other way.
export const toggleKind = (off, k) => (off.includes(k) ? off.filter((x) => x !== k) : [...off, k]);

// paceTiles(f): the headline numbers. "Days until none is open" exists only
// while more close than are filed.
export function paceTiles(f) {
  const p = f.pace, r = f.reopened, l = f.landing_wait;
  const net = { growing: "増加中", emptying: "減少中", level: "増減なし" }[p.trend] || p.trend;
  return [
    { key: "filed", label: "起票", value: `${num(p.filed_per_day)} 件/日`, note: `直近 ${num(p.days)} 日` },
    { key: "closed", label: "解決", value: `${num(p.closed_per_day)} 件/日`, note: `直近 ${num(p.days)} 日` },
    { key: "net", label: "残数の向き", value: net,
      note: p.days_to_empty === null ? `差 ${p.net_per_day > 0 ? "+" : ""}${num(p.net_per_day)} 件/日`
        : `この差が続けば約 ${Math.ceil(p.days_to_empty)} 日で空` },
    { key: "newper", label: "1 件閉じる間の新規", value: p.new_per_close === null ? "不明" : `${num(p.new_per_close)} 件`,
      note: p.new_per_close === null ? "期間内の解決が 0 件" : "起票 ÷ 解決(期間内)" },
    { key: "reopened", label: "やり直し", value: percent(r.rate),
      note: `閉じた ${r.of} 件中 ${r.count} 件${r.unknown ? ` · 不明 ${r.unknown} 件` : ""}` },
    { key: "landing", label: "着地待ち(参考値)", value: l.n || !l.during_run ? duration(l.p50_seconds) : "run 中",
      note: `${landingKnown(l)}${l.during_run ? ` · うち run 中 ${l.during_run}` : ""} · 中央値は n=${l.n}` },
  ];
}

export const landingKnown = (l) => `${l.of} 件中 ${l.known} 件が判明`;

// timeRows(f): where an issue's time goes, a row per wait.
export function timeRows(f) {
  const d = f.decision_wait, r = f.run, l = f.landing_wait;
  const also = (parts) => parts.filter(([n]) => n > 0).map(([n, w]) => `${w} ${n}`).join(" · ");
  const row = (key, name, s, note) => ({ key, name, p50: duration(s.p50_seconds), p85: duration(s.p85_seconds), n: s.n, note });
  return [
    row("decision", "起票 → 最初の decide", d, also([[d.waiting, "未決定"], [d.closed_undecided, "決定なしで終了"], [d.unknown, "不明"]])),
    row("decided", "└ 決定済みだけ", d.decided_only, "待っている分を含まないので短く出る"),
    row("run", "run の合計", r, also([[r.running, "実行中"], [r.unknown, "不明"]])),
    row("landing", "run の終わり → 着地", l, [landingKnown(l), also([[l.during_run, "run 中に着地"]])].filter(Boolean).join(" · ")),
  ];
}

// shareParts(f): the split of the time from filing to close, [] when no closed
// issue has a full record. Slots are fixed: a part keeps its colour.
export function shareParts(f) {
  const s = f.share;
  if (s.undecided === null) return [];
  return [
    { key: "undecided", name: "決定待ち", slot: 1, share: s.undecided },
    { key: "run", name: "run", slot: 2, share: s.run },
    { key: "other", name: "その他", slot: 3, share: s.other },
  ];
}

// closingView(f): the share closed by age, one point a day.
export function closingView(f) {
  const days = f.closing.days;
  const at = (d) => (d < days.length ? `${d} 日で ${percent(days[d].closed)}` : `${d} 日は不明`);
  return {
    values: days.map((d) => d.closed * 100),
    labels: days.map((d) => `${d.day}日`),
    summary: `${at(1)} · ${at(7)} · ${at(21)}(n=${f.closing.n}、うち解決 ${f.closing.closed})`,
    describe: (i) => (days[i] ? `起票から ${days[i].day} 日: ${percent(days[i].closed)} が解決 · その日まで見えている issue ${days[i].at_risk} 件` : ""),
    rows: days.map((d) => ({ key: d.day, day: d.day, closed: percent(d.closed), atRisk: d.at_risk })),
  };
}

const binName = (b) => (b.from_days === 0 ? `${b.to_days}日未満` : b.to_days ? `${b.from_days}–${b.to_days}日` : `${b.from_days}日以上`);

export function openView(f) {
  const o = f.open_age;
  return {
    labels: o.bins.map(binName),
    values: o.bins.map((b) => b.count),
    summary: o.n ? `残り ${o.n} 件 · 年齢の中央値 ${duration(o.p50_seconds)}` : "残っている issue はありません",
    describe: (i) => (o.bins[i] ? `${binName(o.bins[i])}: ${o.bins[i].count} 件` : ""),
    oldest: o.oldest.map((x) => ({ id: x.id, age: duration(x.age_seconds), title: x.title || x.id.slice(0, 8), key: x.key, state: x.state })),
  };
}

// kindRows(f): one row per kind, and the bars of 1 close's new issues by kind,
// longest first.
export function kindRows(f) {
  return f.kinds.map((k) => {
    const week = k.closing.days[7];
    return {
      key: k.kind, name: kindName(k.kind), issues: k.issues, open: k.open, filed: k.filed, closed: k.closed,
      week: week ? `${percent(week.closed)} (${week.at_risk})` : "不明",
      decision: `${duration(k.decision_wait.p50_seconds)} (${k.decision_wait.n})`, run: `${duration(k.run.p50_seconds)} (${k.run.n})`,
      reopened: k.reopened.of || !k.reopened.unknown ? `${k.reopened.count}/${k.reopened.of}` : "不明",
      succeeded: k.close_reasons.task_succeeded, dropped: k.close_reasons.dropped,
      other: k.close_reasons.task_failed + k.close_reasons.task_cancelled + k.close_reasons.unfinished,
    };
  });
}

export function newPerCloseBars(f) {
  const known = f.kinds.filter((k) => k.new_per_close !== null && k.filed > 0);
  const top = Math.max(0, ...known.map((k) => k.new_per_close));
  return known.sort((a, b) => b.new_per_close - a.new_per_close)
    .map((k) => ({ key: k.kind, name: kindName(k.kind), value: num(k.new_per_close, 2), filed: k.filed, width: top ? k.new_per_close / top : 0 }));
}
