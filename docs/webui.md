# WebUI

`cmd/harness-webui-wasm` compiles to WASM (`make webui-build`) and is
embedded into the server binary via `webui.FS` (an `embed.FS`). When
`harness-server` is running with a WebSocket listener (default
`--listen host:port`), it serves the WebUI itself at:

- `GET /` — `index.html` (Bubble-Tea-like list of runners / tasks)
- `GET /static/*` — JS / WASM / xterm assets
- `GET /ws` — the WebSocket endpoint the WASM client dials over
  `objproto`

So pointing a browser at `http://server-host:port/` (`https://` when the
server has `--tls-cert`) gives you the
same spawn / list / cancel / interactive surface as the CLI and TUI,
plus a **Host pin** dropdown for routing to a specific runner by
hostname. The xterm-based interactive view splices the runner's PTY
into the browser tab the same way the TUI does into its terminal.

The page connects back to the host it was opened at, by name when the URL has a
name, so it also works behind a front that routes by host name (a reverse proxy
or a tunnel that terminates TLS). The front has to pass `/`, `/static/*` and
WebSocket upgrades on `/ws` to the server. Before putting one on the internet:

- The page's files are served without a login; only the connection is
  authenticated. Put the front's own login (or a VPN) before it if the page
  should not be reachable by anyone.
