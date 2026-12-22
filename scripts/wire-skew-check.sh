#!/usr/bin/env bash
# wire-skew-check.sh — verify a wire (.bgn) change degrades RECOVERABLY.
#
# WHY THIS EXISTS (2026-07-16 incident)
#   Landing an appended field on RunnerHello while the server still ran the old
#   binary made the server reject every runner with psk NoIdentity. That was
#   classified FATAL, so all 12 runner slots exited within ~1s and none returned
#   when the server was upgraded — every slot needed manual recovery.
#
# WHAT IS ASSERTED — and what deliberately is NOT
#   This project carries no cross-version compat shims: both ends are rebuilt
#   together, so a skew is EXPECTED to fail. Asserting "skew works" would push us
#   toward shims we do not want. What must hold is that the failure is
#   RECOVERABLE:
#     1. a NEW runner against an OLD server RETRIES (never exits), and
#     2. it SELF-HEALS once the server is upgraded — no manual respawn.
#
#   Unit tests (cli.PskRejectedError.Retryable) pin our CLASSIFICATION of a
#   status. They cannot tell us WHICH status a version-skewed server actually
#   returns — that is an empirical property of the decoder. A future wire change
#   could make the old server answer BadPsk, or drop the connection silently, and
#   our retryable classification would not cover it. Only running the two real
#   binaries against each other catches that. That is this script's whole point.
#
#   ALSO asserted (phase 3): OLD runner x NEW server. This used to be skipped
#   with "pre-fix runners exit fatally by construction" -- true only of runners
#   built before d4f7a5a made NoIdentity retryable, so the reason expired. The
#   phase is gated on OLD_REF being at or past that commit and SKIPS WITH THE
#   REASON PRINTED otherwise: a silent skip is how the direction went unchecked
#   in the first place.
#
#   FOURTH OUTCOME: SKEW BELOW THE HANDSHAKE LAYER
#   objproto's packet.bgn lives in the objtrsf module, so a bump can move the
#   packet HEADER itself. The old server then cannot decode the datagram at all
#   and the ECDH exchange times out — no PSK-layer rejection is ever produced,
#   because the connection never reaches that layer. Seen for real on the
#   2026-08-18 key-phase change (`ecdh: message receive timeout`). Treated as
#   "skew exercised": the same retry / no-fatal-exit assertions apply.
#
#   THIRD OUTCOME: HANDSHAKE-COMPATIBLE SKEW
#   Not every .bgn change touches the handshake wire format (RunnerHello /
#   PskAuthRequest) — e.g. a change to file-transfer request bits or an
#   unrelated direction enum. When it doesn't, the OLD server may simply
#   ACCEPT the NEW runner's hello outright: no rejection is ever exercised,
#   and the runner logs "persist: connected" and registers normally. That is
#   NOT a failure of this check — it is strictly SAFER than "rejected but
#   recoverable" (there was never a broken connection to recover from). It
#   PASSes because the guarded failure mode — a fatal exit that wipes the
#   fleet — cannot occur when the runner is connected and alive. A fatal exit
#   (runner logs "runner exit", or the process dies) still FAILs, whether or
#   not a rejection was seen first.
#
# THIS SCRIPT MUST BE ABLE TO FAIL
#   Its first version passed on everything — the old server never started (a
#   fresh `git worktree add` has no webui/static/main.wasm, which the server
#   requires at startup), so the runner only ever saw "connection refused" and
#   "it retried" was trivially true. A guard that cannot fail is worse than none,
#   so this version PROVES the skew was exercised (an actual rejection reached
#   the runner) before it is allowed to report PASS. Verified against the real
#   incident: with OLD_REF=6b7b9ec a pre-fix runner reproduces
#   `runner exit err="psk auth: psk: server rejected: NoIdentity"` exactly.
#
# USAGE
#   scripts/wire-skew-check.sh [--host HOST] [OLD_REF]
#     OLD_REF defaults to the merge-base with origin/main = what is deployed now.
#     --host HOST: when there is a wire change to check, build and run both sides
#     on HOST (scripts/remote-run.sh; go and bash there). Whether there is one is
#     decided here, from the history. If HOST does not get as far as a verdict
#     (unreachable, or a setup error there), the check is made here instead.
#   scripts/wire-skew-check.sh --trees OLD_DIR OLD_SHA NEW_SHA REVERSE
#     What runs on HOST: this script's own tree against OLD_DIR, neither with a
#     .git. REVERSE is 1 when phase 3 applies.
#   Exit 0 = pass (or no wire change → skipped), 1 = FAIL, 2 = setup error.
set -uo pipefail

