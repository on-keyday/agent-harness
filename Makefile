# sandbox-connect-proxy is also built into the sandbox image (scripts/sandbox/
# build.sh); the host copy here is its `relay` mode, which the sandbox wrapper
# starts per claude container.
CMDS := agent-runner harness-cli harness-server harness-tui harness-stream-adapter harness-transcript sandbox-connect-proxy
GOEXE := $(shell go env GOEXE)
BIN_TARGETS := $(addsuffix $(GOEXE),$(addprefix bin/,$(CMDS)))
# The small binaries a daemon starts per request or per session, never itself
# (a subset of CMDS). `make helpers` rebuilds only these: replacing one needs
# no runner restart, and on Windows it does not touch the agent-runner.exe a
# running slot holds open, which a full `make build` cannot overwrite.
HELPER_CMDS := harness-stream-adapter harness-transcript sandbox-connect-proxy
HELPER_TARGETS := $(addsuffix $(GOEXE),$(addprefix bin/,$(HELPER_CMDS)))
# The binaries a person runs, not a daemon (a subset of CMDS). `make clients`
# rebuilds only these, leaving agent-runner and harness-server alone.
CLIENT_CMDS := harness-cli harness-tui
CLIENT_TARGETS := $(addsuffix $(GOEXE),$(addprefix bin/,$(CLIENT_CMDS)))

.PHONY: all build helpers clients release check webui-build wasm-check test test-remote scripts-test authz-test sandbox-upstream js-test webui-layout-check webui-smoke vet vet-windows clean protoregen help own-bin $(BIN_TARGETS)

# Per-target flags appended to `go build` in the BIN_TARGETS recipe. Empty by
# default so `make build` matches dev expectations (debug info preserved);
# `make release` sets release-style flags (see below).
BUILD_FLAGS ?=

# Extra linker flags, kept apart from BUILD_FLAGS because the stamp below is
# ALSO -ldflags: two -ldflags on one command line means the last one wins, so
# `release` adding its own would silently drop the stamp.
LDFLAGS ?=

# The commit these binaries report (`harness-cli version`, and the server's
# answer to `whoami`). Stamped explicitly because Go's own vcs.* stamping
# describes the wrong tree here: git's root marker must be a DIRECTORY, a linked
# worktree's .git is a FILE, so the toolchain walks past the worktree, lands on
# the parent checkout and stamps ITS head. Measured -- a binary built from
# 24379936 inside a worktree reported the parent's ad55e3f5 and called it clean.
# git run HERE has no such confusion, and almost everything in this repo is
# built in a worktree. See buildinfo/buildinfo.go.
#
# --untracked-files=no on the dirty check: Go's own bit counts untracked files,
# so a checkout with any leftover in it is permanently "modified" and the flag
# stops meaning anything. Tracked changes only answer the real question -- does
# this binary differ from the commit it claims.
#
# All three or none: a stamped revision beside a vcs time or a vcs dirty bit
# would describe two different trees in one line.
#
# The time is UTC, matching what Go's own vcs.time carries BYTE FOR BYTE
# (measured: both 2026-09-10T05:53:59Z for cc43c934). %cI alone would emit the
# committer's local offset, so a stamped and an unstamped build would print the
# same instant in two shapes and an operator comparing two hosts would have to
# normalise them.
#
# STAMP_DIRTY is 0/1 rather than empty/1: an empty -X assignment is accepted
# (measured) but says "nothing stamped" in a command line where the opposite is
# true, and only stampedRevision is allowed to mean that.
STAMP_REV   := $(shell git rev-parse HEAD 2>/dev/null)
STAMP_TIME  := $(shell TZ=UTC git show -s --format=%cd --date=iso-strict-local HEAD 2>/dev/null)
STAMP_DIRTY := $(shell test -n "$$(git status --porcelain --untracked-files=no 2>/dev/null)" && echo 1 || echo 0)
# Where the commit sits in the history, which the revision cannot say (a hash
# carries no order): `ls` compares each runner's with the server's.
#
# STAMP_COUNT is the commits reachable from HEAD. Empty in a shallow clone,
# where the same command counts the clone and not the history (1 for a depth-1
# checkout).
#
# STAMP_TRUNK is 1 when HEAD is on the first-parent chain of a trunk ref, 0
# when a trunk ref exists and HEAD is on none, empty when there is no trunk ref
# to ask. First-parent and not plain ancestry: the trunk holds merge commits,
# and a commit that reached it through a merge's second parent has a count that
# says nothing about its place among the trunk's own commits. Along the
# first-parent chain every step adds at least one commit, so the larger count
# is the later commit.
#
# Either one empty stamps no order, and the binary then reports none
# (buildinfo.stampedOrder): unknown, not a derived guess.
STAMP_TRUNK_REFS ?= main origin/main
STAMP_COUNT := $(shell test "$$(git rev-parse --is-shallow-repository 2>/dev/null)" = false && git rev-list --count HEAD 2>/dev/null)
STAMP_TRUNK := $(shell for r in $(STAMP_TRUNK_REFS); do git rev-parse -q --verify "$$r^{commit}" >/dev/null 2>&1 || continue; found=1; if git rev-list --first-parent "$$r" 2>/dev/null | grep -qx "$(STAMP_REV)"; then echo 1; exit 0; fi; done; test -n "$$found" && echo 0)
STAMP_PKG   := github.com/on-keyday/agent-harness/buildinfo
STAMP_LDFLAGS := -X $(STAMP_PKG).stampedRevision=$(STAMP_REV) -X $(STAMP_PKG).stampedTime=$(STAMP_TIME) -X $(STAMP_PKG).stampedDirty=$(STAMP_DIRTY) -X $(STAMP_PKG).stampedCount=$(STAMP_COUNT) -X $(STAMP_PKG).stampedTrunk=$(STAMP_TRUNK)