- For users who log in through an identity provider the front also has to pass
  `/oidc/*`, and `oidc set --public-url` names the front's address
  ([Users](users.md#login-through-an-identity-provider)). The page then shows a
  login button when it is opened with no `#psk=` or `#cred=`, and keeps the login
  in this browser until it expires or the person logs out. A link with one of the
  two wins over the kept login.
- A `#psk=` link is the operator, with every power. Add somebody who runs agents
  of their own as a [user](users.md), with a runner of their own; for a single
  purpose, issue a credential with the few capabilities it needs and an expiry
  ([Credential tasks](credentials.md)). Both open the page with a `#cred=` link.
- Users are for people you trust: free-form board topics are readable by every
  task, and an agent runs as its runner's OS user unless sandboxed. Give
  somebody you do not trust a server of their own.
- `harness-cli` and `harness-tui` go through the same front with a URL as the
  address: `--server-cid wss://harness.example/ws`. `agent-runner` takes no URL
  ([Architecture](architecture.md)), and a login page on the front stops the
  CLI and the TUI, which cannot answer it.

On the new page (`/static/next/index.html`), a login that is not the operator's
is not offered what it is sure to be refused. A button it may not use is dimmed,
and pressing it says which capability is missing, or that only the operator may.
A screen whose list it may not read is left out of the menus. This follows a
`caps set` with the next refresh. A button that is not dimmed can still be
refused, because the page does not work out scope or conditions; nor does it
check a typed command. The server decides either way.

The page is organised into tabs (概要 / 端末 / タスク / ファイル / 通知). A
reload returns to the tab last shown in this browser (kept in `localStorage`;
タスク when none is kept, it names no tab, or storage is blocked):

- **Overview** (概要, leftmost) — the `overview` sections, refreshed with the
  snapshot poll while the tab is shown. Tapping a row opens it where the page
  shows it: a task its action dialog, a topic the Board tab on that topic, a
  host the タスク tab scrolled to Runners, a forward the 接続 tab. `overview`
  on the command line shows the tab.
- **Tasks** — runners + task list (ordered by the select beside the
  Active / Finished / All chips: 最近の動き, the default, 作成順,
  動いているもの優先, 状態ごと or リポジトリごと — the last three under group
  headers, by the same rules as `ls --order`; the choice is kept in this
  browser), **親のみ** beside them (only the tasks at a root of the creator tree
  that have a child, as `ls --parents`; the creator tree then keeps their whole
  trees), an **id で開く** field beside the filter (a full id or a unique
  prefix, e.g. pasted from a sheet's Copy id, opens a dialog with that task's
  Reattach / resumes, which stays put while the list re-sorts), the creator
  tree (🌳) with the capability audit folded under it (権限の棚卸し), the
  **新規作成** form, and a command line.
  - The **Issues** button opens a dialog over the server-kept issues
    ([Issues](issues.md)): the list, then one issue's detail — the body under
    "written by the filer", the proposals as buttons, a free-text box, a
    deadline, and **Decide and start** (**this starts a task**, with the
    authority 新規作成's 権限 panel holds), **Drop** (starts nothing; the
    free-text box is its required reason) and **Propose**; **✎ Edit**,
    **Reopen** and **Delete** where the state allows. A task started by an
    issue names it on its row and sheet (**⚑ Issue** opens it).
  - 新規作成 has one tab per action — **interactive**, **one-shot**,
    **background**, **schedule**, **issue** — and its button names the tab's
    action (session を開く / one-shot を実行 / background で投入 / schedule を作る
    / issue を起票);
    a tab shows only the fields it reads, and fields of other tabs are never
    sent. The authority (`--caps` chips, scope, delegation, spawn limits)
    folds under a one-line 権限 summary, the PTY record under 録画など. It
    creates only: a resume is the task sheet's.
  - A finished task's sheet keeps its one-click Resume buttons (assigned /
    any runner, with or without the conversation; an event-stream task comes
    back as one, in its chat, any other on the terminal) and adds **▶ Resume…**: a
    dialog with the mode, runner, conversation, agent, args, a prompt, a
    background run's conditions, and an authority override that re-grants
    caps and scope only while it is open. A background task offers only
    Resume… (its resume needs a prompt and a deadline).
  - The command line spawns with `session new`, the CLI's flags except
    `--x11` / `--x11-display` (a browser has no local X server). A flag not
    typed takes 新規作成's value: the repo, host and agent dropdowns, the
    agent args, and the caps / scope / delegation / limit panel; its prompt,
    background, record, PTY, one-shot and stream fields are not taken. Only a
    typed `--resume` resumes, and on a resume a typed `--caps` re-grants the
    caps, and a typed `--scope` and/or `--scope-for` re-grants the scope with
    exactly the overrides typed (the two travel together, as on the CLI);
    nothing is filled in from the panel, and nothing untyped is re-granted. The open goes the way 新規作成's button opens: without `-d`
    it attaches the terminal (`--stream` opens the chat), `-d` starts it
    detached at 40x120 unless `--rows` / `--cols` say otherwise,
    `--background` queues it, and an ambiguous runner opens the runner picker.
  - `caps set <task-id> --caps …` on the command line re-grants a live task
    with the CLI's flags, as a task's 🔑 caps/scope 再付与 does; only the
    halves typed change.
- **Files** — a per-task worktree browser: navigate directories, push
  (upload a local file), pull (download), delete, and **Preview** a
  selected file in a modal. `.html` files render in a **sandboxed
  `<iframe>`** (`sandbox` with no `allow-same-origin` / scripts) with a
  *View source* toggle to flip between the rendered page and its text.
- **Notifications** — the live notification feed (ring backlog + live; line
  breaks kept, and a reconnect lists nothing twice, as in the TUI), plus a
  form to post one by hand (level / title / body, the body up to 4000
  characters). A toast shows the first few lines; the feed holds the whole
  text.
- **Connections** — the radial topology (desktop) or grouped list
  (mobile), the port-forward, running-exec and armed watcher (await-idle /
  await-progress, each with its condition) lists, Raw connect (a checkbox
  dials from the runner's host instead of from where the task's agent runs; a
  page preview's API target has the same one, and each forward row a `place=`
  badge), and a collapsed **trsf — transport state** panel: the same connections'
  cwnd / srtt / loss and where each run loop's time goes, with its own
  target and interval pickers. It is read only while expanded, so a
  collapsed one costs the server nothing. See [Reading a connection's transport state](operations.md#reading-a-connections-transport-state).
- **Machines** (機械, on the new page `/static/next/index.html` only, under
  データ) — `harness-cli topology` as boxes: the server, then a box per machine
  with its runners and live tasks inside, and on the line into each box the
  transport, which end dialed, the address and the relay (see
  [Architecture](architecture.md)). A relayed machine hangs under its relay's.
  The cli, tui, webui and credential connections follow, by address.
  Connections above is every connection as the server holds it, agents'
  included; this one is where things run. `topology` on the command line shows
  it; the old page's says where it is.
- **Terminal** — the interactive PTY view with on-screen key helpers.

UDP-only servers (when `--listen` is empty and only `--udp-listen` is
configured) **do not serve the WebUI** — there is no HTTP listener.
Run WS+UDP dualstack if you want both.