# The harness injects HARNESS_* into task shells; they would point our dummy
# runner/cli at the REAL server (and make harness-cli authenticate as an agent).
for v in $(env | grep -oE '^HARNESS_[A-Z_]+'); do unset "$v"; done

HOST=""; OLD_TREE=""
if [ "${1:-}" = --host ]; then
  HOST="${2:-}"; [ -n "$HOST" ] || { echo "wire-skew-check: --host needs a value"; exit 2; }
  shift 2
elif [ "${1:-}" = --trees ]; then
  [ $# -eq 5 ] || { echo "wire-skew-check: --trees OLD_DIR OLD_SHA NEW_SHA REVERSE"; exit 2; }
  OLD_TREE="$(cd "$2" && pwd)" || exit 2
  OLD_SHA=$3 NEW_SHA=$4 REVERSE=$5
fi

REPO="$(cd "$(dirname "$0")/.." && pwd)"; cd "$REPO" || exit 2

if [ -z "$OLD_TREE" ]; then  # --trees was given its answers to all of this
OLD_REF="${1:-$(git merge-base origin/main HEAD 2>/dev/null)}"
[ -n "$OLD_REF" ] || { echo "wire-skew-check: cannot resolve OLD_REF (pass one explicitly)"; exit 2; }
OLD_SHA="$(git rev-parse --short "$OLD_REF" 2>/dev/null)" || { echo "wire-skew-check: bad ref '$OLD_REF'"; exit 2; }
NEW_SHA="$(git rev-parse --short HEAD)"

# "Nothing to compare" is NOT "nothing changed", and conflating the two makes
# this guard unable to fail at the exact moment it is most likely to be run:
# right after landing, when the default OLD_REF (merge-base with origin/main)
# resolves to HEAD itself. It then diffs a revision against itself, finds no
# wire change, and exits 0 — a skip that reads like a pass.
#
# Measured 2026-09-10, on this script, one command after landing a schema
# change it had genuinely passed minutes earlier.
if [ "$OLD_SHA" = "$NEW_SHA" ]; then
  cat >&2 <<EOM
wire-skew-check: OLD_REF resolved to HEAD ($NEW_SHA), so there is nothing to
  compare and this run proves NOTHING. That happens right after landing, when
  the merge-base with origin/main IS HEAD.
  Pass the revision you are deploying OVER, explicitly:
      scripts/wire-skew-check.sh <the currently-deployed sha>
  Exiting 2 (setup error), deliberately not 0: a skip must not be readable as
  a pass.
EOM
  exit 2
fi

# A wire change reaches this repo two ways. Local .bgn files are one. The other
# is a go.mod bump of github.com/on-keyday/objtrsf, which owns objproto's
# packet.bgn since the shared-module extraction — the handshake wire format
# lives THERE now, so a bump alone can change it with no local .bgn diff. Only
# looking at '*.bgn' silently skipped exactly the change this guard exists for.
WIRE_CHANGED=""
[ -n "$(git diff --name-only "$OLD_REF"...HEAD -- '*.bgn')" ] && WIRE_CHANGED="local .bgn"
if git diff "$OLD_REF"...HEAD -- go.mod | grep -q 'on-keyday/objtrsf'; then
  WIRE_CHANGED="${WIRE_CHANGED:+$WIRE_CHANGED + }objtrsf bump"
fi
if [ -n "${WIRE_SKEW_FORCE:-}" ]; then
  WIRE_CHANGED="${WIRE_CHANGED:-forced}"
fi
if [ -z "$WIRE_CHANGED" ]; then
  echo "wire-skew-check: no wire change between $OLD_SHA..$NEW_SHA — skipped (exit 0)"
  echo "  (set WIRE_SKEW_FORCE=1 to run anyway)"
  exit 0
fi
echo "wire-skew-check: wire changed $OLD_SHA -> $NEW_SHA ($WIRE_CHANGED); verifying the skew stays recoverable"

REVERSE=0
git merge-base --is-ancestor d4f7a5a "$OLD_REF" 2>/dev/null && REVERSE=1

if [ -n "$HOST" ]; then
  # One tree object holding both sides, so they arrive in one archive.
  # -trimpath there: the directory is new each time, and paths in the build
  # cache's keys would make every run a cold build.
  both="$(printf '040000 tree %s\tnew\n040000 tree %s\told\n' \
    "$(git rev-parse "HEAD^{tree}")" "$(git rev-parse "$OLD_REF^{tree}")" | git mktree)" || exit 2
  bash scripts/remote-run.sh --host "$HOST" --rev "$both" \
    --prepare 'command -v bash && (cd new && go mod download) && (cd old && go mod download)' \
    -- env GOFLAGS=-trimpath bash new/scripts/wire-skew-check.sh --trees old "$OLD_SHA" "$NEW_SHA" "$REVERSE"
  rc=$?
  case "$rc" in
    0|1) exit "$rc" ;;
  esac
  echo "wire-skew-check: no verdict from $HOST (exit $rc, see above); making the check here"