GOROOT := $(shell go env GOROOT)
WASM_EXEC := $(GOROOT)/lib/wasm/wasm_exec.js

all: build

# Refuses when bin/ is a link into another checkout: a build here would replace
# that checkout's binaries, which its daemons run and its updates ship to other
# machines, with this tree's (happened 2026-12-30: a worktree linked bin/ to use
# the main checkout's binaries, and the dummy harness it then started built
# through the link). A link to anywhere else, or within this checkout, is fine.
own-bin:
	@if test -L bin && test -e bin/../Makefile && ! test bin/../Makefile -ef Makefile; then \
		echo "make: bin/ is a link into another checkout ($$(cd bin && pwd -P)): building here would replace its binaries." >&2; \
		echo "make: remove the link (rm bin) to build into this one. To run a dummy harness on binaries that exist: scripts/dummy-harness.sh up --bin-dir DIR" >&2; \
		exit 1; \
	fi

# Build the wasm module and refresh wasm_exec.js from the current Go SDK. It
# carries the same stamp as the binaries: the WebUI shows which build it is.
webui-build:
	GOOS=js GOARCH=wasm go build -ldflags="$(STAMP_LDFLAGS)" -o webui/static/main.wasm ./cmd/harness-webui-wasm/
	cp "$(WASM_EXEC)" webui/static/wasm_exec.js

# Build all native binaries into bin/. Requires webui-build first
# (cmd/harness-server uses //go:embed which needs static/main.wasm).
# The Firecracker runtime's binaries, Linux only and static: sandbox-vm-init is
# the guest's PID 1 inside the sandbox image, which has no matching libc, and
# sandbox-vm restricts all its threads with Landlock (syscall.AllThreadsSyscall,
# which refuses under cgo). harness-agent runs in the same image as its tool
# server, and is a helper: started per session, no daemon.
ifeq ($(shell go env GOOS),linux)
LINUX_STATIC_CMDS := sandbox-vm sandbox-vm-init harness-agent
LINUX_STATIC_TARGETS := $(addprefix bin/,$(LINUX_STATIC_CMDS))
endif
build: own-bin webui-build $(BIN_TARGETS) $(LINUX_STATIC_TARGETS)

# No webui-build and no daemon: only HELPER_CMDS (see above).
helpers: $(HELPER_TARGETS) $(filter bin/harness-agent,$(LINUX_STATIC_TARGETS))

# No webui-build and no daemon: only CLIENT_CMDS (see above).
clients: $(CLIENT_TARGETS)

# Static (no libc): the Firecracker runtime runs this copy jailed in the run's
# network namespace with nothing else in its root (plan ruling R8).
# No VCS stamp or paths in it: a kvm-runner guest's image is built from this
# file, and build.sh --if-changed compares its bytes.
bin/sandbox-connect-proxy$(GOEXE): export CGO_ENABLED=0
bin/sandbox-connect-proxy$(GOEXE): STAMP_LDFLAGS :=
bin/sandbox-connect-proxy$(GOEXE): BUILD_FLAGS += -buildvcs=false -trimpath

