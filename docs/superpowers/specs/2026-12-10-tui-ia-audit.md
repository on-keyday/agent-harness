# `harness-tui` 情報設計 (IA) 監査レポート

- **監査日**: 2026-12-10
- **対象コミット**: `38190416` (`cmd/harness-tui`, `tui/`, `docs/tui.md`, `webui/static/next/`, `docs/superpowers/specs/2026-12-09-webui-next-ia-design.md`, `2026-12-10-caps-request-design.md`, `2026-12-09-issue-tracker-design.md`)
- **規模**: `tui/*.go` 計 191 ファイル / 53,200 行(うち非テスト 72 ファイル / 32,406 行)、`cmd/harness-tui/main.go` 177 行、`docs/tui.md` 179 行
- **目的**: TUI の情報設計をゼロから組み直す前の読み取り専用監査。全画面・全キー・主要 14 作業の現在手順・WebUI Next との差・衝突と二重意味・3 つの候補構造(選定なし)を事実ベースで記録する。

---

## 1. `cmd/harness-tui` の全画面・タブ・ペイン・モーダル・ポップアップ一覧

### 1.1 基本画面レイアウトと固定ペイン (`cmd/harness-tui/main.go`, `tui/app.go`)

`cmd/harness-tui` は Bubble Tea の alt-screen (`tea.WithAltScreen()`, `cmd/harness-tui/main.go:111`) で動作し、最小サイズは `80x24` (`tui/app.go:2408`、`79x24` 以下は `terminal too small (need at least 80x24)`)。基本画面は縦 7 段の固定構成 (`tui/app.go:2407-2483`):

| 要素 | 定義ファイル・行 | 型 / フォーカス状態 | 開き方 / 切り替え方 | 80x24 での占有行数 |
|---|---|---|---|---|
| Header bar | `tui/app.go:2412-2421` | 描画のみ | 常時表示 (`harness-tui · <server> · CONNECTED/DISCONNECTED · <principal> · caps-req N (J) [· low-bw]`) | 1 行 |
| Table tab strip | `tui/app.go:2392-2405` | `tableStrip` | 常時表示 (`Runners [Tasks] Schedules Credentials \| runners ...`) | 1 行 |
| **Runners** タブ | `tui/runners.go:14-329` | `RunnersModel` / `focusRunners` | テーブルフォーカス中に `←`/`→`、または `OverviewModel` の host 行で `Enter` | `height - 19` (80x24 で枠込 7 行・中身 5 行) |
| **Tasks** タブ (初期フォーカス) | `tui/tasks.go:18-874` | `TasksModel` / `focusTasks` | 起動時デフォルト、`←`/`→`、`OverviewModel` の task 行で `Enter`、`CapsAuditModal` の holder 行で `Enter`/`t` | 同上 (テーブル 4 つは排他表示) |
| **Schedules** タブ | `tui/schedules.go:23-389` | `SchedulesModel` / `focusSchedules` | テーブルフォーカス中に `←`/`→` | 同上 |
| **Credentials** タブ | `tui/credentials.go:26-285` | `CredentialsModel` / `focusCredentials` | テーブルフォーカス中に `←`/`→` | 同上 |
| **Notifications** ペイン | `tui/notify.go:21-227` | `NotifyModel` / `focusNotify` | `Tab` / `Shift+Tab` 循環 | 枠込 6 行 (中身 4 行) |
| **Command Result** ペイン | `tui/cmdresult.go:10-64` | `CmdResultModel` / `focusCmdresult` | `Tab` / `Shift+Tab` 循環 (`slog` も `[log]` プレフィックスで流れる) | 枠込 7 行 (中身 5 行) |
| **Command Line** ペイン (`> `) | `tui/app.go:71, 457-461` | `textinput.Model` / `focusCmdline` | `Tab` / `Shift+Tab` 循環、または `y` (Tasks) / `r` (Credentials) / `N` (Credentials) でプリフィル起動 (`:` キーは存在しない) | 1 行 |
| Footer / インライン確認行 | `tui/app.go:2459-2473` | `footerHints` / 確認プロンプト | 常時表示。確認待ち (`schedDeleteID`, `credRevokeID`, `kickAsk`, `x11RestartAsk`) 時は警告色で確認文に置換 | 1 行 |

### 1.2 全オーバーレイ・モーダル・ポップアップ・ピッカー・フォーム・インライン確認

`tui/overlays.go:24-75` の `appOverlays` に登録された **キー入力ディスパッチ優先順** で列挙する(全 36 系統 + 2 種の alt-screen 外サブセッション)。

| 優先順 | 名称 | 構造体 / フィールド | 定義ファイル・行 | 開き方 (キー / コマンド / イベント) |
|---:|---|---|---|---|
| 1 | Schedule 削除確認 | `a.schedDeleteID != ""` | `tui/schedules.go:298-324` | Schedules タブで `x` |
| 2 | Credential 失効確認 | `a.credRevokeID != ""` | `tui/credentials.go:203-228` | Credentials タブで `x` |
| 3 | Issue 削除確認 | `a.issueRmID != ""` | `tui/issues.go:496-504` | Issues モーダル内で `x` |
| 4 | Runner Kick 確認 | `a.kickAsk != nil` | `tui/runner_keys_modal.go:552-586`, `tui/overlays.go:319-333` | Runners タブで `x` (`in_use` 時は force 再確認) |
| 5 | X11 再起動確認 | `a.x11RestartAsk != ""` | `tui/x11.go:119-130`, `tui/overlays.go:35` | Tasks タブで live PTY タスクに `D` |
| 6 | Record 保持期限フォーム | `RecordKeepForm` (`a.recordKeep`) | `tui/recordkeep.go:23-136`, `tui/overlays.go:1394-1418` | Task の `DetailPopup` 内で `t` (記録あり時) |
| 7 | Detail / Help ポップアップ | `DetailPopup` (`a.detail`) | `tui/detail.go:34-632`, `tui/overlays.go:79-98` | 全テーブルで `d` / Notify ペインで `Enter` / グローバル `?` (title `"keys"`) / Issues・CapsRequests モーダル内で `d` |
| 8 | Connections モーダル | `ConnsModal` (`a.connsModal`) | `tui/conns.go:104-601`, `tui/overlays.go:105-152` | グローバル `C` / cmdline `conns [--trsf ...]` |
| 9 | Overview オーバーレイ | `OverviewModel` (`a.overview`) | `tui/overview.go:68-306` | グローバル `V` / cmdline `overview` |
| 10 | Live Tap ビュー | `TapView` (`a.tap`) | `tui/tapview.go:34-135`, `tui/overlays.go:387-400` | Forwards / Execs モーダル内で `t` / cmdline `forward tap`・`exec tap` |
| 11 | Running Execs モーダル | `ExecsModal` (`a.execsModal`) | `tui/execsmodal.go:62-267`, `tui/overlays.go:157-190` | グローバル `e` |
| 12 | Action 実行フォーム | `ActionRunFormModel` (`a.actionRunForm`) | `tui/action_run_form.go:20-238`, `tui/overlays.go:337-353` | Tasks タブで `!` |
| 13 | Actions モーダル (+ `ActionFormModel` + 削除確認) | `ActionsModal` (`a.actionsModal`) | `tui/actions_modal.go:19-197`, `tui/action_form.go:21-365`, `tui/overlays.go:194-244` | グローバル `M` (内部で `n`/`e`/`Enter` → `ActionFormModel`, `x` → 削除確認) |
| 14 | Runner Keys モーダル (+ Enroll/Dial/確認) | `RunnerKeysModal` (`a.runnerKeysModal`) | `tui/runner_keys_modal.go:25-548`, `tui/overlays.go:248-314` | グローバル `K` (内部で `n`/`a`/`o` → フォーム, `x` → 確認) |
| 15 | Host Log モーダル | `HostLogModal` (`a.hostLogModal`) | `tui/host_log_modal.go:40-233` | Runners タブで `l` / cmdline `server log`・`runner log <id>` |
| 16 | Idle Watchers モーダル | `IdleWatchersModal` (`a.idleWatchersModal`) | `tui/idlewatchersmodal.go:44-156`, `tui/overlays.go:357-382` | グローバル `I` |
| 17 | Caps Audit モーダル | `CapsAuditModal` (`a.capsAuditModal`) | `tui/capsauditmodal.go:24-268`, `tui/overlays.go:1357-1390` | グローバル `i` / cmdline `caps audit` |
| 18 | Forwards モーダル | `ForwardsModal` (`a.forwardsModal`) | `tui/portforward.go:519-745`, `tui/overlays.go:413-458` | グローバル `f` / `OverviewModel` の forward 行で `Enter` |
| 19 | Background / Schedule フォーム | `BgFormModel` (`a.bgform`) | `tui/bgform.go:75-702`, `tui/overlays.go:1421-1510` | Tasks で `N` (新規 bg) / `E` (run mode 切替) / `r`/`R`/`u`/`U`/`y` (終了済 bg 再開); Schedules で `N` (新規) / `E` (編集); Grid で `E` |
| 20 | Issue フォーム | `IssueFormModel` (`a.issueForm`) | `tui/issueform.go:72-692` | Issues モーダル内で `N` (new) / `E` (edit) / `p` (propose) / `Enter` (decide) |
| 21 | Live Session Viewer Grid | `GridModel` (`a.grid`) + `StreamPane` | `tui/grid.go:71-718`, `tui/stream_pane.go:64-346` | グローバル `g` / Tasks で `z`/`Z` / cmdline `grid` / workspace apply |
| 22 | Event-Stream Chat オーバーレイ | `ChatModel` (`a.chat`) + `streamDriver` | `tui/chat.go:40-279`, `tui/streamdriver.go:65-759` | Tasks で live event-stream タスクに `r`/`R` / Grid の StreamPane で `Enter`/`v` / cmdline `session stream attach` |
| 23 | Agentboard モーダル (6 モード + 4 インライン編集) | `BoardModal` (`a.boardModal`) | `tui/board.go:283-1170`, `tui/board_*.go`, `tui/overlays.go:481-742` | グローバル `O` / `OverviewModel` の topic 行で `Enter` |
| 24 | Git モーダル | `GitModal` (`a.gitModal`) | `tui/gitmodal.go:46-683`, `tui/overlays.go:747-827` | Tasks タブで `G` / `FilePickerModel` で `G` / cmdline `git {log,diff,show,status,subrepos,file}` |
| 25 | File Editor ポップアップ | `FileEditModel` (`a.fileEditor`) | `tui/fileedit.go:64-419` | `FilePickerModel` で `e`/`n` / cmdline `file edit`・`file new` |
| 26 | File Picker (+ ローカルブラウザ + 5 サブモード) | `FilePickerModel` (`a.filepicker`) | `tui/filepicker.go:71-1161` | Tasks タブで `F` |
| 27 | One-Shot 送信ポップアップ | `PopupModel` (`a.popup`) | `tui/popup.go:25-348`, `tui/overlays.go:845-893` | グローバル `s` |
| 28 | Workspace 保存ピッカー | `WorkspacePickerModel` (`a.workspacePicker`) | `tui/workspacepicker.go:50-613`, `tui/overlays.go:898-962` | cmdline `workspace save <name>` (`--all` なし) |
| 29 | Authority ピッカー (+ Overrides) | `AuthorityPickerModel` (`a.authorityPicker`) | `tui/authoritypicker.go:22-837`, `tui/authoritypicker_overrides.go:30-421`, `tui/overlays.go:966-1155` | Tasks で `a` (regrant) / `A` (parent) / cmdline `caps set-defaults`・`scope` (引数なし) / `BgFormModel`・`IssueFormModel` の `authority` 行で `Enter` |
| 30 | Issues モーダル | `IssuesModel` (`a.issues`) | `tui/issues.go:23-504` | グローバル `Y` |
| 31 | Caps Requests モーダル | `CapsRequestsModel` (`a.capsRequests`) | `tui/capsrequests.go:23-259` | グローバル `J` |
| 32 | Runner ピッカー (2 段: runner → agent) | `RunnerPickerModel` (`a.runnerPicker`) | `tui/runnerpicker.go:23-166`, `tui/overlays.go:1160-1168` | イベント: spawn/resume が `cli.AmbiguousRunnerError` を返した時に自動表示 |
| 33 | Forward 停止ピッカー | `ForwardPicker` (`a.forwardPicker`) | `tui/portforward.go:193-235`, `tui/overlays.go:1182-1192` | Tasks タブで `P` / `B` (対象 forward が複数ある時) |
| 34 | Watch ピッカー | `WatchPicker` (`a.watchPicker`) | `tui/watchpicker.go:47-118`, `tui/overlays.go:1171-1179` | Tasks タブで `w` / `W` |
| 35 | Port-Forward 開始モーダル | `PortForwardModal` (`a.portForwardModal`) | `tui/portforward.go:56-149`, `tui/overlays.go:1195-1233` | Tasks タブで `p` (`-L`) / `b` (`-R`) / `L` (IP link) |
| 36 | Raw-Connect モーダル (+ `httpForm`) | `RawConnectModal` (`a.rawModal`) + `httpForm` | `tui/rawforward.go:148-729`, `tui/httpform.go:31-127`, `tui/overlays.go:1242-1352` | Tasks タブで `t` |