fi
fi

TMP="$(mktemp -d)"; PORT="${WIRE_SKEW_PORT:-18899}"; CID="ws:127.0.0.1:${PORT}-*"; PSK="wire-skew-check"  # the operator secret
SPID=""; RPID=""
cleanup() {
  [ -n "$RPID" ] && kill "$RPID" 2>/dev/null
  [ -n "$SPID" ] && kill "$SPID" 2>/dev/null
  sleep 0.3
  [ -d "$TMP/old" ] && git worktree remove --force "$TMP/old" 2>/dev/null
  rm -rf "$TMP"
}
trap cleanup EXIT
fail(){ echo; echo "wire-skew-check: FAIL — $1"; echo "--- runner log (tail) ---"; tail -15 "$TMP/runner.log" 2>/dev/null; exit 1; }

# A fresh tree has no webui/static/main.wasm (gitignored build artifact) and
# harness-server REFUSES TO START without it: the WebUI is not under test, but
# the server must actually run or this check measures nothing (see "THIS SCRIPT
# MUST BE ABLE TO FAIL" above). First, because each server embeds it when built;
# OLD borrows NEW's.
if [ -n "$OLD_TREE" ]; then
  GOOS=js GOARCH=wasm go build -buildvcs=false -o webui/static/main.wasm ./cmd/harness-webui-wasm/ || exit 2
fi
[ -f webui/static/main.wasm ] \
  || { echo "wire-skew-check: webui/static/main.wasm missing — run 'make webui-build' first"; exit 2; }
echo "  building NEW ($NEW_SHA) server+runner+cli..."
go build -buildvcs=false -o "$TMP/new-server" ./cmd/harness-server || exit 2
go build -buildvcs=false -o "$TMP/new-runner" ./cmd/agent-runner  || exit 2
go build -buildvcs=false -o "$TMP/new-cli"    ./cmd/harness-cli   || exit 2
if [ -n "$OLD_TREE" ]; then
  echo "  building OLD ($OLD_SHA) server..."
else
  echo "  building OLD ($OLD_SHA) server in a detached worktree (main checkout untouched)..."
  OLD_TREE="$TMP/old"
  git worktree add --detach "$OLD_TREE" "$OLD_REF" >/dev/null 2>&1 || exit 2
fi
cp webui/static/main.wasm "$OLD_TREE/webui/static/main.wasm" || exit 2
# -buildvcs=false: Go stamps VCS metadata by default, and doing so in a DETACHED
# worktree fails here with "error obtaining VCS status: exit status 128" —
# which made this whole guard exit 2 (setup error) on every run, so it could
# not fail OR pass. The stamp is commit metadata in a throwaway binary; nothing
# under test reads it. Applied to the NEW builds too, so both sides are built
# the same way and a future breakage cannot be blamed on the asymmetry.
( cd "$OLD_TREE" && go build -buildvcs=false -o "$TMP/old-server" ./cmd/harness-server ) || exit 2
# The OLD runner too, for phase 3. Cheap (same worktree, same toolchain) and it
# is the only way to exercise the direction this script used to skip.
( cd "$OLD_TREE" && go build -buildvcs=false -o "$TMP/old-runner" ./cmd/agent-runner ) || exit 2

mkdir -p "$TMP/repo" "$TMP/data"
# The NEW runner's key, enrolled in the data dir both servers start from: the
# NEW server reads runner-keys.json at startup, which is what lets phase 2's
# self-heal be a plain reconnect. The OLD server ignores the file.
"$TMP/new-runner" --print-pubkey --runner-key-file "$TMP/runner-key" >"$TMP/runner-key.pub" 2>/dev/null \
  || { echo "wire-skew-check: new agent-runner --print-pubkey failed — setup error"; exit 2; }
