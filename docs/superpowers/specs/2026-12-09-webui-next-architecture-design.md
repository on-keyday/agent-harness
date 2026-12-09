# WebUI next: コードの構造(kernel / kit / tasks / session / manage / data)

- Date: 2026-12-09
- 対象: `webui/static/next/` 配下に新しく書く WebUI の**コードの構造**。
- 扱わないもの: 画面のレイアウトと導線。これは IA 設計書(next-ia が書く)の範囲で、本書は view の id と並びを IA 設計書から受け取るだけである(§4.10)。
- 基準 commit: main `a4344e23`。spike は `1a9e5c6f`(この branch)。
- file:line は断りがなければ `a4344e23` の行。`main.js` / `style.css` / `files.js` などは `webui/static/` 配下、`main.go` は `cmd/harness-webui-wasm/main.go`。

入力(どれも repo の外にある。commit されていない):

| 入力 | 中身 | 本書での呼び方 |
|---|---|---|
| tasks 棚卸し(task 26ebdad8 の `.webui-audit/tasks-inventory.md`) | 85 行。A〜H | `tasks:A1` など |
| manage 棚卸し(task cd7465b5 の `.webui-audit/manage.md`) | 56 行。#1〜#56 | `manage:#7` など |
| session 棚卸し(task b6ac4222 の `.webui-audit/session-inventory.md`) | 49 行。T / C / P / N / W / R / O / S1 | `session:T4` など |
| data 棚卸し(task f25d380c の `.webui-audit/inventory-data.md`) | 29 行と、wasm bridge の 162 関数・17 hook の一覧 | `data:#14` など |
| 実画面の監査(visual-report.md と 1280 / 390 の 94 枚) | はみ出し・不統一・導線 | `VR` |
| spike 報告(この branch の `.webui-audit/spike-report.md`) | Preact + htm の成立確認 | `spike` |
| 色のトークン化(branch `harness/539e6820…` の commit `19cacb8b`) | `:root` に 142 個の色変数、computed style の差 0 | `tokens` |
| 旧部品設計書(branch `harness/f25d380c…` の commit `60f4d900`) | D5(色の SSOT)とラチェット式テストの案を再利用する | `旧設計` |

## 0. 決定状態の書き方

- **DECIDED(operator, 2026-12-09)**: operator が決めたこと。本書では次の 3 つだけである。
  1. 設計は作り直す。端末や再接続など壊れやすい挙動は持ち越す。
  2. Preact 11.3.0 と htm 3.1.1 を ES module として vendor する。ビルドはしない。
  3. 並行して開発しやすい構造にする。
- **PROPOSED(operator 未確認)**: 本書の提案。operator の確認前に実装を始めてはならないものは、§15 の USER decision に分けた。
- 6 つの単位名(kernel / kit / tasks / session / manage / data)は supervisor が本書のために固定した名前である。operator は確認していないので、PROPOSED として扱う。

## 1. Problem statement

operator の痛みは次の 4 つである。それぞれの原因をコードと計測で示す。

### 1.1 スマホで task を多数 spawn すると、行が動いて探せない

原因は 3 つ重なっている。

1. **既定の並びが「最近の動き」である。**
   - `let taskOrder = "activity";`(`main.js:522`)。
   - activity mode は、live session の最後の出力時刻の降順で並べる(`cli/task_order.go:76-82, 98-100`)。そのため、出力を続ける session は poll のたびに先頭へ上がる(tasks:A3、tasks §4 H1)。
2. **一覧を 5 秒ごとに丸ごと作り直す。**
   - `const POLL_INTERVAL_MS = 5000;`(`main.js:7`)。
   - `renderTaskList` は `taskList.innerHTML = "";` で全行と全 sheet を捨ててから作り直す(`main.js:8526`)。
   - 作り直しのきっかけは 5 つある: poll、TaskActivity 以外の全 task event、command の実行、sheet の操作、filter の 1 打鍵(tasks §4 H2)。
   - 作り直しで状態が消えることは、コード自身が 2 か所で認めている:
     - 「⇄ background に切替…」は inline の欄が 1 秒以内に消えるので native `prompt()` にした(`main.js:8915-8916`)。
     - resume の agent select は、作り直しの前に値を取っておき、後で戻している(`main.js:8518-8525`)。
3. **行の高さが揺れる。** `idle:Ns` と `held_for=Ns` は秒ごとに文字数が変わり、`flex-wrap` の中にある(tasks §4 H3)。

### 1.2 task sheet が常に全部開いている

- 1 件あたりのボタン数は約 21 個。Detached / Running の interactive task で 21 個、Failed / Succeeded で 16〜20 個である(tasks §3)。
- 390px で Active 3 件を表示すると、ページの高さは 4446px になり、`.task-action` が 63 個見える。All 8 件では 8806px になる(VR 導線表)。
- 経緯:
  - `cf78719c`(2026-06-02)は「行をタップすると sheet が開く」設計だった。
  - しかし `.task-sheet { display:flex; … }`(`style.css:354`)が UA の `[hidden]{display:none}` に勝つため、sheet は最初から一度も隠れていない。
  - `cce36553`(2026-10-29)は toggle を削除し、常に開いた状態を正式にした。
- 同じ「`[hidden]` が class の display に負ける」不具合は再発している。
  - `.compose-issue{display:flex}`(`style.css:2868`)のせいで、session tab に issue の入力欄が出る(VR 不統一 8)。
  - 個別に直した `[hidden]` の上書きが 14 行ある(`grep -c '\[hidden\]' webui/static/style.css` → 14)。

### 1.3 新しい UI が毎回文字列ベースで入り、あとからカード化を指示している

部品が無く、DOM を手で組んでいる。数は次のコマンドで数えた。`$APP` は旧アプリ JS 13 ファイル(`admin_models board cmdline files graph issue_models lowbandwidth main notify_models overview reconnect selects task_models` の各 `.js`)で、計 15,785 行。

```sh
grep -Eo 'document\.createElement\(' $APP | wc -l                         # 438
grep -Eo '\.innerHTML\s*=' $APP | wc -l                                   # 33
grep -Eo '\.showModal\(' $APP | wc -l                                     # 25
grep -EHn '(^|[^.\w])(window\.)?(confirm|prompt|alert)\(' $APP \
  | grep -vE ':[0-9]+:\s*//' | wc -l                                      # 45(main.js 41, files.js 4)
```

- 行やカードの class は 28 種類ある(旧設計 §1)。
- 一覧の行の作りは画面ごとに違う(VR 不統一 5)。
- 文字列を連結しただけの meta 行がある(VR 不統一 6、tasks:B6 は 390px で 6 行に折り返す)。
- 色の直書きは 139 種類ある(VR 不統一 12。tokens はこれを 142 個の変数にした)。

### 1.4 スマホで押せないボタンが定期的に出る

- `.picker-actions { display:flex; justify-content:flex-end; }`(`style.css:1206`)には `flex-wrap` がない。
- さらに mobile では `.picker-actions button` に `min-width:6rem` が付く(`style.css:1241`)。
- その結果、溢れたボタンは flex-end 側、つまり左にはみ出す。左へのはみ出しはスクロールでも届かない。実測:
  - Runner keys の「＋ Enroll」: right=-43px。
  - Issue 詳細の「← 一覧」: right=-43px。

  (VR はみ出し表、`dlg-runner-keys-390.png`、`dlg-issue-detail-390.png`)
- 同じ `<menu class="picker-actions">` を使う dialog は他にもある。

### 1.5 4 つの痛みに共通する構造上の原因

1. 描画が「毎回全部捨てて作り直す」である。
2. 部品(button / dialog / row)が無い。
3. 表示・非表示を `[hidden]` と class の display の勝ち負けに任せている。

これに加えて、並行開発を妨げる結合がある。

- `main.js` は 1 つの IIFE(11,009 行)で、領域の境界は closure の変数でしかない。
- 他領域の関数を直接呼んでいる(tasks §6、manage §5、session §5、data §4 に、それぞれ 15〜35 個の名前が並ぶ)。
- `refreshSnapshot` は 1 つの関数の中で 13 の描画関数を順に呼ぶ(`main.js:2585-2622`)。

## 2. 決定の一覧

| # | 決定 | 根拠 | 状態 |
|---|---|---|---|
| D1 | framework は Preact 11.3.0 + htm 3.1.1。`webui/static/vendor/preact/` に vendor し、ビルドはしない | spike(`1a9e5c6f`)。vendor 分は gzip 後 7,305 B。非 secure origin で描画と wasm の接続を確認した | DECIDED(operator, 2026-12-09) |
| D2 | 導線と構造は作り直す。§8 の 9 挙動は持ち越す(作り直さない) | — | DECIDED(operator, 2026-12-09) |
| D3 | `webui/static/next/` 配下を kernel / kit / tasks / session / manage / data の 6 単位に分ける。単位の外に置くのは入口の `next/index.html` と `next/app.js` だけ | §1.5 の結合。棚卸しが既にこの 4 領域 + 共通部で切れている | PROPOSED |
| D4 | 新旧を並走させる段階的な納品。新しい UI は `/static/next/` で動かし、§11 の条件を満たしたら入れ替える | 旧 test が main.js の名前を固定している(§10.3) | PROPOSED(operator 未確認。§15 U1) |
| D5 | 入口の HTML は `next/index.html` の 1 枚だけ。import map を持ち、全ての参照を絶対 path(`/static/...`)で書く | spike: `hooks.mjs` が bare specifier `"preact"` を import するので import map が要る。絶対 path にしておけば、入れ替えのときにファイルを書き換えずに `webui/index.html` へ移せる | PROPOSED |
| D6 | 旧の pure な classic script は移植せず、そのまま読み込む。参照は `kernel/classic.js` を通す(§4.7) | 対象ファイルは load 時に宣言しかしない。`harness_env.mjs:93-102` がこれらを main.js 抜きで vm に読み込み、`make js-test` の test 群(reconnect_test の 9 件など)が通っている。読み込めば実装は 1 か所のまま | PROPOSED |
| D7 | 起動と接続(main.js:241-342, 482-494)は `kernel/boot.js` と `kernel/connection.js` に複製する。共通 module には切り出さない。複製は入れ替えの commit で main.js と一緒に消える | 共通化には main.js の編集が要る。しかし旧 UI は並走中そのまま保つ(D4)。複製する範囲は §4.1 に列挙する | PROPOSED |
| D8 | 描画は Preact の key 付き差分だけで行う。`next/` に `innerHTML` / `createElement` / `insertAdjacentHTML` / `dangerouslySetInnerHTML` を書かない | §1.1 の 2、§1.3 | PROPOSED |
| D9 | 畳んだ内容は DOM に出さない(条件付き描画)。`[hidden]` で隠すことに頼らない。保険として kit の base CSS に `[hidden]{display:none !important}` を置く | §1.2。`style.css:354`、`[hidden]` の上書き 14 行 | PROPOSED |
| D10 | 色は `kit/tokens.css` の役割トークンだけに書く。値は tokens の 142 値から採る。旧 `style.css` には触れない | §6 | PROPOSED |
| D11 | `make js-test` に `node --test 'webui/static/next/**/*_test.mjs'`(引用符付きの glob)を足す。一致が 0 件なら失敗させる | node v24.22.2 ではディレクトリを渡す形 `node --test webui/static/next/` が `Cannot find module` で落ちる。引用符付きの glob は Node が自分で展開し、2 件の test が走った(このセッションで実行) | PROPOSED |
| D12 | 単位をまたぐ呼び出しは `kernel/intents.js` の名前付き intent だけで行う。feature が別の feature を import しない | §1.5。`window.__openGitTabFor`(`main.js:10797`)のような global 経由の呼び出しを置き換える | PROPOSED |
| D13 | wasm bridge には単位ごとの facade を通してだけ触る。各単位が使う関数を 1 つずつ宣言する。Go→JS の hook 17 個は `kernel/hooks.js` だけが定義する | bridge は 162 関数(`main.go:97-268` の `js.Global().Set("harness", …)`)。hook は未定義なら Go 側が黙って何もしない(session §4) | PROPOSED |
| D14 | spike の残課題(Preact 11 か 10 か、import map、Chromium 以外、boot.js の複製)は §13 で閉じる | — | PROPOSED(Chromium 以外は §15 U3) |

## 3. ディレクトリ構成