$(BIN_TARGETS): bin/%$(GOEXE): own-bin
	@mkdir -p bin
	go build $(BUILD_FLAGS) -ldflags="$(strip $(LDFLAGS) $(STAMP_LDFLAGS))" -o $@ ./cmd/$*

# The guest helper's bytes key the rootfs cache: no VCS stamp or paths in it,
# or every commit would force a cold rootfs rebuild.
bin/sandbox-vm-init: STAMP_LDFLAGS :=
bin/sandbox-vm-init: BUILD_FLAGS += -buildvcs=false -trimpath
.PHONY: $(LINUX_STATIC_TARGETS)
$(LINUX_STATIC_TARGETS): bin/%: own-bin
	@mkdir -p bin
	CGO_ENABLED=0 go build $(BUILD_FLAGS) -ldflags="$(strip $(LDFLAGS) $(STAMP_LDFLAGS))" -o $@ ./cmd/$*

# Release-style build: -trimpath (strip local paths from binaries for
# reproducibility) + -ldflags="-s -w" (strip symbol/DWARF tables, ~5MB
# smaller per binary). Used by CI's matrix build; honors GOOS / GOARCH in
# the env for cross-compile.
release: BUILD_FLAGS := -trimpath
release: LDFLAGS := -s -w
release: build

# Compile-check every package without producing binaries (faster than `build`).
# Useful before commit to catch breakage outside cmd/.
check: webui-build
	go build ./...

# Static check that the wasm-relevant packages still compile under
# GOOS=js GOARCH=wasm. Run before commit.
wasm-check:
	GOOS=js GOARCH=wasm go build ./cli/... ./cmd/harness-webui-wasm/

# A task the harness spawns carries the LIVE harness's identity: its ticket,
# task id, server address and server public key. Tests that start their own
# in-process server and dial it as a client would pick those up and fail (84
# failures in 5 packages, 2026-11-15) — a red suite that reads as a regression
# in whatever you just changed. The go tests run without them.
GO_TEST_ENV := env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID \
	-u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE \
	-u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER

test: js-test scripts-test authz-test
	$(GO_TEST_ENV) go test ./...
	# sandbox-vm's every-thread Landlock needs a cgo-free binary, as built.
	$(GO_TEST_ENV) CGO_ENABLED=0 go test -count=1 -run 'TestRestrictWrites|TestLandlock|TestJail|TestRescueBounded|TestExtract' ./cmd/sandbox-vm/

# The Go tests on another machine over ssh (scripts/remote-test.sh), for a
# workstation that `make test` makes unresponsive: `make test-remote
# HARNESS_REMOTE_TEST_HOST=<ssh destination>`. js-test and
# scripts-test stay local.
test-remote:
	scripts/remote-test.sh $(GOTEST_ARGS)

# Real CLI authorization cases (scripts/verify_authz) against one dummy harness
# built from this tree. run_all.py compares two revisions and is not this.
AUTHZ_SECTIONS ?= agents,bound-caps,exec-place,forward-host,forward-place,identity,issue,issue-scope,kept-condition,kept-visibility,notify-view,restore-list,runner-drain,runner-edit,runner-maint,runner-scope,runner-view
authz-test:
	$(GO_TEST_ENV) python3 scripts/verify_authz/run_current.py --sections $(AUTHZ_SECTIONS)

# Offline wrapper/preset regressions belong to the ordinary development path.
scripts-test:
	bash -n scripts/sandbox/agent-in-podman.sh scripts/sandbox/agent-launch.sh
	bash -n scripts/sandbox/exec-in-podman.sh scripts/sandbox/probe_exec.sh scripts/sandbox/probe_forward.sh scripts/verify_authz/exec_entry_fixture.sh scripts/verify_authz/forward_entry_fixture.sh
	python3 -m py_compile scripts/sandbox/probe_forward.py
	python3 -m unittest discover -s examples/memory-viewer -p '*_test.py'
	python3 scripts/test_agent_binaries.py
	python3 scripts/test_agent_presets.py
	python3 scripts/test_agents_file.py
	python3 scripts/test_stop_build_start.py
	python3 scripts/test_ssh_reach.py
	python3 scripts/test_tour_draw.py
	python3 scripts/test_procutil.py
	python3 scripts/test_daemon.py
	python3 scripts/test_restart.py
	python3 scripts/test_build_and_restart_all.py
	python3 scripts/test_server_update.py
	python3 scripts/test_server_register.py
	python3 scripts/test_cgroup_adopt.py
	python3 scripts/test_dummy_harness.py
	python3 scripts/test_local_harness.py
	python3 scripts/test_land.py
	python3 scripts/test_runner_autostart.py
	python3 scripts/test_check_local_identifiers.py
	python3 scripts/test_check_home_dirs.py
	python3 scripts/test_harness_dirs.py
	python3 scripts/test_remote_test.py
	python3 scripts/test_go_test_report.py
	python3 scripts/test_parallel_common.py
	python3 -m unittest discover -s scripts/sandbox -p 'test_*.py'
	python3 scripts/kvm-runner/test_kvm_runner.py

