#!/usr/bin/env bash
# webui-smoke.sh — `make webui-smoke`: open every view of the new UI against a
# throwaway harness and fail on a console error or a window.harness call that
# throws or rejects (scripts/webui_smoke.mjs). Local only, not CI: it builds,
# starts a server and a runner, and needs a Chromium (webui_layout_check.mjs's
# lookup; a missing browser fails, exit 2).
#
# The instance is scripts/dummy-harness.sh's, with the fake agent and the
# known PSK (so the WebUI URL carries no real secret), and one finished
# fake-agent task for the views that take a task id. The fake stands in for
# claude, so its profile names claude's transcript store, read from an empty
# CLAUDE_CONFIG_DIR: the records view then lists no transcript instead of
# being refused for a profile with no store, and nothing under the real
# ~/.claude is read.
set -euo pipefail

cd "$(dirname "$0")/.."
NAME="webui-smoke-$$"
CFG="$(mktemp -d)"
cleanup() {
  scripts/dummy-harness.sh down --name "$NAME" || true
  rm -rf "$CFG"
}
trap cleanup EXIT

CLAUDE_CONFIG_DIR="$CFG" scripts/dummy-harness.sh up --detach --agent fake --known-psk --name "$NAME" \
  -- --agent-transcript-store claude
eval "$(scripts/dummy-harness.sh env --name "$NAME")"

# The fake agent's profile is named after its interpreter; every instance also
# carries a bash profile.
AGENT="$("$BIN/harness-cli" --server-cid "$CID" ls --json |
  python3 -c 'import json, sys; print(next(a for a in json.load(sys.stdin)["runners"][0]["agents"] if a != "bash"))')"
TASK="$("$BIN/harness-cli" --server-cid "$CID" session new -d --oneshot --repo "$REPO" --agent "$AGENT" --prompt "webui smoke")"

node scripts/webui_smoke.mjs --url "$WEBUI_URL" --task "$TASK"