```text
webui/static/
  vendor/preact/            preact.mjs, hooks.mjs, htm.module.js, LICENSE.*, README(spike で取り込み済み)
  next/
    index.html              入口。import map、classic script、CSS の link、module の入口(§4.11)
    app.js                  module の入口。kernel を起動し、4 feature の index.js を登録する
    kernel/
      boot.js               main.wasm の読み込みと window.harness の待ち合わせ
      connection.js         connect(persist)、接続状態を store へ、registerOnConnected、wake、#psk、低帯域
      snapshot.js           snapshot の poll(singleFlight、間隔、hidden 中の停止、event での再取得)、allFinished
      store.js              store、useStore、defineSlice
      bridge.js             bridgeFor(unit, names)。window.harness を読む唯一のファイル(boot.js を除く)
      hooks.js              window.harness_* 17 個の定義と配送
      intents.js            intent の宣言(名前・引数・提供する単位)、provide / invoke
      command.js            command line の ctx(35 key)を組み、classic の runVerbCommand を呼ぶ
      classic.js            classic script の関数を名前の列挙で re-export
      prefs.js              localStorage の唯一の入口(key は単位ごとの名前空間)
      keepawake.js          keep-awake(main.js:46-168 の移植)
      shell.js              画面の枠。view の登録と切替。並びは IA 設計書から(§4.10)
      shell.css
      testing/classic_env.mjs   node test 用: classic script を global に読み込む
      *_test.mjs            構造の検査(§9)と kernel のロジック
    kit/
      button.js dialog.js row.js card.js badge.js field.js clipboard.js
      tokens.css            色の役割トークン。色の値を書いてよい唯一のファイル
      kit.css               部品の CSS と base(`[hidden]` の保険を含む)
      *_test.mjs
    tasks/    index.js  bridge.js  parity.json  tasks.css    *_model.js  *.js  *_test.mjs
    session/  index.js  bridge.js  parity.json  session.css  *_model.js  *.js  *_test.mjs
    manage/   index.js  bridge.js  parity.json  manage.css   *_model.js  *.js  *_test.mjs
    data/     index.js  bridge.js  parity.json  data.css     *_model.js  *.js  *_test.mjs
```

各 feature 単位で必ず持つファイル:

| ファイル | 役割 |
|---|---|
| `index.js` | view を `shell` に、intent を `intents` に、command の ctx を `command` に登録する。export は `register()` だけ |
| `bridge.js` | wasm bridge の関数のうち、その単位で使うものの宣言(§4.4) |
| `parity.json` | その単位が受け持つ棚卸しの行(§11.2) |
| `<unit>.css` | その単位の CSS。class 名は単位名を接頭辞にする(§6.2) |

その他のファイルの規則:

- `*_model.js` には DOM と Preact に依存しないロジックを置く。import してよいのは `kernel/classic.js` だけである。
- spike のファイルは次のように移す。
  - `next/boot.js` → `kernel/boot.js`。
  - `next/task_rows.js` → `tasks/rows_model.js`。
  - `next/app.js` は作り直す。
  - `next/task_rows_test.mjs` → `tasks/rows_model_test.mjs`。

各単位の受け持ち(棚卸しの行で示す。§11.2 の台帳はこの割り当てで作る):

| 単位 | 受け持つ棚卸しの行 | 主な中身 |
|---|---|---|
| kernel | session:N1, N2, N4〜N10、data:#27〜#29(library として) | 起動、接続、poll、store、bridge、hook、intent、command の ctx、prefs、keep-awake、shell |
| kit | session:N11 と、各棚卸しの「native dialog を共通 dialog へ」「ボタンを共通部品へ」の部分 | 部品、clipboard、tokens |
| tasks | tasks:A1〜A9, B1〜B9, C1, C10, C24〜C26, D1〜D3, E1〜E2, F1〜F4, H1〜H20 | 一覧、行、sheet の枠、id で開く、tree / reach / what-if の表示、command line の panel |
| session | session:T1〜T12, C1〜C3, P1〜P11, W1〜W7, R1〜R3, O1、tasks:C7〜C9, C11, C13〜C18, C19〜C22, C35, G1〜G3 | 共有端末、chat、preview、grid、通知、記録、概要 |
| manage | manage:#1〜#56、tasks:C2〜C6, C12, C23, C27〜C31 | 新規作成、resume の dialog、schedule / issue / credential / action、runner key、権限の編集と棚卸し |
| data | data:#1〜#26、tasks:C32〜C34 | files、git、board、conns、trsf、forward / exec / watcher、raw、HTML preview |

境界で迷う 3 点の決め方(PROPOSED):