#### Alt-Screen 外サブセッション (`a.termReleased`)
- **Interactive PTY Attach** (`interactiveExec`, `tui/interactive.go:427-452`, `tui/app.go:1830-1922`): `S` / `r`/`R`/`u`/`U`/`v`/`D` (Tasks) / Grid PTY ペインの `Enter`/`v` / cmdline `session new`・`session attach`。`Ctrl+]` でデタッチ、`Ctrl+D` / `exit` で終了。
- **External Editor Handover** (`editorExec`, `tui/fileedit.go:397-419`, `tui/app.go:1774-1819`): `FileEditModel` 内で `Ctrl+O` により `$EDITOR` へ一時委譲。

> **注 (z-order の不一致)**: `App.View()` (`tui/app.go:2486-2597`) の描画優先順は `appOverlays` (`tui/overlays.go:24-75`) のキー優先順と一致していない(例: `gitModal` は描画順では先頭だがキー順では 24 番目、`detail` は描画順では 8 番目だがキー順では 7 番目)。

---

## 2. コンテキスト別 全キーバインド一覧 と `docs/tui.md` の不一致

### 2.1 キー入力の処理優先順 (`App.updateKey`, `tui/app.go:2084-2164`)

1. **`appOverlays`** (開いている最上位オーバーレイがキーを完全消費 — **`Ctrl+C` もここで吸われる**)
2. **`Ctrl+C`**: TUI 終了 (`a.quit()`)
3. **`q`** (`focus != focusCmdline`): TUI 終了
4. **`?`** (`focus != focusCmdline`): `"keys"` `DetailPopup` を開く
5. **`Tab` / `Shift+Tab`**: フォーカス循環 (`shownTable() → Notify → CmdResult → Cmdline`) — **`focusCmdline` でも tab 補完ではなくフォーカス離脱として動く**
6. **`←` / `→`** (テーブルフォーカス時のみ): `Runners ↔ Tasks ↔ Schedules ↔ Credentials` 切替
7. **`dispatchMainKey`** (`tui/actions.go:25-51`, `tui/keys.go:381-479`): スコープ一致する最初のバインドを実行。他スコープのバインドに `OutsideHint` があれば `cmdresult` にヒント表示して消費(`F`, `G`, `!`)
8. **Cmdline 固有** (`focusCmdline`): `↑`/`↓` 履歴 (100 件)、`Enter` 実行
9. **フォーカス中ペインの `Update(msg)`**: `bubbles/table` (`↑`/`↓`/`j`/`k`/`PgUp`/`PgDn`/`g`/`G`)、`NotifyModel` (`↑`/`k`, `↓`/`j` + viewport)、`CmdResultModel` (viewport)、`textinput`

### 2.2 グローバルキー (`scopeGlobal` = `focusCmdline` 以外の全ペイン, `tui/keys.go:452-479`)

| キー | 動作 | 備考 |
|---|---|---|
| `Ctrl+C` / `q` | 終了 | `Ctrl+C` はオーバーレイ開時は無効、`q` は cmdline では文字入力 |
| `?` | キー一覧 (`DetailPopup`, title `"keys"`) | |
| `Tab` / `Shift+Tab` | フォーカス循環 | 4 ストップ (表示中テーブル / Notify / CmdResult / Cmdline) |
| `s` | One-shot 送信ポップアップ (`PopupModel`) | detached `session new --oneshot` |
| `S` | 新規デタッチ可能セッション (`onSession`) | PTY attach へ遷移 |
| `g` | ライブセッション Viewer Grid (`GridModel`) | フリート全体 |
| `C` | Connections モーダル (`ConnsModal`) | |
| `V` | Overview オーバーレイ (`OverviewModel`) | needs you / tasks / hosts / forwards / board |
| `O` | Agentboard モーダル (`BoardModal`) | |
| `T` | Tasks 一覧のフラット / 作成者ツリー切替 | どのペインからでも発火 |
| `h` | Low-bandwidth モード切替 | header に `low-bw` 表示 |
| `H` | 終了済みタスク表示切替 (最新 100 件 / 全件) | |
| `o` | フラット Tasks 並び順循環 (`created → activity → live → state → repo`) | ツリー表示時は無効 |
| `f` | Port-forward 一覧 (`ForwardsModal`) | |
| `K` | Runner keys & dial records (`RunnerKeysModal`) | |
| `M` | サーバー定義 Actions (`ActionsModal`) | |
| `e` | 実行中 Exec 一覧 (`ExecsModal`) | |
| `I` | Armed await-idle Watchers (`IdleWatchersModal`) | |
| `i` | Caps Audit (`CapsAuditModal`) | |
| `J` | Caps Requests (`CapsRequestsModel`) | header に `caps-req N (J)` 常時表示 |
| `Y` | Issues (`IssuesModel`) | |

