// Credentials: the one file in next/ that names a generated credential's
// secret (architecture spec §8 item 8, kernel/structure_test.mjs C4).
import { provide } from "../kernel/intents.js";
import { pushNotice } from "../kit/notice.js";

export function registerCredentialIntents() {
  provide("manage", "showCredentialSecret", () => {
    pushNotice({ level: "info", text: "準備中: showCredentialSecret(manage)" });
  });
}