- **権限を書く form は manage に集める。** resume の dialog(tasks:C23、`#resume-modal`)は権限の上書き欄を持つので manage に置く。根拠: 権限の編集 UI が 5 か所・2 系統の実装に分かれ、不具合が出ている(manage §3 の 3、manage:#7 の `spawn-vis-base` / `spawn-vis` の食い違い)。
- **1 クリックの resume(tasks:C19〜C22)は session に置く。** request は manage の intent `openSession` で組み、端末へは session の intent `showTerminal` で載せる。
- **tree の図(graph.js の `renderTaskTreeGraph`)は tasks が描く。** 一覧の上に出す図だからである(`main.js:805-822`)。権限の棚卸し(tasks:F5 = manage:#46 = data:#12)は manage に置く。

## 4. kernel の契約

### 4.1 boot と接続(1 か所)

`kernel/boot.js` と `kernel/connection.js` だけが起動と接続を持つ。main.js から複製する範囲と、移す先は次のとおり(D7)。

| main.js の範囲 | 中身 | 移す先 |
|---|---|---|
| `main.js:3-5` | `SERVER_CID` を `location.protocol` から ws: / wss: で作る | `connection.js` |
| `main.js:224-238, 255` | 低帯域モードを wasm より先に配線し、bridge ができたら渡す(classic `lowBandwidthSetting`) | `connection.js` |
| `main.js:241-253` | `new Go()`、`instantiateStreaming`、`window.harness` を最大 5s 待つ | `boot.js` |
| `main.js:268-277` | `registerOnConnected`: **既に接続済みなら即時に呼ぶ** | `connection.js` |
| `main.js:302-322` | `onConnectionChange` → 状態 | `connection.js` → store の `conn` |
| `main.js:324` | `installWakeReconnect`(classic `reconnect.js:27`) | `connection.js` |
| `main.js:334-342` | `#psk` が変わったら、**未接続のときだけ** reload する | `connection.js` |
| `main.js:482-494` | `connect(SERVER_CID, {persist:true})` を **await しない** | `connection.js` |
| `main.js:25-33` | 再読み込みボタン(wasm より先に配線) | `shell.js`(ボタン)と `connection.js`(処理) |

起動の順序(PROPOSED):

1. `app.js` が `kernel/hooks.js` を import する。この時点で window.harness_* が 17 個とも定義される。Go は hook が未定義なら呼ばないので、`go.run` より前に定義しておく必要がある。
2. shell を描画する。spike の計測では初回描画は 47〜131ms。
3. `boot.js` が wasm を起動する。spike では `wasmReady` が 607〜741ms。
4. 4 feature の `register()` を呼んで view を差し込む。
5. `connection.js` が connect する。

bridge を使う view は、`store.conn.bridge === "ready"` になるまで kit の待ち表示を出す。bridge が ready になる前に facade の関数を呼ぶと `Error("bridge not ready: <name>")` を投げる(`bridge.js`)。

### 4.2 snapshot の poll(1 か所)

- `kernel/snapshot.js` だけが `snapshot()` を呼ぶ。結果は `store.snap` に入れる。
- feature は poll を持たない。
- 既存の規則をそのまま写すもの:

| 規則 | 既存の位置 |
|---|---|
| 間隔は 5s。モバイルモードでは 60s | `main.js:7, 12` |
| tab が hidden の間は止め、戻ったら 1 回取る | `main.js:3318-3334` |
| `singleFlight` で重ねない | `reconnect.js:46` |
| TaskActivity 以外の task event で即時に再取得する | `taskEventRefreshes`、`task_models.js:570` |
| 再接続のたびに 1 回取る | `main.js:3313` |
| `allFinished` は 1 つで、全ての snapshot を同じ bound で取る | `main.js:2530-2535`。`orderTasks` が wasm 側の `lastListing` を読むため |

- `refreshSnapshot` は kernel の intent として提供する。cmdline の `refresh` と、各 feature の操作後の更新はこれを使う。

### 4.3 store の形

```js
// kernel/store.js
state = {
  conn: { bridge: "loading" | "ready" | "failed",
          phase: "connecting" | "connected" | "reconnecting" | "closed",
          attempt: number, nextRetryMs: number, error: string },
  snap: null | { seq: number,            // 取得ごとに +1。古い応答を捨てる比較に使う
                 at: number,             // performance.now()
                 runners, tasks, conns, forwards, execs, watchers,
                 taskTree, grantEdges, finishedOmitted },   // harness.snapshot() の返り値そのまま
  allFinished: boolean,                  // 書くのは kernel/snapshot.js だけ
  slices: { "<unit>.<name>": any },      // defineSlice で各単位が持つ共有状態
}
```

- `useStore(selector, equal = Object.is)` は Preact の hook である。selector の結果が変わったときだけ再描画させる。
- `defineSlice(unit, name, initial)` は `{ get, use, set }` を返す。
  - 同じ名前を 2 度定義すると throw する。
  - `set` は定義したファイルの中でだけ使い、export しない。他の単位は `use`(読み取り)だけを受け取る。
- **store に置くのは単位をまたいで読まれる状態だけ**である。入力中の値、開閉、選択は component の local state に置く。Preact は同じ key の component を poll をまたいで保つので、inline の入力欄が消える問題(§1.1 の 2)は起きない。
- 最初から決まっている slice:

| slice | 書く単位 | 読む単位 | 根拠 |
|---|---|---|---|
| `manage.spawnDefaults`(caps / scope / scopeFor / delegate / limits) | manage | kernel/command.js(`sessionReq`)、manage 内の Issue decide | manage §5.2 の先頭行。全 session 起動の既定の権限である |
| `session.gridExcluded` | session | tasks(sheet の ☑ 表示) | `gridExcluded` は `main.js:835`。tasks:C10、session:P6 |
| `session.attached`(taskId, epoch) | session | tasks、shell | `currentSessionTaskId` が 13 か所で手で揃えられている(session:T7) |
| `data.gitTarget` / `data.fileTarget` | data | なし(intent の引数で受ける) | tasks:C33 が files の内部状態を直接書いていた |

### 4.4 wasm bridge の facade(162 関数)

```js
// tasks/bridge.js
import { bridgeFor } from "../kernel/bridge.js";
export const harness = bridgeFor("tasks", [
  "snapshot", "orderTasks", "cancel", "progressClear", "sessionMode", "taskRename",
  "reachOf", "whatIf", "capsAuditOrder",
]);
```

- `bridgeFor(unit, names)` は、宣言した名前だけを持つ凍結した object を返す。各関数は呼ばれた時点で `window.harness[name](...args)` を呼ぶ。
- **同期関数は同期のまま、Promise は Promise のまま返す。** 包み直さない。`sendInteractive` / `resizeInteractive` / `previewInput` は bool を返す同期関数である(session §4)。
- `window.harness` を読んでよいのは `kernel/bridge.js` と `kernel/boot.js` だけである。
- 例外が 1 つある。`kernel/command.js` は cmdline の ctx に `harness` を渡す必要がある。classic の `cmdline.js` が `ctx.harness.X` を呼ぶからである。そのため command.js は `bridgeFor("command", <cmdline.js が呼ぶ名前>)` を作って渡す。cmdline.js が呼ぶ名前は `grep -oE 'ctx\.harness\.[a-zA-Z]+' cmdline.js` で得られ、§9 の test が宣言と照合する。
- 各単位が宣言する関数は、各棚卸しの wasm 列から初期値を作る:

| 単位 | 出典 | 数 |
|---|---|---|
| tasks | tasks §5 (g) | 24 |
| manage | manage §4 (g)(棚卸しの本文が「計 55 個」と書いている) | 55 |
| session | session §4 の JS→Go の列挙 | 45 |
| data | data §2 の #1〜#26 の wasm 列のうち、162 個に含まれる名前 | 60 |

- session / tasks / data の数は、各棚卸しの該当行から関数名を正規表現で抜き出して数えた(このセッションで `python3 -I` を実行)。
- 宣言はこの単位の作業者が実装に合わせて直す。重複してよい。同じ関数を 2 つの単位が宣言しても問題はない。
- 初期値の中には、他の単位へ移る関数がある。例: tasks の `attachSession` は session へ、session の `connect` は kernel へ移る。移った分は phase 0 で宣言から外す。

### 4.5 Go→JS hook(17 個)

- `kernel/hooks.js` が module の評価時に、`window.harness_*` を 17 個とも定義する。名前は `grep -rhoE '"harness_[A-Za-z]+"' cmd/harness-webui-wasm cli --include=*.go | sort -u` の出力(17 件)と同じである。
- 配送の方式は 2 種類ある。

| 種類 | hook | 受け手 |
|---|---|---|
| broadcast | `onTaskEvent`、`onNotifyEvent` | 何個でも登録できる |
| exclusive | 残りの 15 個 | 1 つだけ |

- exclusive のうち、pane / raw / pin 系は key ごとに 1 つの受け手を持つ:
  - `previewOpen` / `previewWrite` / `previewResize` / `previewClosed`
  - `streamPaneOpen` / `streamPaneLine` / `streamPaneClosed`
  - `rawData` / `rawClosed`
  - `previewPinClosed`
- exclusive の hook に 2 つ目の受け手を登録すると throw する。`harness_xtermWrite` もこれに当たり、共有 xterm の単一書き手を JS 側でも 1 か所に固定する(§8 の 1)。
- 受け手がいない hook が呼ばれたら、`console.warn` に hook 名を書いて捨てる。Go 側は黙るので、見える失敗をここで作る。

### 4.6 intent(単位をまたぐ呼び出し)

**範囲:**

- 内: 別の単位の view に切り替える、または別の単位の dialog を開く呼び出し。
- 外: データの取得(bridge)と、状態の共有(store)。

**API:**

- `kernel/intents.js` が intent を宣言する: 名前、引数、提供する単位。
- `provide(name, fn)` は、宣言されていない名前と、宣言と違う単位からの提供と、2 度目の提供で throw する。
- `invoke(name, ...args)` は Promise を返す。
- 提供がまだ無い intent を invoke すると、kit の Notice に「未実装: <name>」と出して reject する。phase 1 の途中で起きる状態である。

**最初の宣言**(各棚卸しの「他領域の関数を呼んでいる」表から作った):

| intent | 引数 | 提供 | 置き換える既存のもの |
|---|---|---|---|
| `refreshSnapshot` | () | kernel | `refreshSnapshot`(main.js:2571、43 か所から呼ばれる) |
| `revealTask` | (taskId) | tasks | `revealTaskInList`(main.js:792) |
| `openTaskActions` | (taskId) | tasks | `openTaskActionsDialog`(main.js:7493) |
| `showInTree` / `enterReach` / `showWhatIf` | (taskId[, opts]) | tasks | `showTaskInTree`、`enterReachMode`、what-if のパネル |
| `showTerminal` | (taskId) | session | `showTerminalView`(main.js:5681) |
| `reattach` | (taskId) | session | `reattachTo`(main.js:7055) |
| `openChatFor` | (taskId[, opts]) | session | `openChatFor`(main.js:5644)。cmdline の Local fn |
| `openSessionPreview` | (taskId) | session | 同名(main.js:8063)。cmdline の Local fn |
| `openGridSet` | ({mode, anchor, ids}) | session | 同名(main.js:8394) |
| `openWatchMenu` | (taskId) | session | 同名(main.js:7547) |
| `openRecords` / `openTranscripts` | (taskId) | session | main.js:934、1020 |
| `resumeOneClick` | (task, {conversation, anyRunner}) | session | `resumeDirect`(main.js:6949) |
| `overviewView` | () | session | cmdline の Local fn |
| `openSession` | (spec) | manage | `openSession`(main.js:7234)。cmdline の Local fn。`sessionReq` と `routeAmbiguous` を含む |
| `openResumeDialog` | (task) | manage | main.js:6982 |
| `openRegrant` / `openParent` / `renameTask` | (task[, opts]) | manage | main.js:6623、6842、6832 |
| `openSchedules` / `openIssues` / `openCredentials` / `revokeCredential` / `openActionRun` | (…) | manage | main.js:1140、1429、1727、1562、1958 |
| `showCredentialSecret` | (result) | manage | `ctx.credentialSecret`(main.js:4888-4893) |
| `openFiles` / `openGit` | (taskId[, opts]) | data | C33 の直接書き込み、`window.__openGitTabFor`(main.js:10797) |
| `openFilePreview` | (spec) | data | `openFilePreview`(main.js:3810)。conns の `#raw-page-btn` からも |
| `connsView` / `forwardLsView` | () | data | cmdline の Local fn |
| `execToOutput` | (taskId, argv, opts) | data | `execRunToOutput`(main.js:4644)。tasks:C32 と manage:#35 が使う |

- 宣言の追加は kernel の作業者が行う(§12.3)。
- cmdline の Local fn は 7 個ある(`openSession` / `openSessionPreview` / `openChatFor` / `refreshSnapshot` / `overviewView` / `connsView` / `forwardLsView`。`cli/verb/table.go` の `WebUIDispatch{…, Local: true}`)。どれも intent に対応し、`kernel/command.js` が ctx の同名の key に結ぶ。

### 4.7 classic script の再利用(D6)

**範囲:**

- 内: `next/index.html` が `<script>` で読み込む旧ファイル 10 個。
  - `reconnect.js`、`lowbandwidth.js`、`notify_models.js`、`board.js`、`task_models.js`、`issue_models.js`、`admin_models.js`、`cmdline.js`、`files.js`、`graph.js`。
- 外:
  - `main.js`(読み込まない)。
  - `selects.js` と `overview.js`。DOM を組む関数が中心である。`sortRunners` は tasks / manage の model に移植する(16 行)。overview の model 関数は session に移植する。

**参照の規則:**

- これらのファイルは load 時に宣言しかしない。`reconnect.js:4` の comment がそう明記しており、`harness_env.mjs` は main.js より前にこれらを vm で読み込んでいる。
- top-level の `function` 宣言は global object の property になる。そこで `kernel/classic.js` は、使う関数名を列挙し、`globalThis[name]` を読んで export する。
- load 時に 1 つでも欠けていれば、欠けた名前を全部並べて throw する。
- 列挙するのは `function` 宣言だけにする。top-level の `const` は global object に載らないので、`globalThis` からは読めない。
- 列挙の初期値:

| ファイル | 関数 |
|---|---|
| `reconnect.js` | `installWakeReconnect`、`singleFlight`、`previewStartFailure`、`resumePanes`、`retryTimedOutStart` |
| `lowbandwidth.js` | `lowBandwidthSetting` |
| `notify_models.js` | `notifySeenTracker`、`notifyIdLabel` |
| `board.js` | 16 関数(`boardMinSeq` / `boardOlderCursor` / `boardSendRequest` ほか) |
| `task_models.js` | `capBig` / `capHas` / `capOr` / `capXor` ほか、DOM を組む `renderRunnerRows` を除く model 関数 |
| `issue_models.js` / `admin_models.js` | 全関数 |
| `cmdline.js` | `runVerbCommand`、`tokenize`、`argsLine`、`agentLabel`、`interactiveClosedNotice` |
| `files.js` | `previewShimSource`、`previewFetchTargetAllowed`、`isLikelyBinary`、`hexDump`、`cropBottomRow`、`cropScrollTop`、`cropDefault`、`repoTail`、`triggerDownload`、`pushBytesWithPrompts` |
| `graph.js` | `renderTaskTreeGraph`、`renderConnTopology`、`renderConnList`、`renderTrsfTable`、`renderTrsfTargets`、`groupConnsByIP` |

**graph.js の扱い:**

- graph.js の関数は DOM(SVG)を組む。それでも読み込むのは、1,128 行の図の描画を phase 1 で書き直さないためである。
- data:#10 / #20 の redo の理由は 390px での内部の横スクロールと `innerHTML` で、どちらも parity を妨げない。
- Preact の component は `ref` で受けた container を graph.js に渡すだけにする。graph.js の中の `innerHTML` は旧 tree のラチェット(§9.1)で数える。

**classic の関数を使う側の規則:**

- `next/` の feature は classic の関数を bare name で呼ばず、`kernel/classic.js` から import する。§9.3 の C1 で検査する。
- `runVerbCommand` が中で呼ぶ classic の関数(`runFileAction` ほか)は、classic 同士の呼び出しなので、この規則の外である。

### 4.8 command line の ctx

- `kernel/command.js` は classic の `runVerbCommand(tokens, ctx)`(`cmdline.js:287`)を呼ぶ。ctx は 35 個の key で組む(`grep -oE '\bctx\.[a-zA-Z_]+' cmdline.js | sort -u` → 35)。
- 各 key の出どころは 4 種類ある。
  - intent: `openSession` / `openChatFor` / `openSessionPreview` / `openGridSet` / `overviewView` / `connsView` / `forwardLsView` / `refreshSnapshot`。
  - store: `allFinished` / `forwards` / `execs` / `spawnDefaults` / `chatTaskID`。
  - command panel への出力: `echo`。
  - 各単位が `command.contribute(unit, {key: fn})` で登録するもの。登録は `index.js` から行う。
- 同じ key を 2 つの単位が登録すると throw する。
- `tasks:H3` の `ls --filtered` は、DOM の `.task-row` の textContent を拾っていた(`main.js:4851-4852`)。これを tasks の `filteredTaskRows`(model の出力)に置き換える。
- これで cmd_test.mjs が検査する dispatch は旧と新で同じ実装になる。§9 の test は、ctx の key 集合と cmdline.js が読む集合が一致することを検査する。

### 4.9 prefs

- `kernel/prefs.js` だけが `localStorage` に触る。`prefFor(unit)` が返す get / set は `harness.next.<unit>.<key>` に保存する。
- 名前空間を旧と分けるのは、新旧が同じ origin で並走するためである。
- 旧の key は 9 個ある。

  `composeTab` `file-preview` `harness.activeTab` `harness.keepAwake` `harness.lowBandwidth` `harness.mobileMode` `harness.notifySound` `harness.watchChoice` `taskOrder`

  これを新が書くと、旧の画面が変わる。実例: `composeTab=issue` が残り、旧の画面が issue tab で開く(VR 不統一 14)。

- storage が例外を投げる環境でも動くようにする(`lowbandwidth_test.mjs` の 4 件と同じ規則)。get は既定値を返し、set は黙って捨てる。

### 4.10 shell と view の登録

- `kernel/shell.js` は画面の枠(header、接続表示、view の切替、kit の dialog host)を描く。
- view の id と並びと名前は IA 設計書から取り、phase 0 で `shell.js` に固定する。
- feature は `shell.registerView(id, Component)` で中身を差し込む。宣言されていない id で登録すると throw する。
- 宣言されているのに登録が無い view は「準備中」と表示する。入れ替えの条件では 0 件でなければならない(§11.3)。
- 接続表示は store の `conn` から描く。旧の接続帯 `#harness-conn-banner` は明色で(`style.css:291-303`、session:N2)、`#status` pill と内容が重なっている(VR 不統一 11)。どう見せるかは IA 設計書が決め、色は tokens.css の役割トークンから取る。

### 4.11 `next/index.html` の中身(phase 0 で固定する)

1. `<script type="importmap">` に次の 3 つ。

   ```
   preact       → /static/vendor/preact/preact.mjs
   preact/hooks → /static/vendor/preact/hooks.mjs
   htm          → /static/vendor/preact/htm.module.js
   ```

2. `<link>` を 9 本。`/static/xterm.css`、`/static/next/kit/tokens.css`、`/static/next/kit/kit.css`、`/static/next/kernel/shell.css`、`/static/next/{tasks,session,manage,data}/<unit>.css`。
3. classic script を 13 本。`/static/wasm_exec.js`、`/static/xterm.js`、`/static/addon-fit.js` と、§4.7 の 10 本。
4. `<script type="module" src="/static/next/app.js">`。

phase 1 ではこのファイルを編集しない(§12.3)。

## 5. kit(Preact component)

旧設計の API(DOM を返す factory 関数: `uiButton` / `createDialog` / `wireDialog` / `confirmDialog` / `promptDialog` / `uiRow` / `uiCard` / `uiBadge`)を、次の理由で Preact の component に置き換える。

- **DOM factory は呼ぶたびに新しい node を作る。** 差分描画の中で使うと、毎回 node が替わり、§1.1 の問題が戻る。
- **`wireDialog` が要らなくなる。** これは既存の静的 `<dialog>` に後から噛ませるための関数だった。`next/` には静的 dialog が無い。
- **旧設計 D6 の「触った時に移す」は前提が変わった。** あれは旧画面の段階移行のための規則である。本書では旧画面を移さず、入れ替える(D4)。

| component | props | 守ること(根拠) |
|---|---|---|
| `Button` | `variant: "default" \| "primary" \| "danger" \| "ghost"`、`size: "md" \| "sm"`、`onClick`、`disabled`、`title`、`busyLabel` | `type="button"` を必ず付ける。`onClick` が Promise を返したら、settle まで disabled にする(旧設計 D3)。mobile では高さ 44px 以上(`min-height: 2.75rem`)。VR 不統一 1(ボタンの見た目が 11 種、主操作が一番目立たない) |
| `Dialog` | `open`、`onClose(reason)`、`title`、`size: "sm" \| "md" \| "lg" \| "full"`、`actions: VNode[]`、`dismissible`(既定 true。`form` を持つと既定 false) | native `<dialog>` の `showModal()` を呼ぶのは `next/` でこのファイルだけ(§9.1)。footer は `flex-wrap: wrap` で、`justify-content` は wrap 後も左にはみ出さない `flex-end` + `min-width: 0` にする(§1.4)。mobile では全幅 sheet にし、size の幅指定より優先させる(VR 不統一 2: `.schedules-modal` の幅が mobile の全幅に勝っていた)。閉じるボタンは header 右の ✕ に固定する(VR 不統一 4) |
| `askConfirm` / `askText` | `({title, message, danger, confirmLabel})` → `Promise<boolean>`、`({title, message, defaultValue, placeholder, validate})` → `Promise<string \| null>` | native `confirm` / `prompt` / `alert` を置き換える。host は shell が 1 つ持つ。§1.3 の 45 箇所と、VR 不統一 3 |
| `Row` | `id`(key)、`title`、`badges`、`meta: VNode[]`、`expanded`、`onToggle`、`children`(畳んだときは描画しない) | D9。`expanded` の状態は親が task id を key に持つ。そのため poll をまたいでも開閉が保たれる。meta は文字列の連結ではなく VNode の配列で受ける(VR 不統一 6) |
| `Card` | `title`、`badges`、`accent: "info" \| "warn" \| "error" \| "ok"`、`actions`、`children` | 旧設計の `uiCard` と同じ範囲(複数要素のブロック) |
| `Badge` | `tone: "neutral" \| "ok" \| "warn" \| "danger" \| "info" \| status 名` | 状態色は `taskStatusColor`(`main.js:8489-8498`)と `stateBadgeColor`(`task_models.js:76-86`)の値を tokens で引き継ぐ。badge は Detached / Running の状態色を避ける(`task_models.js:76-82`) |
| `Field` | `label`、`input` / `select` / `textarea` | 旧設計に無かった。追加の根拠: textarea の配色が 5 通りあり、3 つが白背景(VR 不統一 7)。`<select>` の最長 option がページを横に広げた(`input, select { max-width:100% }` で直した。0b7244ab) |
| `clipboard.writeText(text)` / `selectNodeText(node)` | — | §8 の 3。component ではない関数 |

- kit は `vendor/` と kit の中だけを import する。kernel にも feature にも依存しない(§9.2)。
- kit を変えるのは kernel / kit の作業者だけである(§12.3)。

## 6. CSS の方針

### 6.1 142 トークンの扱い

- tokens の 142 変数は「値 1 つにつき名前 1 つ」で、役割をまだ持たない(`19cacb8b` の commit message)。
- `next/kit/tokens.css` は**役割トークン**だけを定義する。値は 142 値の中から選ぶ。
- 本書で固定する役割と値(現行のどこで使われているかを根拠にした):

| 役割 | 値(tokens の名前) | 根拠 |
|---|---|---|
| `--bg` | #1e1e1e(`--bg`) | body の背景 |
| `--fg` | #d4d4d4(`--fg`) | body の文字 |
| `--surface` | #252526(`--neutral-252526`) | panel の背景(VR 不統一 12 に列挙) |
| `--surface-2` | #2a2a2a(`--gray-2a2a2a`) | dialog のボタン、textarea の多数派(VR 不統一 1、7) |
| `--border` | #444444(`--gray-444444`) | header の下線ほか |
| `--border-soft` | #333333(`--gray-333333`) | 区切り線 |
| `--muted` | #888888(`--gray-888888`) | Succeeded / Cancelled の状態色、静かな badge |
| `--accent` | #264f78(`--blue-264f78`) | 選択中の背景(VR 不統一 1 の 5 種の 1 つ) |
| `--status-running` | #22dd55(`--green-22dd55`) | `taskStatusColor` の Running |
| `--status-detached` | #e5c07b(`--orange-e5c07b`) | 同じく Detached |
| `--status-failed` / `--danger` | #f14c4c(`--red-f14c4c`) | 同じく Failed。`stateBadgeColor` の attention |
| `--status-other` / `--info` | #61afef | 同じく default。**この値は 142 値に無い**。`main.js` と `task_models.js` の JS の中にだけあり、style.css には無い(`grep -c 61afef webui/static/style.css` → 0)。tokens.css にそのまま追加する |
| `--danger-border` | #aa4444(`--red-aa4444`) | `.task-action.danger`(`style.css:357`) |
| `--warn-bg` / `--ok-bg` / `--error-bg` | 明色の帯 #fff3cd / #d4edda / #f8d7da は使わない。暗色の #3a2f10 / #1e4628 / #5a1a1a(`--orange-3a2f10`、`--green-1e4628`、`--red-5a1a1a`)を使う | 明色の帯は暗い配色の制約に反する(session:N2) |

- 上の表にない色が要るときは、kit / kernel の作業者に役割の追加を頼む(§12.3)。feature の CSS は `var(--role)` だけを書く。
- 旧設計 D5 の「色の直書きを部品 CSS に 1 つも置かない(フォールバックの `#hex` も含む)」を `next/` 全体に広げる。例外は `tokens.css` だけで、§9.1 で検査する。
- 旧 `style.css` は触らない。`19cacb8b` は main に land していない。それを land するかどうかは本書の範囲の外である。新の役割の値は commit message に列挙された値から取っているので、land に依存しない。

### 6.2 co-located CSS

- 各単位は自分の `<unit>.css` を 1 つだけ持つ。
- class 名は次の接頭辞で始める。

| 単位 | 接頭辞 |
|---|---|
| kernel | `shell-` |
| kit | `kit-` |
| tasks | `tasks-` |
| session | `session-` |
| manage | `manage-` |
| data | `data-` |

- 例外は 3 つ:
  - `:root` は `tokens.css` だけに書く。
  - `[hidden]` と要素 selector(`button`、`dialog` など)は `kit.css` だけに書く。
  - xterm の class(`.xterm*`)は `session.css` から触ってよい。
- graph.js が生成する class(`.ct-*` ほか)は data.css と tasks.css が持つ。旧 `style.css` の該当 rule を写す。そのため接頭辞の検査では、graph.js の class を除外する一覧を `kernel/structure_test.mjs` に置く。
- CSS module script(`import sheet from "x.css" with {type:"css"}`)は使わない。`<link>` で読む。理由: CSS module script は Chromium 以外では動かない。対象ブラウザは §15 U3 で決める。`<link>` はどのブラウザでも動く。

### 6.3 旧 style.css との共存

- 新旧は別のページである。
  - `/` は `webui/index.html`(`server/server.go:1166-1178`)。
  - 新は `/static/next/index.html`。301 で `/static/next/` に移り、`#psk=` は保たれる(spike 項目 1)。
- 新のページは `style.css` を読み込まず、旧のページは `next/` の CSS を読み込まない。そのため cascade は交わらない。
- 共有するのは vendor の `xterm.css` だけである。

## 7. 単位の内部の作り方

feature の中は次の 3 層に分ける。この規則は §9 で一部を検査する。

| 層 | ファイル | import してよいもの | test |
|---|---|---|---|
| model | `*_model.js` | `kernel/classic.js` だけ | `node --test` で単体テストする(§10) |
| view | `*.js` | Preact、htm、kit、kernel、自単位 | Node では検査しない。ブラウザの検査は §11.3 |
| 登録 | `index.js` | 自単位、kernel | 構造の test(§9) |

- 表示用の文字列(meta の各項目、badge の文言)は model で作り、view は並べるだけにする。
- 例: tasks:B6 の約 20 項目を連結した meta 行は、model が `[{label, value, tone}]` を返し、view が badge と text に描く。
- 「0 も表示する」規則(`main.js:8612-8659`、memory の Never elide a zero)は model の test で固定する。

## 8. 持ち越す挙動の置き場(各 1 か所)

| # | 挙動 | いまの実装 | 新しい置き場(1 か所) | 壊れたときに観測できる失敗 |
|---|---|---|---|---|
| 1 | 共有 xterm の単一書き手 | Go: `cli/open_interactive_wasm.go:63-79`(singleton と `interactiveGen`)、`:327-338`(古い gen は書かない)、`:146-148`(Stream は xterm に載せない)。JS: `main.js:4923`(唯一の `new Terminal`)、`:4932`(`harness_xtermWrite`)、`:5681`(`showTerminalView`)、`attachEpoch`(`:5098, 5131, 7057, 7241`) | Go 側は変えない。JS は `session/terminal.js` に置く: 共有の `Terminal`、`attachEpoch`、表示の切替口 `showTerminal`、resize の重複抑止(`lastCols/lastRows`、`main.js:4948-4985, 5257-5273`)。hook の受け手は `kernel/hooks.js` の exclusive。preview / grid は `session/pane.js` の使い捨て xterm + `previewStart`(cowrite) | (a) `harness_xtermWrite` に 2 つ目の受け手 → hooks.js が throw する。(b) `new Terminal(` が `next/` で 2 か所(terminal.js 1、pane.js 1)以外に増える → §9.1 のラチェットが落ちる。(c) session §6 の T8(resume の 2 経路が `attachEpoch` を進めない)は、`resumeOneClick` も `showTerminal` を通すことで 1 経路にする。session の test が「`showTerminal` が epoch を進めずに attach を始める経路がない」ことを `session/terminal_model.js` で検査する |
| 2 | 再接続 | classic `reconnect.js`(全 100 行)、`cmd/harness-webui-wasm/reconnect.go`。配線は `main.js:258-342, 482-494, 3313-3334, 6919-6931, 7772` | 判断のロジックは classic `reconnect.js`(再利用、D6)。配線は `kernel/connection.js`(§4.1)と `kernel/snapshot.js`(§4.2)。pane の再開は `session/pane.js` が classic `resumePanes` で行う | (a) `reconnect_test.mjs` の 9 件(既存。classic のまま検査される)。(b) `kernel/connection_test.mjs`: fake bridge で `connected` の後に `registerOnConnected(fn)` → fn が即時に 1 回呼ばれる。`connect` の Promise が解決しなくても shell の描画と `register()` が進む |
| 3 | plain ws の clipboard fallback | `writeClipboardText`(`main.js:4090-4114`)、`selectNodeText`(`main.js:4119`)。画像コピーは https が要ると明示(`main.js:4143-4150`) | `kit/clipboard.js`(移植。関数本体は同じ分岐: `navigator.clipboard && isSecureContext` → 失敗または非 secure なら `execCommand("copy")`、textarea は画面内に置き opacity 0) | `next/` で `navigator.clipboard` が `kit/clipboard.js` 以外に現れる → §9.1 が落ちる(`clipboard_test.mjs:26-39` は `static/` の直下しか走査しないので、`next/` は検査しない) |
| 4 | keep-awake | `main.js:46-168`(Wake Lock → 無音の音声 track 付き video を unmuted で再生。`makeVideo` `:55-80`、muted にしない理由 `:57-65`) | `kernel/keepawake.js`(移植)。ボタンは shell。`keepawake.webm` / `.mp4` は既存のファイルを使う | `kernel/keepawake_test.mjs`: stub の video 要素で `muted === false`、`volume === 1`、`display` が `none` でない。実機の確認は memory の手順(`webkitAudioDecodedByteCount>0` ほか)で、入れ替え前に 1 回行う(§11.3) |
| 5 | board の seq(64 bit の 10 進文字列 + BigInt) | Go: `main.go:2715-2718`。JS: classic `board.js` の `boardMinSeq` / `boardOlderCursor`(`board.js:20, 106`) | classic `board.js`(再利用)。`data/board_model.js` は seq を文字列のまま持ち、比較は classic の関数に任せる | (a) 既存の `board_*_test.mjs` 5 ファイル。(b) `data/board_model_test.mjs`: seq "18446744073709551615" が往復で変わらない。`data/board*.js` に `Number(` / `parseInt(` / `parseFloat(` を書くと §9.3 C3 が落ちる |
| 6 | HTML preview の sandbox iframe | sandbox の値 `PREVIEW_SANDBOX_BASE = "allow-scripts allow-forms allow-pointer-lock"` と `PREVIEW_SANDBOX_INTERRUPTING`(`main.js:2507-2508`)、`setAttribute("sandbox", …)`(`main.js:3875`)、message の中継と `ev.source` の照合(`main.js:4024-`)、pin の解放と `revokeObjectURL`(`main.js:3771, 3991`)。shim は classic `files.js`(`previewShimSource` `:565`、`previewFetchTargetAllowed` `:520`) | iframe の生成・message の中継・pin の寿命は `data/preview.js`(移植)。sandbox の 2 つの文字列は `data/preview_model.js` に 1 回だけ書く。shim は classic `files.js`(再利用) | (a) 既存の `preview_test.mjs`(shim と許可判定)。(b) `data/preview_model_test.mjs`: sandbox の文字列が上の 2 値と一致する。interrupting は opt-in のときだけ付く。(c) `next/` で `sandbox` 属性を書く箇所が `data/preview.js` 以外にあれば §9.1 が落ちる |
| 7 | 53 bit の capability 演算 | classic `task_models.js:838-844`(`capBig` / `capHas` / `capOr` / `capXor`、BigInt で計算して Number に戻す)。上限は `runner/protocol/capability_width_test.go` の `TestCapabilityStaysExactInTheWebUI` | classic `task_models.js`(再利用)を `kernel/classic.js` から import する | (a) Go の test(既存)。(b) §9.3 C2: `next/` で caps / bits / mask を含む識別子に `& \| ^` を使うと落ちる |
| 8 | credential の secret を 1 回だけ見せ、保持しない | `main.js:1482-1485, 1669-1671, 1698-1737`(dialog の中に 1 回だけ出し、閉じたら DOM から消す)、`main.js:4888-4897`(cmdline 経由の更新は表示中の secret を置き換えない) | `manage/credentials.js` の secret 表示 component の local state だけ。store・prefs・command panel への出力・`console` に渡さない。cmdline からは intent `showCredentialSecret` で同じ component を開く | `manage/credentials_test.mjs`: fake bridge で発行 → `getState()` の JSON に secret の文字列が含まれない、`prefs` の書き込みが 0、`echo` に渡った文字列に含まれない。§9.3 C4: `secret` を含む識別子が `manage/credentials.js` と `kernel/command.js`(intent への受け渡し)以外に現れると落ちる |
| 9 | 再付与は開いた値を全て書き戻す | `main.js:6645-6656`(override の行を task の値で初期化する。空のまま適用すると消える)、`:6775-6787`(delegation と limits は変えたときだけ送る) | `manage/regrant_model.js` の純関数 `regrantRequest(task, edited)` | `manage/regrant_model_test.mjs`: 触っていない scope-for と grant condition は request にそのまま入る。delegation と limits は変えたときだけ入る。何も変えなければ request は task の値と等価になる |

## 9. 強制の仕組み(test)

全て `node --test` で走り、`make js-test`(D11)に入る。ファイルは `next/kernel/structure_test.mjs` と `next/kernel/ratchet_test.mjs`。

### 9.1 ラチェット式の件数検査

基準値と**一致**しなければ落ちる。増えたら落ちるのは当然として、減ったときも落ちる。その場合は、同じ commit で基準値を下げる。

一致にした理由: 「以下」にすると、後の変更が元の件数まで黙って戻せる。旧設計 §5-3 は「減る方向は通す」だったが、ここで変える。

| 対象 | パターン | 基準値 |
|---|---|---|
| 旧アプリ JS 13 ファイル(§1.3 の `$APP`) | `document\.createElement\(` | 438 |
| 同上 | `\.innerHTML\s*=` | 33 |
| 同上 | `\.showModal\(` | 25 |
| 同上 | native `confirm/prompt/alert`(コメント行を除く) | 45 |
| `next/**/*.js`(vendor を除く) | `createElement(` / `createElementNS(` / `innerHTML` / `insertAdjacentHTML` / `dangerouslySetInnerHTML` / native `confirm/prompt/alert` | 0 |
| `next/**/*.js` | `\.showModal\(` | 1(`kit/dialog.js`) |
| `next/**/*.js` | `new Terminal\(` | 2(`session/terminal.js`、`session/pane.js`) |
| `next/**/*.js` | `navigator\.clipboard` | `kit/clipboard.js` の中だけ |
| `next/**/*.js` | `window\.harness_` / `globalThis\.harness_` | `kernel/hooks.js` の中だけ |
| `next/**/*.js` | `window\.harness\b` / `globalThis\.harness\b` | `kernel/bridge.js` と `kernel/boot.js` の中だけ |
| `next/**/*.js` | `localStorage` / `sessionStorage` | `kernel/prefs.js` の中だけ |
| `next/**/*.js` | `setAttribute\(\s*["']sandbox` / `\.sandbox\s*=` / `sandbox=` | `data/preview.js` の中だけ |
| `next/**/*.{js,css}` | `#[0-9a-fA-F]{3,8}\b` / `rgba?\(` / `hsla?\(`(コメントを除く) | `kit/tokens.css` の中だけ |

旧 tree の基準値には、もう 1 つの役目がある。並走中に旧 UI へ文字列ベースの UI を足すと落ちる。operator が旧 UI に機能を足すと決めた場合(§15 U5)は、その commit で基準値を上げる。上げたことは diff に残る。

### 9.2 import の方向

`next/` の全 `.js` の `import … from "<spec>"` を集め、解決後の path の先頭ディレクトリで判定する。

| import する側 \ される側 | vendor(`preact`、`preact/hooks`、`htm`) | kernel | kit | 自単位 | 他の feature |
|---|---|---|---|---|---|
| `app.js` | ○ | ○ | ○ | — | 各 feature の `index.js` だけ ○ |
| kernel | ○ | ○ | ○(shell が dialog host と Button を描く) | — | × |
| kit | ○ | × | ○ | — | × |
| feature | ○ | ○ | ○ | ○ | × |
| feature の `*_model.js` | × | `kernel/classic.js` だけ ○ | × | `*_model.js` だけ ○ | × |

- 動的 `import(` は `next/` で 0 件にする。静的なグラフだけが検査できるからである。
- `kernel → kit` を許す。`kit → kernel` は × なので、2 つの間で循環は起きない。

### 9.3 その他の source の検査

| # | 検査 | 落ちる例 |
|---|---|---|
| B1 | 全単位の `bridgeFor` の宣言名が、`main.go` の `js.Global().Set("harness", js.ValueOf(map[string]any{` から `}))` までの key 162 個に含まれる。node の test が Go の source を読んで照合する | 存在しない名前、綴りの誤り |
| B2 | 各単位で facade の `harness.<name>` を呼ぶ箇所が、その単位の宣言に含まれる | 宣言せずに使った |
| B3 | 162 個のうち、どの単位も宣言していない関数を一覧で出力する。失敗にはしない。入れ替えの条件(§11.3)で台帳と照合する | — |
| H1 | `kernel/hooks.js` が定義する hook 名の集合が、Go の source 中の `"harness_[A-Za-z]+"` の集合(17)と一致する | Go 側で hook を足した・改名した |
| I1 | `provide(` / `invoke(` の第 1 引数が文字列 literal である。全ての `invoke` の名前が `intents.js` に宣言されている。`provide` は宣言された単位のディレクトリにだけある | 名前の綴り違い、別の単位による提供 |
| K1 | `kernel/command.js` が ctx に置く key の集合が、`cmdline.js` が読む `ctx.<key>` の集合(35)と一致する | cmdline.js に key が増えたのに ctx に無い |
| S1 | `defineSlice(unit, …)` の `unit` が、そのファイルの単位ディレクトリ名と一致する。同じ slice 名が 2 回ない | 他単位の slice を定義した |
| V1 | `shell.registerView(id` の id が `shell.js` に宣言された view である | 宣言外の view |
| X1 | 各 `<unit>.css` の class selector が単位の接頭辞で始まる(§6.2 の例外を除く) | 単位をまたぐ CSS の衝突 |
| C1 | `kernel/classic.js` が列挙する関数名を、`next/` の他のファイルが bare name で呼ぶ(`(^\|[^.\w])name\(`)なら、そのファイルに `kernel/classic.js` からの import がある | global を黙って使った |
| C2 | `next/` で `(caps\|Caps\|bits\|Bits\|mask\|Mask)\w*\s*[&\|^]` または `[&\|^]\s*\w*(caps\|Caps\|bits\|Bits\|mask\|Mask)` に一致する行が 0(`&&` / `\|\|` と、`&=` などの代入を除く) | caps を素の bit 演算子で扱った(bit 31 から壊れる) |
| C3 | `data/board*.js` に `Number(` / `parseInt(` / `parseFloat(` / 単項 `+` を seq に当てた行が 0 | 64 bit の seq を Number にした |
| C4 | `secret` を含む識別子が `manage/credentials.js` と `kernel/command.js` 以外に 0 | secret を他所へ持ち出した |
| P1 | §11.2 の台帳: `done` の行の `at` が、その file の中の定義(function / const / let / var、`modal_surface_test.go` の `definesEntryPoint` と同じ規則)を指す。`drop` の行は `decided: "operator YYYY-MM-DD"` を持つ | 実装していない行を done にした |

## 10. テスト戦略

### 10.1 make js-test との接続

`Makefile:179-189` の `js-test` の node 行の後に、次の 2 行を足す(D11)。

- 置く場所は、既存の `if command -v node …; then … fi` の 1 行の shell の中で、`\` でつなぐ。
- 理由: make は recipe の行ごとに別の shell を立てる。guard の行を分けると、guard の `exit` が guard だけを終わらせる(`Makefile:169-172` の comment)。

```make
	  test -n "$$(find webui/static/next -name '*_test.mjs')" || { echo "js-test: no next/ tests found"; exit 1; }; \
	  node --test 'webui/static/next/**/*_test.mjs'; \
```

- 引用符付きの glob を使うので、単位が test を足しても Makefile は変わらない。並行して作業しても Makefile で衝突しない。
- 一致が 0 件のときに黙って通らないようにする。`Makefile:176-178` の comment は、「node が無い」で skip した結果、失敗している test が成功として扱われた実績を書いている。

### 10.2 DOM に依存しないロジックの単体テスト

- 対象は `*_model.js` である(§7)。
- `kernel/classic.js` を通して classic の関数を使う model の test は、先頭で `import "../kernel/testing/classic_env.mjs";` を書く。
  - この helper は §4.7 の classic ファイルを `vm.runInThisContext` で読み込み、`function` 宣言を global object に載せる。
  - phase 0 で、`capHas` がこの helper の後に `globalThis` から読めることを test で示す。
- wasm の本物の関数が要る model は、既存の `harness_env.mjs` の `loadPage` で bridge を得る。例: `parseCommand`、`scopeSpec`、`orderTasks`。`js-test` は `webui-build` に依存している(`Makefile:179`)ので、main.wasm はある。
- DOM の描画は Node では検査しない(spike 項目 6)。ブラウザでの検査は §11.3 の手順で行う。

### 10.3 旧 test が main.js の名前を固定していることへの対処

並走中は旧 test を 1 行も変えない。旧 UI を保つので、そのまま通る。入れ替えの commit(§11.4)で、次の 4 つを同時に直す。

| 固定しているもの | 位置 | 入れ替えのときの直し方 |
|---|---|---|
| `cli/verb/table.go` の WebUI の `At:` 97 行(`webui/index.html#id` 85 行、`webui/static/main.js:Symbol` 12 行。`grep -cE 'At:\s*"webui/' cli/verb/table.go` → 97) | `TestModalSurfaceEntryPointsExist`(`cli/verb/modal_surface_test.go:24`) | 全行を `webui/static/next/<unit>/<file>.js:<Component>` に書き換える。Preact の component は `function X(` の定義なので、`definesEntryPoint` の `.js` 規則(`modal_surface_test.go:68-73`)で解決できる。html の `#id` 形式は使わない(id は JS の中にある) |
| `clipboard_test.mjs:26-39`(`main.js` の `writeClipboardText` を探す) | — | `next/kit/clipboard_test.mjs` が同じ検査を `next/` に対して行う。旧ファイルは main.js と一緒に消す |
| `harness_env.mjs:93-102`(`index.html` の defer script を読み、main.js が最後であることを要求する) | `cmd_test.mjs` ほかが使う | 読む対象を新しい `webui/index.html` の classic script の並びに変える。main.js の検査を削る |
| `Makefile:181-188` の明示リスト | `js-test` | 旧ファイルの test のうち、消したファイルを検査するものを外す |

## 11. 段階的な納品の手順(D4。PROPOSED、§15 U1)

### 11.1 手順

| 段階 | すること | 終わりの条件 |
|---|---|---|
| S0(phase 0) | §12.1 の範囲を 1 人で作る | §12.1 の完了条件 |
| S1(phase 1) | 4 feature を並行して作る。各自が自分の `parity.json` の行を `done` にしていく | 各単位の台帳に `todo` が無い |
| S2 | operator が `drop` の候補を行ごとに判断する(§15 U4) | 台帳の全行が `done` か `drop` |
| S3 | operator が `/static/next/` を日常の操作に使う(§15 U2) | U2 で決めた期間に、parity に関わる不具合の報告が残っていない |
| S4 | 入れ替えの commit(§11.4) | §11.3 の全条件 |

### 11.2 parity 台帳

**範囲:**

- 内: 4 棚卸しの全行で、計 219 行(tasks 85 + manage 56 + session 49 + data 29)。
- 外: 棚卸しに無い新機能(IA 設計書が足すもの)。新機能は台帳ではなく、IA 設計書の受け入れ条件で扱う。

**形式:** 単位ごとに `next/<unit>/parity.json`。1 行の形は次のとおり。

```json
{"src": "tasks:A6", "what": "id で開く", "status": "todo|done|drop",
 "at": "webui/static/next/tasks/id_open.js:IdOpen", "decided": null, "dup_of": null}
```

- 単位をまたいで同じものを指す行は、片方に `dup_of` を付ける。例: tasks:F5 = manage:#46 = data:#12。
- phase 0 で 4 棚卸しから 219 行を作り、§3 の割り当てで 4 ファイルに分ける。
- 行の `what` は棚卸しの「機能」列を写す。file:line は写さない。行番号は旧 code のもので、新では意味を持たない。

### 11.3 入れ替えの条件(全て満たす)

1. 台帳の全行が `done` か `drop` である。`drop` は全て `decided` を持つ(§9.3 P1)。棚卸しの判定の数え方は「drop 0 は使用データが無いという意味で、全部要るという意味ではない」なので、drop は operator が決める。
2. B3 の未宣言の関数一覧の各関数が、台帳のどれかの `drop` の行に対応するか、旧 UI でも呼ばれていない。旧 UI で呼ばれているかは `grep -oE 'harness\.[a-zA-Z]+' webui/static/*.js` で判定する。
3. §4.6 の宣言済み intent が全て提供されている。§4.10 の宣言済み view が全て登録されている。
4. `make js-test` が通る(§9 の全検査と、全単位の model test)。
5. 390px と 1280px の自動検査で、0 件である:
   - 全 view と全 dialog で `documentElement.scrollWidth > clientWidth`。
   - 開いた `<dialog>` の `scrollWidth > clientWidth`。
   - 可視の button の `right > innerWidth` または `left < 0`。
   - `[hidden]` 付き要素の computed `display` が `none` でない。

   - 判定は `next/kernel/layout_check.js` の関数 1 つにまとめる。ページの中で評価する関数で、入力は `document`、出力は違反の一覧である。
   - 巡回する view と dialog の一覧は、shell の view の宣言と intent の宣言から作る。
   - 実行の手段は §15 U6 で決める。

6. 実機での確認を 1 回行う:
   - keep-awake(§8 の 4)。
   - plain http での clipboard(§8 の 3)。
   - 対象ブラウザ(§15 U3)での起動と接続。

### 11.4 入れ替えの commit(1 人、1 commit)

1. `webui/static/next/index.html` の中身で `webui/index.html` を置き換え、`next/index.html` を消す。全参照は絶対 path なので、ファイルの中身は変えない(D5)。
2. `webui/static/main.js`、`webui/static/style.css`、`selects.js`、`overview.js` を消す。
   - §4.7 の 10 ファイルは消さない。`webui/index.html` が読み込み続ける。
   - classic ファイルのうち `kernel/classic.js` が 1 つも参照しないものは、同じ commit で消す。§9 に「`index.html` が読む classic script は全て classic.js が参照する」という検査を足す。
3. §10.3 の 4 つを直す。
4. §9.1 の旧 tree の 4 行の基準値を削る。旧 tree が消えるからである。
5. 検証は `make js-test` と `go test ./cli/verb/`。landing は `scripts/land.py` の手順に従う。
6. live の server は `--webui-dir` で動いているので、反映はブラウザの再読み込みである。server の再起動は要らない。

戻すときは、この 1 commit を `git revert` する。旧ファイルの削除と新の配置が同じ commit にあるので、revert 1 回で旧の状態に戻る。

## 12. 分担

### 12.1 phase 0(1 人)

**範囲:**

- `kernel/` と `kit/` の全ファイル。
- `next/app.js` と `next/index.html`(§4.11 の内容で固定する)。
- 4 feature の雛形: 空の `index.js`、`bridge.js`、空の `<unit>.css`、`parity.json`(219 行を分けたもの)。
- §9 の全検査と、Makefile の 2 行。
- shell の view の宣言(IA 設計書から)と、intent の宣言(§4.6)。

**完了条件:**

- 4 feature が空のまま、`make js-test` が通る。
- dummy-harness の上で `/static/next/` を開くと、shell が全 view を「準備中」として描く。
- 接続表示が connected になり、`refreshSnapshot` intent で `store.snap.tasks` が埋まる。
- 390px の自動検査が shell で 0 件である。

### 12.2 phase 1(4 人が並行)

| 単位 | 書いてよいファイル | 他の単位から受け取るもの(intent) | 他の単位に出すもの(intent) |
|---|---|---|---|
| tasks | `next/tasks/**` | `showTerminal`、`reattach`、`openChatFor`、`openSessionPreview`、`openGridSet`、`openWatchMenu`、`openRecords`、`openTranscripts`、`resumeOneClick`(session)/ `openResumeDialog`、`openRegrant`、`openParent`、`renameTask`、`openSchedules`、`openIssues`、`openCredentials`、`revokeCredential`、`openActionRun`(manage)/ `openFiles`、`openGit`、`execToOutput`(data) | `revealTask`、`openTaskActions`、`showInTree`、`enterReach`、`showWhatIf` |
| session | `next/session/**` | `openSession`(manage)、`openTaskActions`、`revealTask`(tasks) | `showTerminal`、`reattach`、`openChatFor`、`openSessionPreview`、`openGridSet`、`openWatchMenu`、`openRecords`、`openTranscripts`、`resumeOneClick`、`overviewView` |
| manage | `next/manage/**` | `showTerminal`、`openChatFor`(session)、`showInTree`、`showWhatIf`(tasks)、`execToOutput`(data) | `openSession`、`openResumeDialog`、`openRegrant`、`openParent`、`renameTask`、`openSchedules`、`openIssues`、`openCredentials`、`revokeCredential`、`openActionRun`、`showCredentialSecret` |
| data | `next/data/**` | `revealTask`、`showInTree`、`showWhatIf`(tasks)、`openRegrant`(manage) | `openFiles`、`openGit`、`openFilePreview`、`connsView`、`forwardLsView`、`execToOutput` |

- 提供する側は、phase 1 の最初の commit で、全 intent に `provide` を置く。中身が無い間は kit の Notice で「準備中」を出す。
- 受け取る側は、相手の進み具合を待たずに `invoke` を書ける。

### 12.3 衝突しやすいファイルと、その扱い

| ファイル | 衝突の理由 | 扱い |
|---|---|---|
| `next/index.html` | 全単位の CSS と script が並ぶ | phase 0 で 9 本の link と 13 本の script を全部置く。phase 1 では編集しない |
| `kernel/intents.js`(宣言) | 新しい intent を足したくなる | kernel の作業者だけが編集する。feature は依頼する |
| `kernel/classic.js`(列挙) | 新しい classic 関数を使いたくなる | 同上 |
| `kernel/shell.js`(view の宣言) | view の追加 | 同上。view の並びは IA 設計書の変更として扱う |
| `kit/*`、`kit/tokens.css` | 部品の variant、色の役割の追加 | 同上。feature は kit を組み合わせた component を自単位の中に作ってよい |
| `kernel/command.js` | ctx の key | feature は `command.contribute` で自単位から登録する。command.js は編集しない |
| `Makefile` | test の追加 | glob なので編集しない(D11) |
| `cli/verb/table.go` | `At:` の書き換え | 入れ替えの commit だけで触る |
| `parity.json` | 進捗の更新 | 単位ごとに別ファイル |
| `webui/static/*.js`(旧) | 旧 UI の修正 | §9.1 の基準値と一致させる。旧 UI のバグ修正で件数が変わったら、同じ commit で基準値を直す |

## 13. spike の未解決を閉じる

| 未解決 | 結論 | 状態 |
|---|---|---|
| Preact 11 か 10 か | 11.3.0。operator の決定(2) が版を名指ししている。spike で 11.3.0 の ESM 構成(`dist/preact.mjs`、`hooks/dist/hooks.mjs`)で描画と hook の動作を確認済み | DECIDED(operator, 2026-12-09) |
| import map | `next/index.html` の 1 か所に置き、全 module script より前に書く(§4.11)。node test は `*_model.js` が preact を import しないことで import map を不要にする(§9.2 の表で model → vendor は ×) | PROPOSED |
| Chromium 以外 | spike は HeadlessChrome 159 だけで確認した。import map が要る版は Firefox 108+ と Safari 16.4+。operator の手元のブラウザの種類と版は、どの入力にも書かれていない | USER decision(§15 U3) |
| boot.js が main.js の起動を複製している | 複製のままにする(D7)。範囲は §4.1 の 9 行で固定する。並走中に main.js 側の起動を直したら、同じ commit で `kernel/connection.js` も直す。入れ替えの commit で main.js が消え、複製も終わる | PROPOSED |

## 14. 受け入れ条件

1. §11.3 の 6 条件(台帳の全行、bridge・intent・view の充足、`make js-test`、390px と 1280px の自動検査、実機での確認)。
2. §8 の 9 挙動それぞれの「観測できる失敗」の test が、`make js-test` に入っていて通る。実機の項目は §11.3 の 6 で行う。
3. §1 の 4 つの痛みが、構造の上で再発しないこと。

| 痛み | 構造上の対処 | 検査 |
|---|---|---|
| 行が動く・作り直す | key 付きの差分描画 | D8 と §9.1。`innerHTML` などは `next/` で 0 |
| sheet が常に全部開いている | 畳んだ内容を描画しない | D9、kit の `Row`。§11.3 の 5 で `[hidden]` の computed display も検査する |
| 文字列ベースの UI | kit の部品 | §9.1(`createElement` が 0、native dialog が 0) |
| スマホで押せない | `Dialog` の footer が wrap する | §11.3 の 5 |

既定の並び順(activity のままにするか)は導線の決定なので、IA 設計書が決める。本書の構造は、並びを `orderTasks(mode, ids)`(`main.go:1744`)の mode 1 つで切り替えられるようにしておく。

## 15. USER decision

### U1. 段階的な納品(新旧の並走)を採るか

| 選択肢 | 中身 | 利 | 害 |
|---|---|---|---|
| A(推奨) | `/static/next/` で並走し、§11.3 の条件で 1 commit で入れ替える | 旧 test(§10.3)と旧 UI を並走中に壊さない。operator は新を試しながら旧で仕事を続けられる。入れ替えは revert 1 回で戻せる | 並走中は起動の処理(§4.1)が 2 つある。旧 UI に入れた修正は新に写す必要がある(U5) |
| B | branch の上で作り、完成してから一度に入れ替える | 並走の手間が無い | 完成まで operator が新を触れない。§10.3 の 4 つの直しと全 feature が 1 回の land に乗る |
| C | 画面ごとに旧を新へ置き換える(旧の index.html に新の component を埋める) | 早く一部が見える | 旧 `style.css` と新の CSS が同じページで交わる(§6.3 が成り立たない)。旧 main.js の closure と store の二重管理が起きる |

### U2. 入れ替えの前に operator が新を試す期間

| 選択肢 | 利 | 害 |
|---|---|---|
| A(推奨): 1 週間、日常の操作を新で行う | 台帳に無い使い方(棚卸しは使用頻度を測れていない)が表に出る | 入れ替えが 1 週間遅れる |
| B: 期間を置かず、§11.3 の 1〜6 だけで入れ替える | 早い | 使用データが無い機能の抜けが、入れ替えの後に見つかる |
| C: operator が期間を都度決める | 柔軟 | 入れ替えの時期が読めず、phase 1 の作業者の解放が遅れうる |

### U3. 対象ブラウザ

| 選択肢 | 利 | 害 |
|---|---|---|
| A: Chromium 系だけ(Windows の Chrome / Edge、Android の Chrome) | 確認は spike と同じ環境で済む | iPhone / iPad で使っているなら、入れ替えの後に動かない可能性がある(未確認) |
| B(推奨): A + iOS / iPadOS Safari 16.4 以上 | import map の下限(16.4)を満たす端末なら動く見込み。§11.3 の 6 に Safari 実機の確認を 1 回加えるだけ | 実機の確認が要る。Safari の `visualViewport` の挙動は未確認(session:T2) |
| C: B + Firefox | 網羅 | 確認の手間が増える。operator が Firefox を使っているという情報は入力に無い |

### U4. drop の判断の仕方

棚卸しの drop の候補は 3 行ある: tasks:G3(`taskActivityMs` の JS の写し)、session:N3(「connected」を 1.5 秒出す帯)、redo の中の重複した入口(manage §3)。使用頻度のデータは全行で無い。

| 選択肢 | 利 | 害 |
|---|---|---|
| A(推奨): phase 1 の終わりに、台帳の drop の候補をまとめて 1 回判断する | 判断が 1 回で済む。根拠(棚卸しの行)を並べて見られる | phase 1 の作業者は、候補の行も実装するか、保留にして待つことになる |
| B: 候補が出るたびに判断する | 作業者が待たない | operator への問い合わせが分散する |

### U5. 並走中に旧 UI へ機能を足すか

| 選択肢 | 利 | 害 |
|---|---|---|
| A(推奨): 旧 UI はバグ修正だけにする。新機能は新にだけ入れる | 新への写し漏れが起きない。§9.1 の旧 tree の基準値がそのまま凍結として働く | 入れ替えまで、新機能は `/static/next/` でしか使えない |
| B: 旧と新の両方に入れる | 旧だけを使う operator にも新機能が届く | 実装が 2 回になる。写し漏れは台帳に載らない(台帳は棚卸しの時点の行だけ) |

### U6. 390px の自動検査を何で回すか

前提:

- repo には `package.json` が無い。
- `Makefile:166-167` は「No packages -- node --test and node:vm ship with the runtime」と書いている。
- 判定の関数(`kernel/layout_check.js`)はどの選択肢でも同じで、違うのはブラウザを動かす手段だけである。

| 選択肢 | 利 | 害 |
|---|---|---|
| A(推奨): dummy-harness + Playwright MCP で回す手順を `.claude/skills/` に固定し、agent が入れ替えの前と各 phase の終わりに実行する | repo に Node の依存が入らない。spike と visual 監査が同じ手段で既に動いている | CI では回らない。手順を飛ばすと検査されない |
| B: `scripts/` に Playwright の npm 依存の script を置き、`make webui-layout-check` という別の target にする | 1 コマンドで回る。CI に載せられる | `package.json` か外部への Playwright の導入が要る。`Makefile:166-167` の方針と食い違う |
| C: B を `make js-test` に入れる | 毎回強制される | Windows の runner を含む全環境で Chromium が必須になる(`Makefile:164-166` は node が無い環境でも `make test` を通すと書いている) |

## 16. リスク

| リスク | 観測できる失敗 | 対処 |
|---|---|---|
| classic script を `vm.runInThisContext` で読んだとき、Node で `function` 宣言が global に載らない | phase 0 の `classic_env` の test(`capHas` が読める)が落ちる | classic.js の列挙を、test helper が `globalThis` に明示的に代入する形に変える。この test は phase 0 の完了条件に入っている |
| graph.js(classic)が DOM を直接組むので、Preact の再描画と競合する | tree の図が poll のたびに消える、または二重に描かれる | graph.js に渡す container は Preact が子を持たない `div` にする(component は `ref` だけを持つ) |
| 旧 UI の修正が新に写らない(U5 が B のとき) | 台帳に無い差が入れ替えの後に見つかる | U5 の A を推奨する |
| IA 設計書の view の並びが phase 0 の後に変わる | `shell.js` の宣言の変更が、phase 1 の作業中の view の登録と衝突する | view の id は並びと独立に宣言する。並びの変更は `shell.js` の配列 1 つの変更に閉じる |

## 17. phase 0 の実装で見つかった食い違い(2026-12-09 追記)

phase 0 を実装したときに、本書と実際の制約が食い違った箇所の記録である。上の本文は書き換えていない。

### 17.1 決定状態の更新

| 項目 | 状態 |
|---|---|
| U1(段階的な納品)= A: `/static/next/` で並走し、条件を満たしたら 1 commit で入れ替える。D4 はこれで決まった | DECIDED(operator, 2026-12-09) |
| U5(並走中の旧 UI)= A: 旧 UI はバグ修正だけにする | DECIDED(operator, 2026-12-09) |
| U2、U3、U4、U6 | 未決のまま |

### 17.2 食い違いと、実装でしたこと

| # | 本書の記述 | 実際の制約(根拠) | 実装でしたこと |
|---|---|---|---|
| A1 | 本書は router を決めていない。IA 設計書 N9 は `#/task/<id>` の形を例に挙げている | wasm は dial のたびに、つまり persist loop の再接続のたびにも、`location.hash` を query として読み、`psk=` を取る(`cli/client.go:176` の `resolveBinderPSK()` → `cli/psk_js.go:14-26`)。route で fragment を置き換えると `psk=` が消え、次の再接続で認証に失敗する | route は fragment の中で `psk=` の隣に `v=<view>[/<param>]` として持つ(`kernel/router.js`)。`v=` 以外の部分は byte 単位で残す。`URLSearchParams` で組み直すと再 encode するためである。`#psk` の reload の判定は psk だけを比べるので、route を変えても reload は起きない(`kernel/connection.js`、`kernel/router_test.mjs`) |
| A2 | §4.10: view の宣言は `shell.js` に置く | operator の指示(2026-12-09): IA が変わっても 1 ファイルの変更で済むようにする | view の id・名前・持ち主、2 つの nav、管理ハブ、既定の view、既定の並び mode(`"state"`、IA U1 は未決)を `kernel/views.js` の 1 ファイルに置く。shell・router・hub はここを読むだけである。§12.3 の「`kernel/shell.js`(view の宣言)」の行は `kernel/views.js` と読み替える |
| A3 | §4.3: `defineSlice` は `{get, use, set}` を返し、`useStore` は `store.js` にある | `store.js` が `preact/hooks` を import すると、import map の無い Node の test から読めない | `store.js` は Preact に依存しない(`getState` / `subscribe` / `kernelWrite` / `defineSlice` → `{id, get, set}`)。Preact の hook は `kernel/use_store.js`(`useStore`、`useSlice(slice)`)に分けた |
| A4 | §9.1: `next/` の `createElement(` は 0 | clipboard の fallback は copy の瞬間に、選択した新しい `<textarea>` が要る(`execCommand("copy")` は現在の選択を copy する) | `kit/clipboard.js` にだけ `createElement` を 1 件許す。keep-awake の `<video>` は shell が Preact で描き(`KeepAwakeVideo`)、`kernel/keepawake.js` は ref で受け取る。`preload="none"` にしたので、toggle を押すまで video は取得されない |
| A5 | §9.1: `new Terminal(` の基準値は 2 | `session/terminal.js` と `session/pane.js` はまだ存在しない | 件数ではなく「この 2 ファイルの中だけ、各 1 件まで」の規則にした |
| A6 | §9.1 の表に無い | 動的な global の参照と、store の kernel key への書き込みも、1 か所に閉じないと他の検査をすり抜ける | `(window\|globalThis\|self)[` は `kernel/hooks.js` と `kernel/classic.js` だけ、`kernelWrite` は kernel の 4 ファイルだけ、と検査を足した |
| A7 | §9.3 C4: `secret` を含む識別子は `manage/credentials.js` と `kernel/command.js` だけ | `kernel/intents.js` は intent `showCredentialSecret` を宣言し、`kernel/classic.js` は task_models.js の `credentialSecretModel` を名前で re-export する | 許す file にこの 2 つを足した |
| A8 | §9.3 I1: `invoke(` の第 1 引数は文字列 literal | `kernel/command.js` は、CTX 表の `"intent:<name>"` から読んだ名前で invoke する | command.js だけを I1 から外した。CTX 表の各 intent 名は K1 が INTENTS と照合する |
| A9 | §9.3 に無い | cmdline.js が `ctx.harness.X` で呼ぶ 59 個の名前は、command の宣言と一致していなければならない | K2 を足した: `bridgeFor("command", …)` の名前の集合 = `ctx.harness.<name>` の集合(59) |
| A10 | §9.3 B2 | `"harness.next."`(prefs の key)や `"./harness.js"`(import path)のような文字列が、呼び出しとして数えられた | 文字列の中身を消してから数える。kernel 自身の宣言は `kernel/harness.js` に置いた。B3 の report では、どの単位も宣言していない export が 3 個ある: `dispatch`、`pathsForSurface`(test 専用)、`scopeForms`(未使用) |
| A11 | §4.11 と §12.3: `<link>` は 9 本 | 列挙した path を数えると 8 本である(xterm.css と `next/` の 7 本) | `next/index.html` は 8 本にした。structure_test が並びを固定する |
| A12 | §10.1 の Makefile の 2 行は `;` でつなぐ | `js-test` の recipe は `-e` 無しの 1 行の shell である(`.SHELLFLAGS` も `.ONESHELL` も無い)。`;` でつなぐと if の終了状態が最後の node のものだけになり、旧 test の失敗が隠れる | 既存の最後の行(`maplayout_test.mjs`)の `;` を `&&` に変え、新しい 2 行も `&&` でつないだ。`next/` の test が 1 件失敗すると `make js-test` は exit 2 になる(負の対照として実行した) |
| A13 | §11.2 と §12.1: `parity.json` は 4 feature だけ。割り当ては §3 の表による。重複は `dup_of` で 1 つを指す | 台帳(`6b3f339f` の §1)には独自の担当単位の列があり、17 行を kernel に、2 行を kit に割り当てている。例: T-008 自動更新と T-019 Copy id は kernel。台帳 §2 の重複は「A が B の重複」ではなく、領域をまたいだ行の組で、20 組ある | 台帳の列に従って 6 単位に分けた(tasks 64、session 46、manage 64、data 26、kernel 17、kit 2)。重複は、行が属する §2 の組の名前の配列 `dup_groups` で持つ。§3 の表と台帳の割り当てが違う行は、台帳を正とする |
| A14 | §4.6 の表に無い | shell とその他の単位が view を切り替える手段が要る | intent `navigate(viewId, param?)`(提供は kernel)を足した |
| A15 | §6.1 / §6.2: 色は `:root` の役割トークンだけ | `::backdrop` は Chrome 122 / Firefox 120 / Safari 17.4 より前は custom property を継承しない(`19cacb8b` の注記) | `.kit-dialog::backdrop { background: rgba(0,0,0,0.45) }` を `kit/tokens.css` に置いた(色を書いてよい唯一のファイル)。X1 は tokens.css に `:root` とこの 1 selector だけを許す |
| A16 | §12.1 の完了条件 (2): shell が全 view を「準備中」として描く | 管理ハブ(`hub`)は kernel の持ち物で(IA §3.2)、phase 0 の範囲の中で実装した | 18 view のうち 17 が「準備中」を描き、hub は目次と、poll が既に持つ件数(runner 数、forward / exec 数)を描く |
| A17 | §5 の kit の一覧 | intent の「未実装」表示(§4.6)と通知の置き場が要る | `kit/notice.js`(状態。Preact 非依存)と `kit/notice_host.js`(描画)を足した。badge の tone の対応は `kit/tone.js` に分け、Node で検査する |
| A18 | D11 と §10.1: `node --test 'webui/static/next/**/*_test.mjs'`。glob は Node が展開する | test runner が引数の glob を展開するのは Node 21 からである。それより古い node は引数を文字どおりの path として扱い、`Cannot find module` で落ちる。CI は `ubuntu-latest` が持つ node で `make js-test` を回す(main `a2ce16d7`)が、その版はこの branch では固定していない。glob はこのセッションの v24.22.2 でしか確かめていない | 一覧を shell で作る: `node --test $$(find webui/static/next -name '*_test.mjs' \| sort)`。どの版の node でも通る。走る test は同じ 68 件で、`next/` の test が 1 件失敗すると exit 2 になる(負の対照として実行した)。D11 の「単位が test を足しても Makefile は変わらない」は、この形でも成り立つ |

### 17.3 phase 0.5: shell を IA 設計書の決定に合わせた(2026-12-09 追記)

IA 設計書は、この repo に `docs/superpowers/specs/2026-12-09-webui-next-ia-design.md`(その branch の `89f25105` の版)として置いた。以降、view と nav は、その DECIDED の行に従う。PROPOSED の行は変えていない(N2・N5/§9 W1・N7・N8)。

| # | 本書の記述 | 実際の制約(根拠) | 実装でしたこと |
|---|---|---|---|
| A19 | phase 0 の下部 nav は タスク / 端末 / 通知 / Board / その他(IA 第 1 版の案)。端末の chip は無い | IA §3.1 N1 は DECIDED(operator, 2026-12-09、U3 の B)。下部 nav は タスク / 通知 / コマンド / Board / その他。端末は attach 中だけ header の chip にし、それ以外は管理ハブの「端末」から開く。chip の枠は header に固定で確保する(§12-15) | `kernel/views.js` の `NAV_NARROW` をこの 5 つにした。`HUB` に「セッション: 端末」を足した。`TERMINAL_CHIP` を宣言し、shell は幅 6.5rem の枠を常に header に置く。chip は slice `session.attached`(session が phase 1 で定義し、`{taskId}` を入れる)を読む。390px で、chip が出る前と後に header の他の項目の `left` を測り、一致した。`structure_test` が nav の 5 つを固定する |
| A20 | §4.6: intent `overviewView` は session が提供する | IA §3.1 N4 は DECIDED(U6 の D-7)。概要の画面は無い。概要の中身(介入待ちと task 数)は一覧の state group に移る | `overviewView` を kernel の intent にし、一覧(`tasks`)を開く。session は提供しない(§12.2 の session の行から外れる)。classic の `cmdline.js` は `overview` の結果に「overview: showing the 概要 tab」と出すが、この文字列は入れ替えの commit で直す(並走中は旧 UI が同じ文字列を正しく使っている。U5 = A により旧 UI は直さない) |
| A21 | §11.3 の 5: 390px の検査は、はみ出しと `[hidden]` を違反とし、44px 未満の高さは報告だけ | IA §12-5 は、390px で高さ 44px 未満のボタンを失敗とする(touch keys を除く)。幅には条件が無く、左右の端だけを定めている | `layout_check.js`: 狭い幅(`NARROW_QUERY`)で高さ 44px 未満を違反 `button-short` にした(`.session-touch-keys` の中は除く)。幅 44px 未満は、高さとともに `small` に報告するが違反にはしない。根拠は §12-5 に幅の条件が無いこと。負の対照: 30×20 のボタンを注入すると `button-short` が出て、touch keys の中に移すと違反ではなくなり、`small` に残る |
| A22 | 本書に記述が無い | 390px で、header の `›_` と `⋯` の幅が 30px / 32px、dialog と notice の ✕ の幅が 29px だった(A21 の `small` で測った) | header の全ボタンと、dialog / notice の ✕ を、幅も 44px 以上にした。390px の実測は、`›_` 44×44、`⋯` 44×44、dialog の ✕ 44×44 |
| A23 | §4.11 の `next/index.html` に icon は無い | browser は `/favicon.ico` を取りに行き、server は返さない(console に毎回 404 が出る) | `<link rel="icon" href="data:,">` を足した。実測で `favicon` への request は 0 件。structure_test の「全 path が絶対」の検査は `data:` を許し、icon の行を必須にした |

### 17.4 A1〜A23 のうち、kernel / kit の作業として残るもの

| # | 残る作業 | 状態 | 誰が・いつ |
|---|---|---|---|
| A1〜A4、A6〜A9、A11、A12、A14〜A19、A21〜A23 | なし | phase 0 / 0.5 で済んだ | — |
| A5 | `new Terminal(` を `session/terminal.js` と `session/pane.js` に置く | kernel の作業ではない。検査は phase 0 で置いた | session の担当、phase 1 |
| A10 | B3 の報告に残る 3 個のうち `dispatch`: 旧 `main.js:4686-4697` は、起動時に `harness.dispatch()` の各名前が bridge に在ることを確かめていた。新にはこれが無い(K2 は `cmdline.js` が実際に呼ぶ 59 個を照合しているので、名前の食い違いは test で見える) | 未着手。phase 1 の前には直さない。理由: K2 が同じ食い違いを test で捕まえ、新の command line は `RUNCMD_DISPATCH` を読まない | kernel の担当。入れ替えの準備(§11.3 の 2)のときに、宣言するか drop するかを決める |
| A13 | 本書 §3 の割り当て表は台帳と違う行がある(台帳を正とする) | 記録済み。直すものは無い | — |
| A20 | `cmdline.js` の `overview` の出力の文字列 | 入れ替えの commit で直す | 入れ替えの commit を作る人(§11.4) |
| — | IA §8.2: 390px で soft keyboard が開いている間は、下部 nav を隠す | 未着手。IA の該当行には決定の状態が書かれておらず、端末の画面と組み合わせないと確かめられない | kernel の担当。phase 1 で session が端末を置くときに、shell 側を合わせて入れる |
| — | IA N8(PROPOSED): 1280px のコマンドの常駐バー | 未着手。PROPOSED なので変えない | operator が決めた後、kernel(枠)と tasks(中身) |

### 17.5 単位の層: 他の画面の上に出す dialog の置き場(A24、2026-12-09 追記)

| # | 本書の記述 | 実際の制約(根拠) | 実装でしたこと |
|---|---|---|---|
| A24 | §4.6 の intent は「別の単位の dialog を開く」呼び出しを含む。しかし、その dialog を描く場所を決めていない | 単位の component が描かれるのは、その view が route のときだけである(`kernel/shell.js` の `ViewHost`)。`DialogHost` が描くのは `askConfirm` / `askText` の待ち行列だけである。`next/` は DOM を手で作らず(§9.1)、mount の場所は `#root` しか無い。そのため、tasks の詳細や command line から呼ばれる manage の dialog(再付与・親タスク変更・名前・action 実行・Resume…、runner picker。台帳の T-046〜T-049、M-035、M-049〜M-052)と、session の preview / grid / watch を、単位の側では描けなかった(manage からの要望) | 下の「API」のとおり |

**API(1 つ)**: `registerLayer(unit, Component)`(`kernel/layers.js`)。

- 呼び出し: 単位の `register()` から。`registerView` / `provide` / `contribute` と同じ時と場所である。
  - 「`index.js` が layers の配列を export し、shell が mount する」形は採らなかった。§3 は `index.js` の export を `register()` だけと定めている。全ての登録を同じ場所に置くためである。
- 数: 単位ごとに 1 つ。`LAYER_UNITS` は tasks / session / manage / data で、2 度目の登録は throw する。単位は自分の dialog を全部、その 1 つの component の中に組む。開閉の state は単位が持ち、単位の intent が開く。
- mount: shell が、route に関わらず常に mount する。順序は `LAYER_UNITS` の順で、`DialogHost` の前に置く。
- 検査: structure_test の L1。第 1 引数は文字列 literal で、呼ぶファイルの単位と一致しなければならない。別の単位の層を登録する probe で落ちることを確かめた。`layers_test` は単位の制限・1 回だけ・順序を検査する。

**重なり、閉じ方、フォーカス**(`kit/dialog.js` と `kit/dialog_stack.js`):

- 重なり: 層が画面の上に描くものは kit の `Dialog`(`showModal`)にする。browser の top layer に、開いた順で積まれ、新しいものが上になる。単位の dialog から出した `askConfirm` は、その上に出る。
- Esc: browser は cancel を一番上の modal にだけ送る。そのため、閉じるのは新しいものから 1 つずつである。
- 戻る: dialog を開くと、同じ URL の history entry(`{kitDialog: n}`。fragment は変えないので `psk=` は残る)を 1 つ積む。browser の戻るは一番新しい dialog を閉じ、`onClose("back")` を呼ぶ。route の変更(fragment の変更。token の無い entry)は、開いている dialog を全部閉じる。Chromium は fragment の変更で `popstate` を出すことを実測で確かめた。✕・Esc・操作で閉じたときは、自分の entry を `history.back()` で取り除く。
- フォーカス: 開いたときに focus を持っていた要素へ、閉じたときに戻す。開いたまま取り除かれた dialog(解決した `askConfirm`)でも戻す。
  - 戻すのは 1 task 後にした。Preact は node を外す前に cleanup を走らせるので、その時点では外す dialog がまだ一番上で、下の要素は inert である。
  - kit `Button` は、`onClick` の Promise が解決するまで `disabled` にしていた。これを `aria-disabled` + `aria-busy` に変えた(2 度目の click は従来どおり無視する)。`disabled` の button は focus を `<body>` に落とす。そのため、その button が開いた `askConfirm` が `<body>` を戻り先として覚え、閉じると focus がどこにも無かった。390px での実測で見つけた。

**検証**(dummy-harness、390px、試験用の層を manage として登録し、page から `provide("manage", "openRegrant", …)`):

| 操作 | 結果(2 回とも同じ) |
|---|---|
| `›_` に focus して `openRegrant` | view は `tasks` のまま、fragment は `#psk=…` のまま。dialog は 390×200 で下端に付く。`layoutReport` の違反 0、44px 未満 0 |
| Esc / 戻る / ✕ | 閉じる。focus は `›_`、`history.state` は `null`、view は `tasks` |
| dialog から `askConfirm` | 2 枚に重なる。Esc 1 回目で確認だけが閉じ、focus は「確認を出す」に戻る。2 回目で dialog が閉じ、focus は `›_` |
| 確認が出ている間に、もう一度押す | 確認は 1 つだけ(`askConfirm` の呼び出しは増えない) |
| 開いたまま route を `board` へ | dialog は `back` として閉じ、view は `board` |

既知の制約: modal が開いている間、それより下の要素は inert になる。そのため kit の notice(`#root` の中にある)は見えるが押せない。dialog の中から出た notice が押せないのは、この制約による。

### 17.6 session と tasks からの依頼(A25〜A30、2026-12-09 追記)

| # | 依頼(誰から) | 確かめた事実 | 実装でしたこと |
|---|---|---|---|
| A25 | intent `switchRunMode(task)` を session の提供として宣言する(session) | 旧 UI では、task の操作一覧の「⇄ background に切替…」が `window.prompt` で deadline を聞き、`sessionMode` を呼ぶ(`main.js:8915-8918`)。台帳では T-031、T-032、S-011 | `kernel/intents.js` に `switchRunMode: {unit: "session"}` を足した。deadline を聞く dialog は session の層(A24)に置く |
| A26 | X1 が feature の CSS の `@media` を selector と誤読する(session) | 再現した。`session.css` に `@media (max-width: 600px) { .session-x {…} }` を足すと、X1 が `media (max-width: 600px) (no class …)` で落ちた。原因: selector を拾う正規表現 `([^{}@]+)\{` が `@` を除外していたため、拾う範囲が `@` の直後から始まっていた | 各 block の前置きを全部拾い(`[^{}]+`)、`@` で始まるもの(at-rule の前置き)は飛ばす。at-rule の中の rule は、これまでどおり検査する。確認: 正しい `@media` の rule は通る。`@media` の中に置いた `.tasks-x` と `button` は落ちる |
| A27 | kit の notice に onClick を足す(session) | 旧 UI の通知 toast は、タップすると通知 tab に切り替えてから、toast を消す(`main.js:4339-4344`)。kit は kernel を import できない(§9.2)ので、タップで何をするかは notice を出す側が渡す必要がある | `pushNotice({…, onClick})`。onClick があると、notice の文字の部分が button になり、押すと `activateNotice` が onClick を呼んで notice を消す。✕ は別の button で、onClick を呼ばない。旧 UI と同じにするには、出す側が `() => invoke("navigate", "notify")` を渡す。390px の実測: 文字の button は 301×44、✕ は 44×44、`layoutReport` の違反は 0。タップで view が `tasks` から `notify` に変わり、notice が消えた。✕ では view は変わらず、onClick も呼ばれなかった。`kit_test` も同じことを検査する |
| A28 | (任意)intent `pickRunner(candidates)` を session の提供として宣言する(session) | **宣言した**。旧 UI の picker は `pickRunnerAndRetry`(`main.js:7127`)1 つで、`routeAmbiguous`(`:7219`)を通して 5 か所から呼ばれる: 1 タップの再開 2 つ(`:6963`、`:7103`。session の持ち物)、Resume… dialog(`:7048`)、compose の open(`:7449`)、cmdline の `session new`(`cmdline.js:276` の `ctx.routeAmbiguous`。この 3 つは manage の持ち物)。IA §3.2 は runner picker を session の dialog としている。session と manage がそれぞれ作ると、同じ表示に実装が 2 つできる | `pickRunner: {unit: "session"}`。返り値は `Promise<{pin, agent} \| null>` で、取り消しのときは `null`。request を pin と agent に固定して出し直すのは呼んだ側である(旧 UI の `reissue` 引数に当たる)。`kernel_test`: manage は提供できない(throw する)。提供されていれば、選んだ候補が返る |
| A29 | X1 が feature の CSS の `@keyframes` も落とす(tasks。A26 と同じ原因) | 再現した。`tasks.css` に `@keyframes tasks-pulse { from {…} 50% {…} to {…} }` を足し、main `9ac8eedf` の X1 で走らせると、`keyframes tasks-pulse (no class …)` で落ちた。A26 の修正後の X1 では通る | A26 の修正で直っている。keyframe の段(`from` / `to` / `N%`)は、`from, to` のように並べた形も selector として数えない。`tasks/tasks.css:189-191` の comment(「X1 が @keyframes を読めないので輪を太くした」)は tasks の持ち物なので、書き換えていない |
| A30 | tree の grant の辺と reach の色の役割(tasks) | 旧 `style.css` は grant の 3 種と reach に別の色相を使う: action #c586c0、override #dcdcaa、view #6a9955(`style.css:2425-2457`)、reach #4fc1ff と塗り `rgba(79,193,255,.35)`、what-if の wider #d7ba7d、what-if の輪 #c586c0(`:2699-2706`)。どれも tokens(`19cacb8b`)の 142 値にある。いまの `tasks.css` は役割が無いので、これらを `--info` / `--status-detached` / `--status-running` に寄せている。そのため、grant の辺が task の状態色と同じ色に見える | `kit/tokens.css` に 6 つの役割を足した: `--grant-action`、`--grant-override`、`--grant-view`、`--reach`、`--reach-fill`、`--reach-wider`。値は上の旧 UI の値で、名前は tokens のものを comment に書いた。what-if の輪は `--grant-action` を使う(旧 UI と同じ値)。ブラウザの computed style で 6 つとも解決することを確かめた。`tasks.css` をこれに切り替えるのは tasks の作業である |