### 2.3 タブ・ペイン別キー

全 4 テーブル共通 (`scopeTables`): `←`/`→` タブ切替、`d` 詳細ポップアップ、`↑`/`↓`/`j`/`k`/`PgUp`/`PgDn`/`g`/`G` 行移動。

- **Runners (`scopeRunners`)**:
  - `x`: Runner kick (`y`/`Y` 確認、`in_use` 時は force 再確認)
  - `l`: Runner プロセスログ (`HostLogModal`)
- **Tasks (`scopeTasks`)**:
  - `r` / `R`: 割当 runner で reattach / resume (`r` 会話継続・live event-stream は Chat を開く / `R` 新規会話)
  - `u` / `U`: 任意 runner で resume (`u` 会話継続 / `U` 新規会話)
  - `y`: cmdline に `session new --resume <id> --resume-conversation ...` をプリフィル(背景タスクは `BgFormModel`)
  - `v`: view-only attach
  - `c`: タスクキャンセル
  - `a`: 権限再付与ピッカー (`AuthorityPickerModel`, `PickerModeRegrant`)
  - `A`: 親タスク変更ピッカー (`AuthorityPickerModel`, `PickerModeParent`)
  - `w` / `W`: Watch ピッカー (`w` ここへ通知 / `W` operator 通知)
  - `X`: 進捗行クリア
  - `F`: File Picker (`FilePickerModel`) *(他ペインから押すと `OutsideHint`)*
  - `G`: Git モーダル (`GitModal`) *(他ペインから押すと `OutsideHint`)*
  - `p` / `P`: ローカル `-L` forward 開始 / 停止
  - `b` / `B`: リモート `-R` forward 開始 / 停止
  - `L`: IP link (tun) 開始
  - `t`: Raw-Connect モーダル (`RawConnectModal`)
  - `!`: Action 実行フォーム (`ActionRunFormModel`) *(他ペインから押すと `OutsideHint`)*
  - `z` / `Z`: サブツリー Grid (`z` 自身含む / `Z` 子孫のみ)
  - `N`: 新規バックグラウンドセッションフォーム (`BgFormModel`)
  - `E`: foreground / background 実行モード切替 (`BgFormModel`)
  - `D`: X11 接続 / 再開 / 再起動 (live 時は y/n 確認)
- **Schedules (`scopeSchedules`)**:
  - `n`: 今すぐ実行 (`schedule run`)
  - `N`: 新規 schedule (`BgFormModel`)
  - `E`: schedule 編集 (`BgFormModel`)
  - `x`: schedule 削除 (y/n 確認)
- **Credentials (`scopeCredentials`)**:
  - `N`: cmdline に `credential new --ttl ` プリフィル
  - `r`: cmdline に `credential rekey <id> --ttl ` プリフィル
  - `x`: credential 失効 (y/n 確認)
- **Notifications (`scopeNotify`)**: `↑`/`k`, `↓`/`j` 選択、`Enter` 全文を `DetailPopup` で開く、viewport スクロール (`PgUp`/`PgDn`/`f`/`b`/`u`/`d`/`Space`)
- **Command Result (`scopeCmdresult`)**: viewport スクロール (`↑`/`↓`/`j`/`k`/`PgUp`/`PgDn`/`f`/`b`/`u`/`d`/`Space`)
- **Command Line (`scopeCmdline`)**: `↑`/`↓` 履歴、`Enter` 実行、`Tab`/`Shift+Tab` フォーカス離脱、通常の `textinput` 編集キー

### 2.4 Command Line (`> `) 全コマンド (`tui/cmdline.go`, `tui/dispatch.go`)

Tab 補完なし。各コマンドは `-h` / `--help` でヘルプを `cmdresult` へ出力する。

- **画面 / TUI 制御**: `clear`, `quit` (`exit`), `help`, `refresh` (`sync`), `reconnect`, `trsf`, `diag [on|off]`, `repo <path>`, `display [<DISPLAY>]`
- **ビュー起動**: `overview`, `conns [--trsf [--runner ...] [--client ...] [--watch <dur>]]`, `grid [<mode/ids>]`
- **タスク / 通知 / 監視**: `cancel <task>`, `prune [<ids>|--before ...]`, `restore [--list|<ids>]`, `notify ...`, `await-progress [ls|kill]`
- **Session**: `session {new,ls,attach,kill,rename,mode}`, `session await-idle [ls|kill]`, `session stream {attach,turn,approve,answer,interrupt,finish}` *(注: `session stream requests` / `snapshot` は `tui/cmdline.go:52-55` で明示的に拒否)*
- **Caps / Authority**: `caps` (カタログ表示), `caps {set,set-parent,set-defaults,audit,reach,what-if,requests,approve,reject}`, `scope` (`caps set-defaults` の別名)
- **File / Git**: `file {ls,push,pull,mkdir,delete,edit,new}`, `git {log,diff,show,status,subrepos,file}`
- **Exec / Action**: `exec [ls|kill|tap]`, `action {new,edit,rm,ls}`
- **Forward / SSH Gateway / Workspace**: `forward {ls,kill,tap}`, `ssh-gateway {start,stop,status}`, `workspace {save,rm,ls,show,apply,detach}`, `workspace forward {add,rm}`
- **Server / Runner**: `server {dial-runner,log}`, `runner {enroll,keys,unenroll,kick,log}`, `runner dial {add,ls,rm}`
- **Record / Transcript**: `record {ls,get,rm,keep,on,off}`, `transcript {ls,get}`
- **Schedule / Issue / Credential**: `schedule {new,edit,run,rm,ls,show}`, `issue {new,edit,propose,decide,close,reopen,rm,ls,show}`, `credential {new,rekey,ls,revoke}`

### 2.5 モーダル・オーバーレイ別キー一覧