printf '[{"key":"%s","label":"wire-skew","enrolled_at":"%s","enrolled_by":"operator"}]\n' \
  "$(cat "$TMP/runner-key.pub")" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$TMP/data/runner-keys.json"
( cd "$TMP/repo" && git init -q && git commit -q --allow-empty -m init ) 2>/dev/null

start_server(){ # $1 = binary
  "$1" --listen "127.0.0.1:${PORT}" --operator-psk "$PSK" --data-dir "$TMP/data" >"$TMP/server.log" 2>&1 &
  SPID=$!
  for _ in $(seq 1 30); do
    grep -qi "server exited" "$TMP/server.log" && return 1
    # The pid check is not belt-and-braces, it is the whole assertion: a
    # successful connect to $PORT says SOMEBODY is listening, not that it is the
    # process just spawned. Phase 2 replaces a server on a fixed port, so if the
    # previous one has not finished exiting, the probe answers from IT while the
    # new binary dies on "address already in use" — and every later phase then
    # talks to nothing. Measured 2026-09-10: the hold sequence made a deliberate
    # shutdown take ~2s, the fixed `sleep 1` below stopped being enough, and
    # phase 2 failed as "the runner did not self-heal" with the real cause two
    # steps upstream.
    kill -0 "$SPID" 2>/dev/null || return 1
    (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null && return 0
    sleep 0.3
  done
  return 1
}

# stop_server terminates the running server and WAITS for the port to be
# released. A deliberate SIGTERM now runs the hold sequence (asking every runner
# to keep its children, collecting acks, writing records), so exit is no longer
# immediate and the duration is a property of the feature, not a constant this
# script can guess.
stop_server(){
  [ -n "$SPID" ] || return 0
  kill "$SPID" 2>/dev/null
  for _ in $(seq 1 60); do
    kill -0 "$SPID" 2>/dev/null || break
    sleep 0.25
  done
  kill -9 "$SPID" 2>/dev/null
  wait "$SPID" 2>/dev/null
  # The socket outlives the process by a moment; bind fails while it does.
  for _ in $(seq 1 20); do
    (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null || return 0
    sleep 0.25
  done
  return 0
}
runner_alive(){ [ -n "$RPID" ] && kill -0 "$RPID" 2>/dev/null; }

# --- 1) NEW runner vs OLD server: skew must be EXERCISED, then survived ------
echo
echo "  [1/3] NEW runner -> OLD server (skew): must be rejected, retry, not exit"
start_server "$TMP/old-server" || { echo "wire-skew-check: OLD server ($OLD_SHA) failed to listen — setup error, NOT a pass"; head -3 "$TMP/server.log"; exit 2; }
"$TMP/new-runner" --server-cid "$CID" --runner-key-file "$TMP/runner-key" --roots "$TMP/repo" --no-worktree \
  --agent-bin /bin/true >"$TMP/runner.log" 2>&1 &
RPID=$!
# Poll for an outcome rather than sleeping a fixed time. An objproto-layer skew
# only surfaces after DoECDHHandshake's 10s timeout, so the old fixed `sleep 8`
# always sampled before the evidence existed and reported the catch-all
# "neither rejected nor connected" -- a false FAIL that looks like a real one.
for _ in $(seq 1 40); do
  grep -qiE "server rejected|NoIdentity|BadPsk|BadTicket|psk auth failed|persist: connected|connection refused|ecdh: message receive timeout|ecdh: message channel closed|server response did not decode" "$TMP/runner.log" && break
  kill -0 "$RPID" 2>/dev/null || break   # died early: the assertions below report it
  sleep 1
done
sleep 3   # let a couple of backoff cycles land in the log

# POSITIVE CONTROL: prove the skew was actually EXERCISED — either a rejection
# reached the runner, or the runner connected. Without this, a dead server /
# refused connection would sail through as "it retried!".
if grep -qiE "server rejected|NoIdentity|BadPsk|BadTicket|psk auth failed" "$TMP/runner.log"; then
  # Outcome 1: rejection observed — the classic incident-shaped skew.
  echo "        skew exercised: $(grep -oiE 'server rejected: [A-Za-z]+' "$TMP/runner.log" | head -1)"
  runner_alive || fail "runner EXITED against the old server — a wire-skew rejection is being classified FATAL again (see cli.PskRejectedError.Retryable). A landing would wipe the fleet."
  grep -q "runner exit" "$TMP/runner.log" && fail "runner logged 'runner exit' (fatal path taken on skew)"
  echo "  [1/3] PASS — rejected, stayed alive, kept retrying"
elif grep -q "persist: connected" "$TMP/runner.log"; then
  # Outcome 2: NO rejection, but the OLD server accepted the NEW runner's hello
  # outright — a HANDSHAKE-COMPATIBLE skew (see header). Still require the
  # runner to actually be alive, and still fail on any fatal-exit log line.
  runner_alive || fail "runner connected to the OLD server, then EXITED — investigate before landing (a fatal path was apparently taken after a successful handshake)."
  grep -q "runner exit" "$TMP/runner.log" && fail "runner logged 'runner exit' despite being connected (fatal path taken on a supposedly compatible skew)"
  # Registered is not the end of it: once the hello is answered the runner
  # sends messages of its own unasked (a host_stats reading at once, a
  # runner_config), and a kind the OLD server cannot decode must cost that
  # message, not the connection. The runner logs "persist: reconnecting" the
  # moment a connection ends, before any backoff, so one after the first
  # "persist: connected" means the old server dropped it.
  sleep 5
  drops="$(awk '/persist: connected/{c=1; next} c && /persist: reconnecting/{n++} END{print n+0}' "$TMP/runner.log")"
  [ "$drops" = 0 ] || fail "the OLD server dropped the connection after registering the runner ($drops drop(s)): a runner message it cannot decode is costing the connection"
  undecoded="$(grep -c "failed to decode RunnerMessage" "$TMP/server.log")"
  echo "        connection held after registration; the old server dropped ${undecoded} undecodable runner message(s)"
  echo "  [1/3] PASS — no rejection: OLD server accepted the new hello (handshake-compatible skew); runner registered and stays alive"
elif grep -qiE "ecdh: message receive timeout|ecdh: message channel closed" "$TMP/runner.log"; then
  # Outcome 4: the wire change is BELOW the handshake application layer -- the
  # objproto packet header itself moved, so the old server cannot even decode
  # the datagram and the ECDH exchange times out. No PSK-layer rejection is
  # ever produced, because the connection never gets that far. The skew IS
  # exercised (this error only happens because the formats disagree), so the
  # same two assertions apply.
  echo "        skew exercised at the objproto layer: $(grep -oiE 'ecdh: [a-z ]+' "$TMP/runner.log" | head -1)"
  runner_alive || fail "runner EXITED against the old server — an objproto-layer handshake timeout is being classified FATAL. A landing would wipe the fleet."
  grep -q "runner exit" "$TMP/runner.log" && fail "runner logged 'runner exit' (fatal path taken on skew)"
  echo "  [1/3] PASS — objproto handshake timed out, stayed alive, kept retrying"
elif grep -q "server response did not decode" "$TMP/runner.log"; then
  # Outcome 5: the server's RESPONSE format moved (2026-10-11: PskAuthResponse
  # gained server_sig). The NEW runner cannot decode the OLD server's one-byte
  # answer and reports it at once; the skew is exercised, so the same two
  # assertions apply.
  echo "        skew exercised: the old server's PskAuthResponse did not decode"
  runner_alive || fail "runner EXITED against the old server — an undecodable PskAuthResponse is being classified FATAL. A landing would wipe the fleet."
  grep -q "runner exit" "$TMP/runner.log" && fail "runner logged 'runner exit' (fatal path taken on skew)"
  echo "  [1/3] PASS — response undecodable, stayed alive, kept retrying"
elif grep -qi "connection refused" "$TMP/runner.log"; then
  # Outcome 3a: setup broken — the OLD server was never reachable at all.
  fail "the OLD server was not reachable — skew never exercised (setup broken, not a pass)"
else
  # Outcome 3b: neither rejected nor connected (e.g. a silent drop loop) — an
  # unexplained state must stay red.
  fail "no handshake rejection reached the runner — the skew was NOT exercised, so this check proves nothing. Did the old server accept the new hello? Investigate before landing."
fi

# --- 2) upgrade the server: runner must SELF-HEAL ----------------------------
echo
echo "  [2/3] upgrade server to NEW: runner must self-heal (no manual restart)"
before="$(grep -c "persist: connected" "$TMP/runner.log" 2>/dev/null)"; before="${before:-0}"
stop_server
start_server "$TMP/new-server" || { echo "wire-skew-check: NEW server failed to listen — setup error"; head -3 "$TMP/server.log"; exit 2; }

# Assert self-heal from the RUNNER's own log, not via harness-cli: the cli would
# add its own auth path as a failure mode and tell us nothing about the runner.
# The runner's backoff can already be several seconds wide by now, so wait long
# enough to clear it (it doubles up to --reconnect-max).
healed=0
for _ in $(seq 1 60); do
  now="$(grep -c "persist: connected" "$TMP/runner.log" 2>/dev/null)"; now="${now:-0}"
  [ "$now" -gt "$before" ] && { healed=1; break; }
  sleep 0.5
done
runner_alive || fail "runner died while the server was being upgraded"
[ "$healed" = 1 ] || fail "runner did NOT reconnect within 30s of the server upgrade — no self-heal, so a real landing would strand the fleet"
echo "  [2/3] PASS — runner re-registered on its own after the upgrade"

# --- 3) OLD runner vs NEW server: the reverse direction ----------------------
echo
echo "  [3/3] OLD runner ($OLD_SHA) -> NEW server (reverse skew)"
# d4f7a5a is what made a NoIdentity rejection retryable. Before it, a runner
# exits fatally on any hello the server cannot decode, so the direction is
# genuinely untestable rather than merely unpleasant -- and saying so out loud
# is the difference between this and the silent skip it replaces.
if [ "$REVERSE" != 1 ]; then
  echo "  [3/3] SKIP — OLD_REF ($OLD_SHA) predates d4f7a5a, so a pre-fix runner"
  echo "        exits fatally on ANY undecodable hello by construction. Not a"
  echo "        property of this change; nothing to assert."
else
  kill "$RPID" 2>/dev/null; wait "$RPID" 2>/dev/null
  : >"$TMP/runner.log"
  # The NEW server is already the one running from phase 2. The OLD runner
  # uses the enrolled key, as a deployed runner does: without it the server
  # answers NotEnrolled whatever the wire, and the phase never reaches the case
  # that matters — a runner not yet restarted reconnecting to an upgraded server.
  "$TMP/old-runner" --server-cid "$CID" --runner-key-file "$TMP/runner-key" --roots "$TMP/repo" --no-worktree \
    --agent-bin /bin/true >"$TMP/runner.log" 2>&1 &
  RPID=$!
  for _ in $(seq 1 40); do
    grep -qiE "server rejected|NoIdentity|BadPsk|BadTicket|psk auth failed|persist: connected|connection refused|ecdh: message receive timeout|ecdh: message channel closed" "$TMP/runner.log" && break
    kill -0 "$RPID" 2>/dev/null || break
    sleep 1
  done
  sleep 3
  if grep -qiE "server rejected|NoIdentity|BadPsk|BadTicket|psk auth failed" "$TMP/runner.log"; then
    echo "        skew exercised: $(grep -oiE 'server rejected: [A-Za-z]+' "$TMP/runner.log" | head -1)"
    runner_alive || fail "the OLD runner EXITED against the NEW server — this direction is fatal, so upgrading the server first would strand every runner that has not been restarted yet"
    grep -q "runner exit" "$TMP/runner.log" && fail "OLD runner logged 'runner exit' (fatal path taken on the reverse skew)"
    echo "  [3/3] PASS — rejected, stayed alive, kept retrying"
  elif grep -q "persist: connected" "$TMP/runner.log"; then
    runner_alive || fail "the OLD runner connected to the NEW server, then EXITED"
    echo "  [3/3] PASS — no rejection: NEW server accepted the old hello (handshake-compatible in this direction)"
  elif grep -qiE "ecdh: message receive timeout|ecdh: message channel closed" "$TMP/runner.log"; then
    runner_alive || fail "the OLD runner EXITED on an objproto-layer timeout against the NEW server"
    echo "  [3/3] PASS — objproto handshake timed out, stayed alive, kept retrying"
  elif grep -qi "connection refused" "$TMP/runner.log"; then
    fail "the NEW server was not reachable in phase 3 — skew never exercised (setup broken, not a pass)"
  else
    fail "no outcome reached the OLD runner — the reverse skew was NOT exercised, so this phase proves nothing"
  fi
fi

echo
echo "wire-skew-check: PASS — the $OLD_SHA -> $NEW_SHA wire change degrades recoverably."
echo "  (Still restart the SERVER first when deploying: a skew then costs a reconnect, not a wipe.)"
exit 0
