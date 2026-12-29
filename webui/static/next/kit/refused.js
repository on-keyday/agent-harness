// What this page's caller is sure to be refused, for the buttons that would
// send it. Go answers it with each snapshot (authority.Refused) as
// {act: {operator, needs}}; no rule about capabilities is written here. An act
// that is absent is offered: the server decides it when it is sent. No Preact,
// so node --test drives it.
let refused = {};
const subs = new Set();

export function setRefused(next) {
  refused = next || {};
  for (const fn of [...subs]) fn();
}

export function subscribeRefused(fn) {
  subs.add(fn);
  return () => subs.delete(fn);
}

// refusalOf is why act cannot be done, "" when it may be. act "" or undefined
// is a button that sends nothing.
export function refusalOf(act) {
  const r = act ? refused[act] : undefined;
  if (!r) return "";
  if (r.operator) return "operator だけができる操作です";
  return `権限 ${r.needs.split(",").join(" か ")} が必要です(いまの接続にはありません)`;
}