| モーダル / オーバーレイ | キーバインド (コード実態) |
|---|---|
| インライン確認 (`schedDelete`, `credRevoke`, `kickAsk`, `x11Restart`, `issueRm`) | `y`/`Y` 確定、それ以外の全キーでキャンセル |
| `DetailPopup` | `Esc` 閉じる、`t` `RecordKeepForm` (記録あり時)、`s` transcript 一覧 (task 詳細時)、viewport スクロール (`Space`/`f`/`b`/`d`/`u`/`j`/`k`/`↑`/`↓`/`PgUp`/`PgDn`) |
| `RecordKeepForm` | `Esc` 閉じる、`↑`/`↓` run 切替、`Enter` 送信、その他 `textinput` |
| `OverviewModel` | `Esc` 閉じる、`↑`/`k`・`↓`/`j` 選択、`Enter` 閉じて対象へジャンプ (Tasks/Runners/Forwards/Board) |
| `GridModel` | **Nav**: `Esc`/`q` 閉じる、`i` 入力モード、`Enter` 操作 attach (Stream は Chat)、`v` 閲覧 attach、`x` ペイン消去、`E` run mode、`[`/`]` ページ、`←`/`h`/`→`/`l`/`↑`/`k`/`↓`/`j` 移動、`H`/`L`/`K`/`J` 並替、`Shift+矢印` パン、`0` スクロールリセット。<br>**Input**: `Ctrl+]` Nav へ戻る、その他は選択ペインへ転送 |
| `ChatModel` / `StreamPane` (`streamDriver`) | `Ctrl+]` 閉じる、`PgUp`/`PgDn` スクロール、`Esc` サブ編集終了または **interrupt 送信**、`Ctrl+X` interrupt、`Ctrl+D` finish、`Enter` 送信/確定。<br>承認待ち: `a` allow、`d` deny 理由、`1`-`9` suggestion。<br>質問待ち: `Tab`/`Shift+Tab` 質問切替、`1`-`9` 選択肢、`o` other、`r` reply、`d` deny、`Enter` 送信 |
| `TapView` | `Esc` 閉じる、`G` follow 再有効化+末尾、`j`/`k`/`↑`/`↓`/`PgUp`/`PgDn`/`g`/`Home`/`End` スクロール |
| `PopupModel` (one-shot) | `Esc` キャンセル、`Ctrl+J` 送信、`Tab` repo 循環、`Shift+Tab` host 循環、`Ctrl+A` agent 循環、`Ctrl+E` フォーカス循環 (`prompt→args→resume`)、`Ctrl+R` 会話継続トグル |
| `BgFormModel` | `Esc` 閉じる、`Tab`/`Shift+Tab` 項目移動、`Enter` (`authority:` 行で `AuthorityPickerModel`)、`Ctrl+J` 送信 |
| `AuthorityPickerModel` | `Esc` 閉じる、`↑`/`k`・`↓`/`j` 移動、`Enter` 適用。非 parent モード: `Space` トグル/循環、`v` vis-id、`A`/`N` 全 ON/OFF、`o`/`x` override 追加/削除、`0`-`9`/`-`/`,`/`Backspace` 上限・ポート入力 |
| `IssuesModel` | `Esc`/`q` 閉じる、`N` 新規、`E` 編集、`p` 提案、`Enter` 決定 (`IssueFormModel`)、`d` 詳細、`s` state フィルタ循環 (`all→open→running→closed`)、`c` close、`r` reopen、`x` 削除確認、table 移動 |
| `IssueFormModel` | `Esc` 閉じる、`Tab`/`↓`・`Shift+Tab`/`↑` 行移動、`Enter` (`authority` 行でピッカー / `[ submit ]` で送信 / テキスト行で次行)、選択行で `←`/`→`/`Space` |
| `CapsRequestsModel` | `Esc`/`q` 閉じる、`a` 選択 bit 承認、`A` 選択タスク全 pending 承認、`x` 却下、`d` 詳細、table 移動 |
| `CapsAuditModal` | `Esc`/`q` 閉じる、`↑`/`k`・`↓`/`j` 移動、`Enter` 展開またはタスクのツリー行へジャンプ、`t` ツリーで対象 bit 保有者をマーク、`a` 終了済含むトグル、`e` 空 bit 含むトグル |
| `BoardModal` | **Topics**: `Esc` 閉じる、`Enter` 開く、`o` 名前指定で開く、`c` chains、`s` subscribers、`p` wake、`t`/`T` retain/解除、`F` flush、`A` archive、`v` archives、`r` 更新、`x` topic purge。<br>**Messages**: `Esc` 戻る、`↑`/`↓` 選択、`m` 新規、`a` 返信、`p`/`t`/`T`/`F`/`A`/`v`、`O` 古い履歴、`w` retract、`X` purge、`r` 更新 (archive 時は読取専用)。<br>**Subscribers**: `Esc`、`S`/`J`/`U`/`L` subscribe/join/unsub/leave、`x` contact 忘却、`s` 更新。<br>**Chains**: `Esc`、`Enter` (一覧)、`c` 更新、`a` 返信、`w` retract、`X` purge。<br>**Archives**: `Esc`、`Enter` 開く、`r`/`v` 更新、`x` 削除。<br>**Compose**: `Esc`、`Tab` wake、`Ctrl+R` reply-to、`Ctrl+T` keep、`Enter` 送信 |
| `GitModal` | `Esc` 閉じる、`↑`/`↓` 行選択、`Enter` 表示/subrepo 進入、`o` ファイル全体切替、`r` 更新、`s` status、`Backspace` subrepo 離脱、`m` `--submodule`、`B` baseline 設定、`n`/`N` 次/前ファイルヘッダ、viewport スクロール |
| `FilePickerModel` | **Remote**: `Esc` 閉じる、`↑`/`k`・`↓`/`j`、`Enter`/`→`/`l` 進入、`Backspace`/`←`/`h` 親、`r` 更新、`e` 編集、`n` 新規、`u` push、`g` pull、`G` git diff、`d` 削除、`D` `rm -rf`、`+` mkdir。<br>**Push/Pull 入力**: `Tab` ローカルブラウザ切替、`Esc`、`Enter`。<br>**ローカルブラウザ**: `Tab` 入力へ戻る、`.` カレント確定、`d`/`D` ローカル削除、移動キー同様 |
| `FileEditModel` | `Esc` キャンセル、`Ctrl+J` 保存 (競合時は 2 回目で強制上書)、`Ctrl+O` 外部 `$EDITOR`、`Shift+Tab` 本文↔ファイル名、`Tab` (名前欄で切替 / 本文で `\t`)、カーソル移動 (`Home`/`Ctrl+A`, `End`/`Ctrl+E`, `PgUp`/`PgDn`) |
| `ConnsModal` | `Esc` 閉じる、`t` trsf 切替、trsf 中 `Enter` 選択 peer へ切替 / `s` server へ戻す、table 移動 |
| `ForwardsModal` | `Esc` 閉じる、`x` kill (y/n)、`w` workspace keep トグル、`t` tap、`r` 更新、table 移動 |
| `ExecsModal` | `Esc` 閉じる、`x` kill (y/n)、`t` tap、table 移動 |
| `IdleWatchersModal` | `Esc` 閉じる、`x` kill (y/n)、table 移動 |
| `ActionsModal` + `ActionFormModel` | **List**: `Esc`、`↑`/`↓`、`n` 新規、`e`/`Enter` 編集、`x` 削除 (y/n)、`r` 更新。<br>**Form**: `Esc` 戻る、`↑`/`Shift+Tab`・`↓`/`Tab`、`Ctrl+D` 項目削除、`←`/`→`/`Space` 種別切替、`Enter` 追加/保存 |
| `ActionRunFormModel` | `Esc` 閉じる、`↑`/`Shift+Tab`・`↓`/`Tab`、`←`/`→` action/choice 切替、`Enter` (`[ run ]`) |
| `RunnerKeysModal` | **List**: `Esc`、`↑`/`↓`、`x` unenroll/削除 (y/n + force)、`n` enroll、`a` dial add、`o` dial once、`r` 更新。<br>**Forms**: `Esc` 戻る、`↑`/`Shift+Tab`・`↓`/`Tab`、`Space`/`←`/`→` 選択、`Enter` 送信 |
| `HostLogModal` | `Esc`/`q` 閉じる、`j`/`k`/`↑`/`↓`、`PgDn`/`Ctrl+D`・`PgUp`/`Ctrl+U`、`g`/`G` 先頭/末尾、`r` 更新、`s` server log 切替 |
| `WorkspacePickerModel` | `Esc`、`↑`/`k`・`↓`/`j`、`Space` 含める、`r` resume、`u` runner、`g` grid、`s` ssh-gateway、`f` forward 編集、`a`/`n` 全選択/解除、`Enter` 保存 |
| `RunnerPickerModel` | `Esc` 戻る/キャンセル、`j`/`k`/`↑`/`↓` + `Enter`、または `1`-`9` |
| `ForwardPicker` | `Esc` キャンセル、`1`-`9` 選択停止 |
| `WatchPicker` | `Esc` キャンセル、`↑`/`↓` + `Enter`、または `1`-`5` |
| `PortForwardModal` | `Esc` キャンセル、`Tab` keep トグル、`Enter` 開始 |
| `RawConnectModal` + `httpForm` | **List**: `Esc` 隠す (接続維持)、`Enter` 開く、`n` 新規、`Ctrl+X` 切断削除。<br>**New**: `Esc`、`Enter`。<br>**View**: `Esc` 一覧へ、`Ctrl+X` 切断削除、`Ctrl+T` HTTP フォーム切替、`↑`/`↓`/`PgUp`/`PgDn` スクロール、raw 時 `Ctrl+R` hex / `Ctrl+O` 改行 / `Enter` 送信、HTTP 時 `Tab` 次欄 / `←`/`→` method (**入力欄でも横取り**) / `Enter` 送信 |

### 2.6 `docs/tui.md` とコードの不一致一覧

#### (A) 記述が誤っている・古い箇所
1. **`docs/tui.md:164-166` (`caps NAMES` / `scope SPEC`)**: 文書は「`caps NAMES` / `scope SPEC` でセッション既定権限を設定し、引数なしでピッカーが開く」と書くが、実コードでは `caps` はカタログ表示のみでピッカーを開かず(`tui/dispatch.go:1001`)、設定コマンドは `caps set-defaults` (別名 `scope`) かつ位置引数ではなくフラグ (`--caps`, `--scope` 等) を取る(`tui/dispatch.go:1090`)。*(tmux 実機でも確認済み)*
2. **`docs/tui.md:65-67` (Schedule 編集とフォーム項目)**: 文書は「編集は cmdline の `schedule edit`」「フォームに `one-shot` と `stream` がある」と書くが、実コードでは Schedules タブの `E` でフォーム編集でき(`tui/schedules.go:378`)、項目は単一の `kind` (`interactive|oneshot|stream`) + `agent`/`agent args`/`authority:` に統合されている(`tui/bgform.go:228-261`)。
3. **`docs/tui.md:74-75` (Issue 決定時の権限)**: 文書は「`a` ピッカーが持つセッション既定権限で起動する」と書くが、`a` は選択タスクの **re-grant** ピッカーであり(`tui/actions.go:588`)、Issue 決定フォームには専用の `authority` 行 (`Enter` → `PickerModeIssue`) がある(`tui/issueform.go:661`)。
4. **`docs/tui.md:83-84` (Issue フォームの拒否時挙動)**: 文書は「拒否されてもフォームが開いたまま理由が出る」と書くが、`inIssueForm` (`tui/issueform.go:680-691`) はクライアント側検証 (`Check()`) のみフォーム内に留め、送信直後に `f.Close()` するためサーバー側拒否は `cmdresult` に落ちる。
5. **`docs/tui.md:53` (フッター表記)**: `? help · q quit` とあるが実コードは `? keys · q quit` (`tui/keys.go:525`)。
6. **`docs/tui.md:153` (`conns --trsf`)**: `--client CID` フラグおよび trsf 内での `Enter` (runner/client 切替)・`s` (server 復帰) が抜けている。
7. **補足 — アプリ内 `?` ヘルプ自身のドリフト (`tui/keys.go:472`)**: `i caps audit` の説明に `enter expands / opens re-grant` とあるが、実コード (`tui/overlays.go:1380-1388`) は re-grant を開かず Tasks ツリーの該当行へジャンプする。また `tui/overlays.go:411, 1238-1239` のコメントや `tui/app.go:2107, 2318` ("the three tables") も実コードと乖離している。

