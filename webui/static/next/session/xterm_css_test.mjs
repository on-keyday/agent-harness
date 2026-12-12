import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// kit.css's `input, select, textarea { max-width: 100% }` reaches xterm's hidden
// input textarea. Its box is zero wide, so the rule clamps the textarea to 0px
// and an IME's caret stays at 0 after every commit. session.css must lift it.
test("xterm's helper textarea is exempt from kit.css's max-width: 100%", () => {
  const kit = readFileSync(new URL("../kit/kit.css", import.meta.url), "utf8");
  const session = readFileSync(new URL("./session.css", import.meta.url), "utf8");
  assert.match(kit, /input, select, textarea \{[^}]*max-width: 100%/);
  assert.match(session, /\.xterm \.xterm-helper-textarea \{\s*max-width: none;\s*\}/);
});