# Explicit network/container check, kept out of make test: latest vendor
# releases and registries must not determine whether a local unit test passes.
# Build the sandbox image first with scripts/sandbox/build.sh.
sandbox-upstream:
	python3 scripts/sandbox/check_agent_releases.py --agent all --smoke

# Every JavaScript assertion in the repo, under node's built-in test runner:
# the page's top-level helpers, which index.html loads before main.js's IIFE --
# its command line (cmd_test) and the preview's pure decisions (preview_test) --
# against the REAL wasm bridge
# (webui/static/harness_env.mjs loads main.wasm, so the
# declaration under test is the one the CLI and TUI parse from), plus the two
# pure functions behind memviewer's project map (maplayout_test), which reads
# its subject out of the Python source the same way.
#
# examples/ is listed here rather than left to be run by hand for the reason
# this file already carries twice: a test nothing executes is not a test.
#
# Depends on webui-build because a stale main.wasm would test a stale table.
#
# Skipped where node is absent rather than failing: this repo builds on
# Windows runners too, and a missing JS runtime must not stop `make test`
# from checking the Go half. No packages -- node --test and node:vm ship with
# the runtime, and there is no package.json to install from.
#
# ONE shell line, not a guard line plus a command line. make runs each recipe
# line in its own shell, so an `exit 0` in the guard ended only the guard --
# the next line ran node anyway and `make test` died with 127 on exactly the
# host the skip was written for, having run zero Go tests.
#
# if/else rather than `&& node --test … || echo`: that form cannot tell a
# missing runtime from a failing test, so node exiting 1 printed the skip
# message and js-test SUCCEEDED. Measured 2026-09-16 -- five deliberately
# failing tests reported "no node on PATH, skipping" and `make js-test`
# returned 0. The skip must cover only the absence of node.
js-test: webui-build
	@if command -v node >/dev/null 2>&1; then \
	  node --test webui/static/cmd_test.mjs webui/static/preview_test.mjs webui/static/admin_test.mjs \
	              webui/static/board_send_test.mjs webui/static/board_retain_test.mjs webui/static/board_archive_test.mjs \
	              webui/static/board_membership_test.mjs webui/static/board_older_test.mjs \
	              webui/static/delegation_test.mjs webui/static/spawn_limit_test.mjs \
	              webui/static/record_test.mjs webui/static/transcript_test.mjs webui/static/reconnect_test.mjs \
	              webui/static/schedule_test.mjs webui/static/clipboard_test.mjs webui/static/overview_test.mjs \
	              webui/static/grant_condition_test.mjs webui/static/notify_test.mjs webui/static/lowbandwidth_test.mjs webui/static/issue_test.mjs webui/static/issue_stats_test.mjs webui/static/caps_request_test.mjs webui/static/principal_test.mjs \
	              webui/static/action_test.mjs webui/static/credential_test.mjs webui/static/rename_test.mjs webui/static/workspace_test.mjs \
	              examples/memory-viewer/maplayout_test.mjs && \
	  { test -n "$$(find webui/static/next -name '*_test.mjs')" || { echo "js-test: no webui/static/next tests found"; exit 1; }; } && \
	  node --test $$(find webui/static/next -name '*_test.mjs' | sort); \
	else echo "js-test: no node on PATH, skipping"; fi

# The 390px layout check of the new UI (webui/static/next) in a real headless
# Chromium, driven over the DevTools protocol with Node built-ins only (no
# package.json). NOT part of js-test / make test, and the opposite of js-test in
# one respect: a missing browser is a FAILURE here (exit 2), never a skip --
# a skip would turn a runner without Chrome into a green build that checked
# nothing. Dev boxes and Windows runners without a browser therefore do not run
# it; CI does, explicitly. CHROME_BIN overrides the browser lookup.
webui-layout-check: webui-build
	node scripts/webui_layout_check.mjs --serve webui
	node --test scripts/webui_layout_check_test.mjs