#### (B) コードにあるが `docs/tui.md` から欠落している画面・キー・コマンド
- **未記載のモーダル/フォーム**: `ActionsModal` (`M`), `ActionRunFormModel` (`!`), `RunnerKeysModal` (`K`), `HostLogModal` (`l` / `server log` / `runner log`), `BoardModal` (`O`) の詳細, `ForwardsModal` (`f`), `PortForwardModal` (`p`/`b`/`L`), `ForwardPicker` (`P`/`B`), `RawConnectModal` (`t`) + `httpForm`, `BgFormModel` (`N` on Tasks / `E` on Tasks & Schedules), `RunnerPickerModel`, `WorkspacePickerModel`, `RecordKeepForm` (`t` in Detail), `FileEditModel` (`e`/`n` in FilePicker)
- **未記載のメインキー**: Global `M`, `K`, `O`, `f`, `h` (low-bw); Tasks `u`/`U`, `v`, `A`, `p`/`P`, `b`/`B`, `L`, `t`, `!`, `E`; Runners `x`, `l`; Schedules `E`
- **未記載の cmdline コマンド**: `action {new,edit,rm,ls}`, `caps set-defaults`, `file {mkdir,edit,new}`, `session {mode,rename}`, `session stream {turn,interrupt,finish,approve,answer}`, `notify`, `restore`, `refresh`/`sync`, `reconnect`, `trsf`, `diag`, `exit`

---

## 3. 主要 14 オペレータ作業の現行 TUI 手順 (キー入力数と遷移画面)

前提: 起動直後 (`focusTasks`) からの手順。

| # | 作業 | 現行 TUI のキー入力・遷移画面 | 特徴 / 課題 |
|---:|---|---|---|
| 1 | **start** (タスク起動) | **対話**: `S` → (複数候補時 `RunnerPicker`) → PTY attach。<br>**one-shot**: `s` → `PopupModel` で入力 → `Ctrl+J`。<br>**bg**: `N` (Tasks) → `BgFormModel` → `Ctrl+J`。<br>**event-stream / 詳細オプション**: `Tab`×3 → `session new ...` → `Enter` | 起動手段が `S` / `s` / `N` / cmdline の 4 系統に分散。event-stream はキー直結がない |
| 2 | **find** (タスク検索・絞り込み) | **検索欄なし**。Tasks で `↑`/`↓`/`j`/`k` 目視、または `o` (並替循環 0–4 回) / `T` (ツリー切替) / `H` (100 件↔全件) / `V` (`OverviewModel` → `↑`/`↓` → `Enter`)、または `Tab`×3 → `session ls` | キーワード検索・ID プレフィックス検索・状態フィルタチップが存在しない |
| 3 | **resume** (再開) | Tasks で行選択 → `r` (割当 runner・会話継続) / `R` (割当・新規) / `u` (任意・継続) / `U` (任意・新規) / `y` (cmdline プリフィル → 編集 → `Enter`)。bg タスクは `r` 等で `BgFormModel` → `Ctrl+J` | 5 キー (`r/R/u/U/y`) に分岐。割当 runner 満杯時の自動フォールバックなし |
| 4 | **cancel** (キャンセル) | Tasks で行選択 → `c` (確認なし即時送信)、または `Tab`×3 → `cancel <id>` → `Enter` | 破壊操作だが確認なし(対照的に `x` 系は全て y/n 確認あり) |
| 5 | **watch live** (ライブ監視) | **単体 attach**: Tasks → `r` (操作, `Ctrl+]` 離脱) または `v` (閲覧専用)。event-stream は `r` → `ChatModel` (`Ctrl+]` 離脱)。<br>**複数監視**: `g` (全体 Grid) または `z`/`Z` (サブツリー Grid) → `i` で入力、`Ctrl+]` で Nav、`Esc`/`q` で閉じる。<br>**アラート予約**: `w`/`W` → `WatchPicker` (`1`–`5`)、確認は `I` (`IdleWatchersModal`) | 単体 PTY・Stream Chat・Grid・Watch が 4 系統に分離。離脱キーも `Ctrl+]` と `Esc` が混在 |
| 6 | **board** (Agentboard) | `O` → `BoardModal` (`boardTopics`) → `↑`/`↓` + `Enter` (`boardMessages`) → `m`/`a` で投稿/返信 → `Enter` (`Esc`×2 で戻る)。`c` chains / `s` subscribers / `v` archives | 1 モーダル内に 6 モード + 4 インライン編集が詰め込まれ、キーが 15 種以上 |
| 7 | **answer an issue** (Issue 対応) | `Y` → `IssuesModel` → (`s` で `open` 絞り込み) → `↑`/`↓` → (`d` で本文閲覧 → `Esc`) → `Enter` → `IssueFormModel` (decide: proposal 選択 / text / deliver / authority) → `[ submit ]` で `Enter` → `Esc` | 常にトップから `Y` で開くモーダル。`d` と `Enter` を往復して本文と決定画面を行き来する |
| 8 | **grant caps** (権限付与) | **既存タスク再付与**: Tasks で行選択 → `a` → `AuthorityPickerModel` (`Space` / `o` / `v` 等) → `Enter`。<br>**既定権限変更**: `Tab`×3 → `scope` → `Enter` → `AuthorityPickerModel` → `Enter`。<br>**棚卸し**: `i` → `CapsAuditModal` | プリセットがなく 37 個の個別 bit を直接トグルする形式。既定権限変更にはショートカットキーなし |
| 9 | **review a caps request** (権限申請審査) | header の `caps-req N (J)` を確認 → `J` → `CapsRequestsModel` → (`d` で理由全文確認 → `Esc`) → `a` (1 bit 承認) / `A` (タスク全承認) / `x` (却下) → `Esc` | 単一モーダルで完結し高速。ただし 80 桁では理由全文が切れるため `d` 往復が必要 |
| 10 | **restore** (削除済みタスク復元) | **UI なし (cmdline 専用)**。`Tab`×3 → `restore --list` → `Enter` → `CmdResult` で ID を確認 (`Shift+Tab` でスクロール可) → `restore <id>` → `Enter` | キーバインドもモーダルも存在しない (`prune` も同様) |
| 11 | **runner check** (Runner 状態・接続・ログ確認) | **Runner 一覧/詳細/ログ**: `←` (Runners タブ) → `d` (詳細) / `l` (`HostLogModal`, 内で `s` で server log) / `x` (kick)。<br>**接続・輻輳**: `C` (`ConnsModal`, 内で `t` で trsf)。<br>**Forward / Exec**: `f` / `e` | Runners タブ・`HostLogModal`・`ConnsModal`・`ForwardsModal`・`ExecsModal` の 5 箇所に分散 |
| 12 | **rekey** (鍵更新 / Runner 鍵) | **Credential rekey**: `→`×2 (Credentials タブ) → 行選択 → `r` (cmdline に `credential rekey <id> --ttl ` プリフィル) → TTL 入力 → `Enter` → `CmdResult` に秘密鍵 1 回表示。<br>**Runner 登録鍵**: `K` → `RunnerKeysModal` (`n` enroll / `x` unenroll / `a` dial add / `o` dial once) | `Credentials` タブ (credential rekey) と `K` モーダル (runner keys) に分離 |
| 13 | **schedule** (スケジュール管理) | `→` (Schedules タブ) → `N` (新規 `BgFormModel` → `Ctrl+J`) / `E` (編集) / `n` (即時実行) / `x` + `y` (削除) / `d` (履歴・待機統計) | 4 タブの 1 つとして独立しており操作はまとまっている |
| 14 | **git state** (Git 状態確認) | Tasks で行選択 → `G` → `GitModal` (`↑`/`↓` + `Enter` で status / diff / commit 表示、`o` 全体、`s` status、`m` submodule、`B` baseline、`n`/`N` ファイル移動) → `Esc`。または `FilePicker` (`F`) 内で `G` | Tasks タブにフォーカスがないと `G` は `OutsideHint` のみで開けない |

---

## 4. WebUI Next (`webui/static/next/` と設計書) との比較

WebUI Next (`docs/superpowers/specs/2026-12-09-webui-next-ia-design.md` + `2026-12-10-caps-request-design.md` + `webui/static/next/`) は **18 ビュー** を **タスク中心 + 管理 (`管理`) + データ (`データ`) + ヘッダ常設コマンド (`›_`)** に再編成している。狭幅ボトムナビは `タスク / 通知 / Issues / Board / その他` (`kernel/views.js:44-49`、設計書当初の `コマンド` 枠を 2026-12-10 に `Issues` へ差し替え)、広幅サイドバーはトップ群 (`タスク / 端末 / 通知 / Board`) + `管理` (`Schedules / Issues / Credentials / Actions / Runners / 権限`) + `データ` (`ファイル / Git / 接続`)。

