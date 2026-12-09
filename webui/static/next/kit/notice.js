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

// pushNotice shows {level, title?, text}; it goes away after its level's TTL
// or on dismissNotice. Answers the notice's id.
export function pushNotice({ level = "info", title = "", text = "" }) {
  const id = nextId++;
  notices = [...notices, { id, level, title, text }];
  publish();
  const ttl = TTL_MS[level] ?? TTL_MS.info;
  setTimeout(() => dismissNotice(id), ttl);
  return id;
}

export function dismissNotice(id) {
  const next = notices.filter((n) => n.id !== id);
  if (next.length !== notices.length) { notices = next; publish(); }
}
