// Notices (toasts): the state, no Preact, so kernel modules that push one stay
// loadable under node --test. kit/notice_host.js draws them.

const TTL_MS = { info: 5000, warn: 5000, error: 8000 };
let notices = [];
let nextId = 1;
const subs = new Set();

function publish() { for (const fn of [...subs]) fn(notices); }

export function getNotices() { return notices; }

export function subscribeNotices(fn) {
  subs.add(fn);
  return () => subs.delete(fn);
}

// pushNotice shows {level, title?, text, onClick?}; it goes away after its
// level's TTL or on dismissNotice. Answers the notice's id.
//
// onClick makes the notice itself tappable (architecture spec §17 A27): a
// tap runs onClick and dismisses the notice. The old page's toast did this
// for a notification — switch to the 通知 tab, then dismiss (main.js:4339-
// 4344); the next/ equivalent is the pusher passing
// () => invoke("navigate", "notify"). kit cannot import the kernel, so the
// pusher supplies what a tap does.
export function pushNotice({ level = "info", title = "", text = "", onClick = null }) {
  const id = nextId++;
  notices = [...notices, { id, level, title, text, onClick: typeof onClick === "function" ? onClick : null }];
  publish();
  const ttl = TTL_MS[level] ?? TTL_MS.info;
  setTimeout(() => dismissNotice(id), ttl);
  return id;
}

export function dismissNotice(id) {
  const next = notices.filter((n) => n.id !== id);
  if (next.length !== notices.length) { notices = next; publish(); }
}

// activateNotice is a tap on a notice: its onClick, then dismiss. A notice
// without onClick is not tappable (NoticeHost draws no button for it).
export function activateNotice(id) {
  const n = notices.find((x) => x.id === id);
  if (!n || !n.onClick) return false;
  try { n.onClick(); } catch (e) { console.error("notice onClick", e); }
  dismissNotice(id);
  return true;
}