### 4.1 14 作業の WebUI Next 経路と TUI との名前・グルーピング差

| # | 作業 | WebUI Next (`webui/static/next/`) での経路・ラベル | TUI との主な名称・グルーピング差 |
|---:|---|---|---|
| 1 | **start** | `タスク` → `[＋ 新規]` → `新規作成` (`#v=compose`, タブ `session \| schedule \| issue`) で種別 (`interactive`/`one-shot`/`event-stream`)・実行 (`foreground`/`background`)・折りたたみ `権限` を 1 画面に統合 | TUI は `S`/`s`/`N`/cmdline と 4 分割。WebUI は「新規作成 (`compose`)」に `session`/`schedule`/`issue` まで集約 |
| 2 | **find** | `タスク` ツールバー: `検索 / id(空白区切りで AND)`、状態チップ (`needs you / Active / Finished / All`)、`[一覧\|🌳 ツリー]`、`並び: 状態ごと` 既定、自動再ソート抑止 (`▲ 並べ直す`)、下部履歴上限トグル | TUI には検索も状態チップもない。既定順も TUI は `created`、WebUI は `state` (needs you 先頭) |
| 3 | **resume** | `詳細` (`#v=task/<id>`): 終了済 foreground は 2 つの自動ルーティング主ボタン (`▶ 会話を継いで再開 → <target>`, `▶ 新しく再開 → <target>`)。明示 4 種 + `Agent:` + `▶ Resume…` は `再開` カテゴリに格納 | TUI は 5 キー (`r/R/u/U/y`) が横並び露出。WebUI はよく使う 2 択を主操作、詳細をカテゴリ折りたたみ |
| 4 | **cancel** | `詳細` → 最下段 `危険` カテゴリ → `[✕ Cancel]` → 確認ダイアログ | TUI は Tasks で `c` 確認なし即時発火。WebUI は誤爆防止のため主操作から外し確認必須 |
| 5 | **watch live** | ライブ PTY 主操作 `[🔍 プレビュー]` (full overlay)、ライブ Stream 主操作 `[💬 チャット]`、`見る` → `[↪ Reattach]` (`#v=terminal`、接続中はヘッダに `[⌨ <id8>]` チップ)、`[▦ グリッド]`、主操作 `[🔔 知らせる…]` (監視中一覧は `通知` 内 `見張り中 (N)` タブ) | TUI は `r`/`v`/`g`/`z`/`w`/`I` と独立モーダル群。WebUI は「端末 (`terminal`)」を独立ビュー化し、`見張り中` を `通知` へ統合(注: 実装では `接続` セクション 4 にも重複残存) |
| 6 | **board** | トップナビ `💬 Board` (`#v=board`): `Topics \| Chains \| 🗄 Archives`、`購読者 (N)`、`⋯ 運用` ダイアログ | TUI は `O` モーダル (フッターから隠れがち)。WebUI はトップレベル画面に昇格 |
| 7 | **answer an issue** | 狭幅ボトムナビ `⚑ Issues` / 広幅 `管理` → `⚑ Issues` (またはタスク詳細 `紐づき` → `[⚑ Issue]`)。一覧+検索+チップ、詳細内で本文と `DecideForm` (`実行する task` 再開選択・`deliver`・`agent args`・`権限`) を同一画面に表示 | TUI は `Y` モーダル → `d` (本文) と `Enter` (決定フォーム) が別モーダル。WebUI は詳細と決定を 1 画面化 |
| 8 | **grant caps** | 既存タスク: `詳細` → `権限` → `[🔑 caps/scope 再付与…]` / `[🔮 プレビュー]` / `[🎯 到達範囲を見る]`。<br>既定権限・棚卸し: `管理` → `🛡 権限` (`#v=perms`)。<br>`AuthorityBlock` は **4 つの目的プリセット** (`見るだけ` / `作業する` / `子を管理する` / `issue を見張る`) → 結果表示 → 折りたたみ `個別に選ぶ (37)` | TUI は `a` (再付与)・`i` (棚卸し)・cmdline `scope` (既定) に分散しプリセットなし。WebUI は `権限` 画面に集約し目的ベース UI を導入 |
| 9 | **review a caps request** | `管理` → `🛡 権限` 最上段カード `caps request (N pending)` (`[✓ 全部承認]` / `[✓ 承認]` / `[✕ 却下]`、理由をカード内に直接表示) | TUI は独立モーダル `J` (header に `caps-req N (J)` バッジ)。WebUI は `権限` 画面の 1 枚目に統合 |
| 10 | **restore** | `タスク` ツールバー `[🗑 削除済み]` → `RestoreDialog` (検索+各行 `[復元]`)。隣に `[🧹 整理]` (`PruneDialog`) | TUI は cmdline 専用で UI ゼロ。WebUI はタスク一覧ツールバーに直結 |
| 11 | **runner check** | `管理` → `🖥 Runners` (`接続中 (N)` カードに `[📜 Log]`/`[⏏ Kick]`、セクションヘッダに `[📜 Server log]`、`dial (N)` も同画面) + `データ` → `🔌 接続` (トポロジ・接続一覧・trsf・Forwards/Execs/Watchers・Raw TCP/HTTP の 5 段) | TUI は Runners タブ + `l` + `K` + `C` + `f` + `e` + `I` + `t` と 8 箇所に分散。WebUI は `Runners` と `接続` の 2 画面に集約 |
| 12 | **rekey** | **Runner 鍵**: `管理` → `🖥 Runners` 内 `登録鍵 (N)` (`[＋ Enroll]` / `[✕ Unenroll]`)。<br>**Credential rekey**: `管理` → `🔑 Credentials` または Credential タスク詳細主操作 `[⟳ Re-key…]` → フォーム → 1 回限りの秘密表示画面 (`Copy`/`Download`) | TUI は Runner 鍵が `K` モーダルで Runners タブと分離。WebUI は `Runners` 画面に Runner・登録鍵・dial を統合 |
| 13 | **schedule** | `管理` → `⏱ Schedules` (一覧・詳細・`[▶ Run now]`・`[🗑 Delete]`)。作成・編集は `[＋ 新規]`/`[✎ Edit]` から `新規作成` (`#v=compose/schedule`) へ遷移 | TUI はトップ 4 タブの 1 つ。WebUI はトップから外し `管理` グループへ移動(作成フォームは `compose` に統合) |
| 14 | **git state** | タスク詳細 `worktree` → `[⎇ Git]`、または `データ` → `⎇ Git` (`対象 task` セレクトで終了済タスクも選択可)、または `ファイル` 行から遷移 | TUI は Tasks タブ専用キー `G` (または `FilePicker` の `G`)。WebUI は独立ビューとして他画面からも開ける |

### 4.2 グルーピング構造の根本的な違い

- **現行 TUI の 1 階層目**: `Runners / Tasks / Schedules / Credentials` の 4 タブ + 常時表示の `Notify` / `CmdResult` / `Cmdline` + 残り約 20 機能が全てフラットなグローバル単キー (`V`, `Y`, `J`, `O`, `C`, `K`, `M`, `f`, `e`, `I`, `i`, `g`, `s`, `S`) のモーダル。
- **WebUI Next の 1 階層目**: 日常高頻度の **トップ群 (`タスク / 通知 / Issues or 端末 / Board`)** と、低頻度・管理系の **`管理` (`Schedules / Issues / Credentials / Actions / Runners / 権限`)**、タスク横断の **`データ` (`ファイル / Git / 接続`)**、常設の **`コマンド (›_)`** に階層化。`Schedules` と `Credentials` と `Runners` はトップタブから `管理` へ降格され、代わりに `タスク` 詳細が 9 カテゴリ (`見る / 実行状態 / 再開 / 記録 / worktree / 権限 / 関係と名前 / 紐づき / 危険`) のハブになっている。

---

## 5. 衝突・二重意味のあるキーと名称の一覧

### 5.1 構造的なキー衝突・挙動不整合

| キー / 概念 | 衝突・二重意味の実態 | 該当箇所 |
|---|---|---|
| **`Ctrl+C`** | メイン画面では即終了するが、`appOverlays` が先に処理されるため **何らかのモーダルが開いていると終了できない**(無反応またはオーバーレイに吸収) | `tui/app.go:2085-2093` |
| **`Esc`** | ほぼ全モーダルで「閉じる/戻る」だが、`ChatModel` / `StreamPane` では **エージェントへの interrupt 送信**(`Ctrl+]` が離脱)、`RawConnectModal` では **接続維持のまま隠す** | `tui/streamdriver.go:502`, `tui/overlays.go:1242` |
| **`q`** | メイン画面では **TUI 終了**、`GridModel`・`CapsAuditModal`・`IssuesModel`・`CapsRequestsModel`・`HostLogModal` では **モーダルを閉じる**、その他 20 以上のモーダルでは **無反応** | `tui/app.go:2094`, 各モーダル |
| **`Tab`** | メイン画面では常にペイン移動(`focusCmdline` でも補完ではなく離脱)、フォーム系では項目移動、`FilePicker` では入力↔ローカルブラウザ切替、`FileEdit` 本文では `\t` 挿入、`BoardCompose` では wake トグル | `tui/app.go:2100`, 各モーダル |
| **`←`/`→` (`httpForm`)** | `RawConnectModal` の HTTP フォームでは `path`/`headers`/`body` 入力中でも `←`/`→` が HTTP メソッド循環に横取りされ、テキスト内カーソル移動ができない | `tui/overlays.go:1310` |

