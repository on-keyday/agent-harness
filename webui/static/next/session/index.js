// The session unit (共有端末・chat・preview / grid・通知・記録).
//
// register() runs once the wasm bridge is ready (app.js). It fills this unit's
// views (shell.registerView), provides its intents (intents.provide) and
// contributes its command-line ctx keys (command.contribute) — architecture
// spec §3, §4.6, §4.8, §4.10. Empty in phase 0: every view of this unit draws
// as 「準備中」.

export function register() {}