# Every view of the new UI opened once against a throwaway harness (a dummy
# server + runner with the fake agent and one finished task), failing on any
# console error or window.harness call that throws or rejects: the run-time half
# of next/kernel/bridge_calls_test.mjs. Local only, NOT in CI: it runs `make
# build` (through dummy-harness up), starts daemons, and needs the same browser
# webui-layout-check does (missing = exit 2, never a skip).
webui-smoke:
	scripts/webui-smoke.sh

# The integration suite lives behind the `integration` build tag and is NOT
# part of `make test` / `go test ./...`. Run it explicitly (CI mirrors this in
# its own job). Requires bash for the fake-claude testdata scripts.
test-integration:
	$(GO_TEST_ENV) go test -tags integration ./integration/... -count=1 -timeout 600s

vet:
	@go vet ./...
# Files behind the `integration` build tag are invisible to the pass above, to
# `go build ./...` and to `go test ./...`. Only a tagged pass type-checks them.
# Without this, integration/wake_e2e_test.go sat uncompilable for days after an
# agentboard signature change: its only other compiler was a CI job nobody was
# reading, so nothing on the local path could report it.
	@go vet -tags integration ./...

# Type-checks the tests of every package for Windows, which `make
# clients` does not (it builds only the client binaries). Needs no Windows: the
# test job of CI runs it, so a test that uses a Unix-only name in a file with no
# build tag fails there.
vet-windows:
	GOOS=windows go vet ./...
	GOOS=windows go vet -tags integration ./...

clean: own-bin
	# Remove only the binaries; leave bin/.run/ alone so scripts/runner.sh
	# state (pid / log / shutdown sentinels) survives. `rm -rf bin` was the
	# old form; it nuked the runtime dir, leaving live processes pointing
	# at a deleted shutdown-file path that the orchestrator could no longer
	# discover (build_and_restart_all.py reports "no alive agent-runner slots").
	rm -f $(BIN_TARGETS)
	rm -f webui/static/main.wasm
	go clean ./...

# Regenerate Go from .bgn schemas via the brgen local api server.
# Default target set is runner/protocol/message.bgn only. Pass paths
# as arguments or use --all to sweep every .bgn in the repo. First
# invocation downloads ~/.cache/brgen-kit (~20 MB tarball + npm install,
# one-time ~10 s); subsequent runs are ~5 s server start + ~1 s codegen.
#   make protoregen
#   make protoregen ARGS='runner/protocol/message.bgn'
#   make protoregen ARGS=--all
protoregen:
	@./scripts/protoregen.sh $(ARGS)

help:
	@echo "Targets:"
	@echo "  webui-build   build wasm module + refresh wasm_exec.js"
	@echo "  js-test       node --test over every JS assertion: WebUI command line, preview logic, memviewer map (skipped without node)"
	@echo "  webui-layout-check  390px layout check of the new UI in headless Chromium over CDP (needs a browser: fails without one)"
	@echo "  webui-smoke   every new-UI view against a dummy harness: no console error, no rejected bridge call (local; needs a browser)"
	@echo "  build         webui-build + emit bin/<cmd> for each cmd/*"
	@echo "  helpers       rebuild only the per-request helper binaries (harness-transcript, harness-stream-adapter, sandbox-connect-proxy, harness-agent on Linux); no runner restart, no wasm"
	@echo "  clients       rebuild only harness-cli and harness-tui (what a person runs); no daemon, no wasm"
	@echo "  release       build with -trimpath -ldflags=\"-s -w\" (used by CI matrix)"
	@echo "  check         webui-build + go build ./... (compile-check, no artifacts)"
	@echo "  wasm-check    GOOS=js GOARCH=wasm go build (lint level)"
	@echo "  test          js-test + scripts-test + authz-test + go test ./..."
	@echo "  authz-test    verify_authz case groups (AUTHZ_SECTIONS=…) against a dummy harness built from this tree"
	@echo "  scripts-test  offline agent preset and sandbox regressions"
	@echo "  sandbox-upstream  probe latest upstream agent releases in podman (network required)"
	@echo "  test-integration  go test -tags integration ./integration/..."
	@echo "  vet           go vet ./..."
	@echo "  vet-windows   the same with GOOS=windows: every package's tests compile there"
	@echo "  protoregen    regenerate Go from .bgn via brgen api server"
	@echo "  clean         remove bin/ and build artifacts"