### 5.2 多重割り当てされているアルファベットキー

| キー | コンテキストごとの意味 |
|---|---|
| **`r` / `R`** | Tasks: 割当 runner 再開 (`r` 継続 / `R` 新規) / Credentials: `credential rekey` プリフィル / Forwards・Board・Git・FilePicker・Actions・RunnerKeys・HostLog: リフレッシュ / Issues: reopen / WorkspacePicker: resume 循環 / Chat 質問: reply |
| **`x` / `X`** | Runners: kick / Schedules: 削除 / Credentials: 失効 / Issues: 削除 / CapsRequests: 却下 / Forwards・Execs・Watchers: kill / Actions・RunnerKeys: 削除・unenroll / Board: purge topic・contact 忘却・archive 削除 (`X` は msg/thread purge) / Grid: ペイン消去 / AuthorityPicker: override 削除 / Tasks `X`: 進捗クリア *(注: FilePicker 削除は `d`/`D`、RawConnect 切断は `Ctrl+X` で規則から外れる)* |
| **`t` / `T`** | Tasks: Raw-Connect / Detail: Record keep / Conns: trsf 切替 / Forwards・Execs: tap / Board: retain (`T` 解除) / CapsAudit: ツリーで bit マーク / Global `T`: タスクツリー切替 |
| **`s` / `S`** | Global: one-shot (`S`: 新規セッション) / Detail: transcript 一覧 / Conns(trsf): server へ戻す / HostLog: server log 切替 / Board: subscribers (`S`: subscribe task) / Git: status / Issues: state フィルタ循環 / WorkspacePicker: ssh-gateway 循環 |
| **`d` / `D`** | 全テーブル・Issues・CapsRequests: 詳細ポップアップ / Tasks `D`: X11 / FilePicker: ファイル削除 (`D`: `rm -rf`) / Chat: deny / Detail・Git viewport: 半ページ下スクロール |
| **`o` / `O`** | Global: タスク並替 (`O`: Board) / Board: 名前で topic 開く (`O`: 古い履歴読込) / Git: ファイル全体表示 / RunnerKeys: dial once / AuthorityPicker: override 追加 / Chat 質問: other |
| **`a` / `A`** | Tasks: re-grant (`A`: 親変更) / CapsRequests: 1 bit 承認 (`A`: 全承認) / CapsAudit: 終了済含む / Board: 返信 (`A`: archive) / RunnerKeys: dial add / AuthorityPicker `A`: 全 cap ON / WorkspacePicker: 全選択 / Chat 承認: allow |
| **`e` / `E`** | Global: Execs 一覧 / Tasks `E`: run mode 切替 / Schedules `E`: schedule 編集 / Issues `E`: issue 編集 / Actions: action 編集 / FilePicker: ファイル編集 / CapsAudit: 空 bit 含む |
| **`n` / `N`** | Tasks `N`: 新規 bg / Schedules: 即時実行 (`N`: 新規) / Credentials `N`: 新規 / Issues `N`: 新規 / Actions・RunnerKeys・FilePicker・RawConnect: 新規 / Git: 次ファイル (`N`: 前ファイル) / AuthorityPicker `N`: 全 cap OFF / WorkspacePicker: 全解除 |
| **`g` / `G`** | Global: Grid / Tasks `G`: Git / FilePicker: pull (`G`: git diff) / TapView・HostLog・table: 先頭 (`G`: 末尾/follow) / WorkspacePicker: grid 循環 |
| **`w` / `W`** | Tasks: watch (`W`: operator 通知) / Forwards: workspace keep / Board: retract |
| **`p` / `P`** | Tasks: local forward 開始 (`P`: 停止) / Issues: propose / Board: wake |
| **`Ctrl+A` / `Ctrl+E`** | `PopupModel`: agent 循環 / フォーカス循環、`FileEditModel`: 行頭 / 行末移動 |

### 5.3 名称・グルーピングの二重意味

- **`rekey` vs `Runner keys`**: TUI では Credentials タブの `r` が「credential の鍵再発行」、グローバル `K` が「Runner の登録鍵 + dial レコード管理」。名前が近いが全く別系統の画面に分かれている。
- **`watch` vs `watchers` (`w`/`W` vs `I`)**: タスク監視の予約 (`w`/`W`, `WatchPicker`) は Tasks タブ、予約済みの確認・解除 (`I`, `IdleWatchersModal`) は独立グローバルモーダル(WebUI Next では `通知` の `見張り中` タブへ統合)。
- **`caps` / `scope` / `re-grant` / `caps audit` / `caps requests`**: 権限に関する概念が `a` (re-grant), `i` (caps audit), `J` (caps requests), cmdline `scope` / `caps set-defaults` (既定権限), cmdline `caps` (カタログ) の 5 系統に散らばり、用語も不統一(WebUI Next はすべて `権限` へ集約)。
- **破壊操作のキー名・確認有無**: `c` (cancel, 確認なし)、`x` (delete/revoke/kick/kill/reject/unenroll/purge, 確認あり/なし混在)、`d`/`D` (FilePicker 削除, 確認あり)、`Ctrl+X` (RawConnect 切断, 確認なし)。
- **大文字・小文字の関連が破綻している対**: `i` (caps audit) vs `I` (watchers)、`o` (task order) vs `O` (board)、`s` (one-shot) vs `S` (interactive)、`f` (forwards) vs `F` (files)、`g` (grid) vs `G` (git)、`e` (execs) vs `E` (run mode / edit)、`y` (resume edit) vs `Y` (issues)、`c` (cancel) vs `C` (conns)、`a` (re-grant) vs `A` (set parent)、`l` (host log) vs `L` (ip link)。関連する対 (`r`/`R`, `u`/`U`, `p`/`P`, `b`/`B`, `w`/`W`, `z`/`Z`) と無関係な対が混在している。

---

## 6. 次期 TUI 情報設計の候補構造 (3 案・選定なし)

以下は `80x24` 制約・キーボード専用操作・発見性 (discoverability) の観点から整理した 3 つの候補構造であり、ここでは選定を行わない。

### 候補 A: WebUI Next 整合・階層ナビゲーション型 (トップ画面切替 + アクションドロワー)

WebUI Next の情報設計 (`Tasks / Notify / Issues / Board` + `Manage` + `Data` + `Command`) を TUI にそのまま対応させる構造。

- **画面構成**:
  - 1 行目: ヘッダ (接続・principal・`needs you` / `caps-req` バッジ)
  - 2 行目: トップナビ (`1:Tasks 2:Notify 3:Issues 4:Board 5:Manage 6:Data`)。`Manage` は内部タブ (`Runners / Schedules / Credentials / Actions / Perms`)、`Data` は内部タブ (`Files / Git / Conns`)。`Notify` と `CmdResult` の常時 3 分割を廃止し、テーブル領域に縦幅を解放する。
  - タスク行で `Enter` を押すと **Task Detail 画面** (WebUI の 9 カテゴリを折りたたみ/セクション表示) へ遷移し、タスク固有操作 (resume / cancel / git / files / caps / forward / watch / action) はすべてそこから選ぶ(上級者向けに主要キーだけ直結残置も可)。
  - `:` でコマンドバー (1 行ポップアップ、または履歴付き `Command` 画面) を開く。
- **トレードオフ**:
  - **80 セル適性**: ◎ 常時 3 分割 (Table + Notify + CmdResult) をやめるため、`80x24` でタスク一覧が 5 行 → 約 18 行へ拡大。フッターも現在画面の 5–7 個の操作だけに絞れる。
  - **キーボード専用操作**: △ 深い画面 (`Manage → Perms → caps request`) やタスク操作 (`Enter → カテゴリ選択`) で打鍵数が 1–2 手増える。数字キー (`1`–`6`) や 2 ストローク (`g t`, `g m` 等) との併用設計が必要。
  - **発見性**: ◎ WebUI Next と語彙・グルーピングが 1:1 対応し、初見でも「権限は `Manage > Perms`」「復元は `Tasks` 内」と推測できる。単キー暗記が激減する。

### 候補 B: コマンドパレット + タスク中心ワークベンチ型 (単一主画面 + `/` 検索 + `Ctrl+P` パレット)

現行の「タスク一覧を常に見ていられる」長所を残しつつ、約 20 個のグローバル単キーモーダルを **検索可能なコマンドパレット** と **タスクコンテキストメニュー** に集約する構造。

- **画面構成**:
  - 常時表示は **Tasks (主画面)** のみ(必要に応じて `Tab` で下のコンパクトなドロワー `Notify / Log / Command` をトグル開閉、既定は 1 行ステータスバーまたは折りたたみ)。
  - Tasks 画面に **`/` フィルタ/検索** (WebUI と同じ AND 検索 + 状態チップ `needs you / Active / Finished / All`) を標準搭載。
  - `Ctrl+P` (または `Space`) で **ファジー検索コマンドパレット** を開き、全画面 (`Issues`, `Board`, `Runners`, `Schedules`, `Credentials`, `Perms/Caps`, `Conns`, `Restore`, `Actions`, `Runner Keys`, `Grid`) と全コマンドを日本語/英語ラベル・件数バッジ付きで検索・起動する。
  - タスク行で `.` (または `Enter`) を押すと **Task Action Menu** (カテゴリ別アクション一覧 + 検索) が開き、`resume` / `git` / `files` / `caps` / `watch` / `forward` / `cancel` をキー暗記なしで実行できる。
- **トレードオフ**:
  - **80 セル適性**: ◎ 下部ペインを折りたたみ可能にすれば 80x24 でも広い一覧を保てる。パレットとアクションメニューは 60–76 桁の中央ポップアップで自然に収まる。
  - **キーボード専用操作**: ◎ 慣れたオペレータは `Ctrl+P` + 2–3 文字 + `Enter` で全機能へ一定コストで到達でき、キー衝突問題そのものが消滅する。ただしパレット入力と単キー操作の切替コストはある。
  - **発見性**: ○ 「困ったら `Ctrl+P` か `.`」という単一ルールは覚えやすいが、メニューを開かないと全体の機能地図(WebUI のような固定の棚割り)は視界に出ない。

### 候補 C: 2 ストローク・プレフィックスキー (Which-Key) + 現行レイアウト整理型

現行のペイン構造・モーダル資産を最大限活かしつつ、単キーの飽和と衝突を **プレフィックスキー (Leader / Which-Key)** と **タブ再編** で解消する構造。

- **画面構成**:
  - トップタブを現行の 4 つから用途別に再編(例: `Tasks / Issues / Board / Runners / Admin` の 5 タブ、または `Tasks / Runners / Manage / Notify` 等)し、`Notify` / `CmdResult` の高さ配分を見直す。
  - 無秩序な大文字/小文字のグローバル単キー (`V/Y/J/O/C/K/M/f/e/I/i`) を廃止し、意味グループ別の 2 ストロークへ再設計:
    - `g` (go/view): `g o` Overview, `g g` Grid, `g b` Board, `g i` Issues, `g c` Conns, `g f` Forwards, `g e` Execs, `g w` Watchers
    - `p` (perms): `p r` Caps Requests, `p a` Caps Audit, `p d` Spawn Defaults, `p g` Re-grant task
    - `m` (manage): `m r` Runners, `m k` Runner Keys, `m s` Schedules, `m c` Credentials, `m a` Actions
    - `t` (task): `t r` Resume, `t f` Files, `t g` Git, `t p` Forward, `t x` Cancel, `t R` Restore
  - プレフィックスキーを押すと画面下部に **Which-Key ガイド** (3–4 行) が即座に展開され、次キー一覧を表示する。
- **トレードオフ**:
  - **80 セル適性**: △ Which-Key 展開時は 3–4 行で 80 桁に収まるが、常時 3 分割ペインを残す場合は 80x24 でのテーブル行数圧迫が依然として残る(ペインの折りたたみ併用が必要)。
  - **キーボード専用操作**: ◎ 全操作が固定の 2 打鍵 (筋肉記憶が効く) で完了し、検索入力やフォーカス移動が不要。`Esc` / `Ctrl+C` の一貫性も統一しやすい。
  - **発見性**: ○ プレフィックスを押せば候補が全部見えるため現行の `… · ? keys` より大幅に改善するが、どのプレフィックスに何があるかの初期学習と、WebUI Next との語彙対応づけは別途意識が必要。

### 3 候補の比較サマリ

| 評価軸 | 候補 A (WebUI 整合・階層ナビ) | 候補 B (パレット + タスク中心) | 候補 C (2 ストローク Which-Key) |
|---|---|---|---|
| **80x24 での視認性** | ◎ 常時 3 分割解消で一覧が広い | ◎ 下部折りたたみで広い | △ 3 分割維持なら狭い (折りたたみ次第) |
| **熟練時の打鍵速度** | △ 階層遷移が増える | ○ パレット 3–4 打鍵で均一 | ◎ 固定 2 打鍵で最速 |
| **初見の発見性** | ◎ 画面上に棚割りが見える | ○ `Ctrl+P`/`.` の 2 入口のみ | ○ プレフィックス展開で一覧表示 |
| **WebUI Next との一貫性** | ◎ 語彙・構造がほぼ一致 | ○ 機能名は合わせやすい | △ キー体系中心で構造は別物 |
| **既存 `tui/` からの移行量** | 大 (画面遷移と Detail 再設計) | 中 (一覧改修 + パレット追加) | 小〜中 (キー表と一部モーダル統合) |

---

## 7. 実機検証ログ (`scripts/dummy-harness.sh` + `tmux`)

`harness-tui` を作業ツリー (`harness/9d53f4ce7715a1cd628c19472c168268`) でビルドしたバイナリにより、ダミーハーネス + `tmux` (`80x24` および `79x24`) で実機確認を行った。

### 実行したコマンド
1. `scripts/dummy-harness.sh up --detach --agent fake --name tui-audit` (loopback `ws:127.0.0.1:42873-*`)
2. `./bin/harness-cli --server-cid "$CID" session new -d --oneshot --agent bash --repo "$REPO" --prompt "echo audit-ok"` (タスク `0993235eb4c6348b94f8e8b1dba403bb` を作成)
3. `tmux new-session -d -s tui-audit-check -x 80 -y 24 "env -u HARNESS_AUTH_TICKET ... HARNESS_OPERATOR_PSK=... ./bin/harness-tui --server-cid $CID --repo $REPO"`
4. `tmux send-keys` + `tmux capture-pane -p` による各画面・キー・コマンドの検証
5. `tmux resize-window -t tui-audit-check -x 79 -y 24` で最小サイズチェックを確認
6. `tmux kill-session -t tui-audit-check` および `scripts/dummy-harness.sh down --name tui-audit` で後片付け

### 実機で確認できたこと (`verified`)
- **80x24 初期描画**:
  - ヘッダ: `harness-tui · ws:127.0.0.1:42873-* · CONNECTED · operator · caps-req 0 (J)`
  - タブ帯: `Runners [Tasks] Schedules Credentials | runners 1: 1 idle 0 busy`
  - Tasks テーブル内部は 5 行のみ(ヘッダ 1 + タスク 1 + finished 注記 1 + 空 2)
  - Tasks フッターは `r/R assigned resume · u/U any resume · … · ? keys · q quit` に切り詰められ、**約 44 キー中 2 件しか表示されない**
- **タブ切替 (`←`/`→`)**: `Runners` / `Tasks` / `Schedules` / `Credentials` の 4 タブ切替と、タブごとのフッター切替を確認
- **ヘルプ (`?`) と `Ctrl+C` シャドーイング**: `?` で `keys` `DetailPopup` が開き、その状態で `Ctrl+C` を送っても `harness-tui` が終了しないことを確認(`appOverlays` が `Ctrl+C` より先に処理)
- **グローバルモーダル 12 種**: `V` (overview), `Y` (Issues), `J` (Caps requests), `O` (agentboard topics), `C` (connections), `K` (Runner keys), `M` (Actions), `f` (active port forwards), `e` (running execs), `I` (armed await-idle watchers), `i` (capabilities audit), `s` (one-shot popup) の開閉 (`Esc`) を確認。なお `80x24` では `Issues` / `Caps requests` / `Git` の右枠線が 80 桁端でクリップされる挙動も観測
- **タスク固有オーバーレイ 4 種**: `d` (Task detail), `G` (git — `[WORKTREE] clean`), `a` (re-grant `AuthorityPickerModel`), `w` (`WatchPicker`) の開閉を確認
- **`docs/tui.md` との cmdline 不一致**: `Tab`×3 で cmdline へ移動し、`caps` がピッカーを開かずカタログ文章を `cmdresult` に出力すること、`scope` が `session default authority` (`AuthorityPickerModel`) を開くこと、`restore --list` が `cmdresult` に結果を返すことを確認
- **最小サイズ境界**: `79x24` へリサイズすると `terminal too small (need at least 80x24)` が表示されることを確認

### 実機で未検証のこと (`not_verified`)
- ライブ PTY attach (`S` / `r` / `v` / `D` X11) およびライブ Event-Stream Chat (`ChatModel`)・`GridModel` の実接続操作(ダミーは one-shot `bash` タスク 1 件のみで確認)
- `BoardModal` / `FilePickerModel` / `FileEditModel` / `RawConnectModal` / `WorkspacePickerModel` / `ActionFormModel` / `IssueFormModel` の内部サブモード全分岐の実打鍵(コード精読で網羅)
- WebUI Next (`webui/static/next/`) のブラウザ実表示(コードおよび設計書精読で確認)
