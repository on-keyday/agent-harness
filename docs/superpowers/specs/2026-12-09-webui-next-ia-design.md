# WebUI 次期版: 画面構成と導線(IA)

- 日付: 2026-12-09
- 版:
  - 第 1 版 `00d6fe28`
  - 第 2 版 `394f8bb5`: operator の使用の申告(§1A)を反映した。改めた節は §0.1、§2、§3.1(N1・N8・N9)、§3.2、§5.1〜§5.3、§6.1、§7、§8.2〜§8.6、§9、§10(D-8)、§11、§12、§14、§15、§16。§1A と §17 は新しく足した
  - 第 3 版 `44add7a8`: operator の決定(2026-12-09)を反映した。DECIDED にしたのは U1・U2・U4・U5・U6・U10・U11 と、それに当たる本文の決定である。終了 task の主要操作からファイルを外した(U9 が決まるまでの暫定)
  - 第 4 版: U3(B)・U8(A)・U9(A)を DECIDED にした。改めたのは §3.1 N1、§5.2、§5.3、§8.4、§11 と、それに伴う §1A(UR-2)・§8.6・§12・§14・§15 の該当行だけである
  - 第 5 版(2026-12-22): operator が L5(U4)を改めた。600px 以下にも SVG への切り替えを足した(§4.5、§11 U4)。接続の topology を 390px でも出すことにした(§8.6)。§15.10 の「1280px では touch keys を出さない」は旧 page の挙動の読み違いだったので訂正した
- 状態:
  - DECIDED と PROPOSED が混ざっている。各決定の状態の欄を見る。
  - USER decision は残っていない(§11)。
  - U9 の A は、server の変更(別の spec、別の担当)が land するまで画面に出ない(§5.2)。
- 範囲: 画面の構成、導線、各画面に何を載せるか、各画面がどの単位の持ち物か。
- 範囲外: コードの構造(ディレクトリ、component の API、state の持ち方)。これは next-architecture の設計書が決める。この文書がコードに求めることは「観測できる受け入れ条件」(§12)としてだけ書く。

## 0. 前提

| # | 前提 | 状態 |
|---|---|---|
| P1 | 設計は作り直す(導線と構造)。端末・再接続など壊れやすい挙動は持ち越す | DECIDED(operator, 2026-12-09) |
| P2 | Preact 11.3.0 と htm 3.1.1 を ES module として vendor し、ビルドしない。成立は spike `1a9e5c6f` で確認済み(spike-report の Results 1〜7) | DECIDED(operator, 2026-12-09) |
| P3 | 並行開発しやすい構造にする | DECIDED(operator, 2026-12-09) |
| P4 | 新旧を並走させ、機能表を満たしたら入れ替える(段階的な納品) | PROPOSED(operator 未確認)。この文書の画面構成は、この選択に依存しない |
| P5 | 単位の名前は kernel・kit・tasks・session・manage・data | parent session の割り当て(2026-12-09)。各単位の中身は next-architecture が決める |
| P6 | 暗い配色とスマホ(390px)を基準にする | 再設計の制約 (e)。棚卸しの各文書 §制約 |
| P7 | TUI と CLI は見た目を変えない。並び順の規則は `cli.OrderTasks`(`cli/task_order.go:86`)を共有し続ける | parent session の指示(2026-12-09) |

### 0.1 この文書で使う名前(発明した語の範囲)

| 名前 | 範囲の内 | 範囲の外 |
|---|---|---|
| **一覧** | タスクの list 画面。行、検索、絞り込み、並び、ツリー表示を含む | task 1 件の操作(→ 詳細) |
| **詳細** | task 1 件の画面。情報と全操作がここにある | 複数 task にまたがる操作(grid、ツリー) |
| **主要操作** | 詳細の最上段に出すボタン。状態ごとに最大 3 個(§5.2) | 確認 dialog の中のボタン |
| **その他の操作** | 詳細の主要操作以外のボタン。見出しで分類する(§5.3) | 主要操作に出したボタン(同じボタンを二重に出さない) |
| **行の固定** | 一覧の行の上下位置を、operator が並べ直すまで変えない仕組み(§4.3) | 行の中身(状態、badge、進捗)。中身は poll のたびに更新する |
| **並べ直しバー** | 行の固定中に、並びが変わる行や新しい task があることを知らせ、押すと並べ直す帯 | エラーや接続状態の表示 |
| **管理ハブ** | 管理系の画面へ入る目次の画面(§6) | 管理系の各画面そのもの |
| **overlay** | 今いる画面の上に全面で重ねる表示。閉じると元の画面に戻る(preview、grid、file preview) | dialog(1 つの判断や短い入力) |
| `tk.` `mg.` `ss.` `dt.` | 棚卸しの機能 ID の接頭辞。順に tasks、manage、session、data の棚卸し | — |
| `T-001` `M-001` `S-001` `D-001` | パリティ台帳の行 ID(3 桁)。台帳は branch `harness/f25d380c…` の commit `6b3f339f` の `docs/superpowers/specs/2026-12-09-webui-next-parity-ledger.md` | §10 の drop 候補 `D-1`〜`D-8`(1 桁)とは別のもの |
| `UR-1`〜`UR-12` | §1A の、operator の使用の申告の行 | 測定値 |

棚卸しの所在:

| 接頭辞 | 棚卸し |
|---|---|
| `tk.` | `harness/26ebdad8…` worktree の `.webui-audit/tasks-inventory.md` |
| `mg.` | `harness/cd7465b5…` の `.webui-audit/manage.md` |
| `ss.` | `harness/b6ac4222…` の `.webui-audit/session-inventory.md` |
| `dt.` | `harness/f25d380c…` の `.webui-audit/inventory-data.md` |

画面の証拠 `VR` は visual-audit の `visual-report.md`、`shot:` はその `shots/` の画像である。この 2 つは repo の外にあり、commit されていない。

## 1. 問題(この設計が解くこと)

1. **スマホで task が増えると探せず、行が動く。**
   - 既定の並びが activity で、live session の最後の出力時刻で並ぶ(`webui/static/main.js:522`、`cli/task_order.go:76-82, 98-100`)。
   - 一覧は `taskList.innerHTML = ""` で毎回作り直す(`main.js:8526`)。きっかけは次のとおり。
     - 5 秒ごとの poll(`main.js:7`)
     - TaskActivity 以外のすべての task event(`main.js:4259-4275`、`webui/static/task_models.js:570-572`)
   - モバイルモードで poll を 60 秒にしても、event による作り直しは減らない(`main.js:177-179`)。
   - 一覧が並び替わることは以前から知られていた。そのために「id で開く」という固定の場所が足された(`5fcc8ebc`)。
2. **task 1 件ごとに約 21 個のボタンが常に展開される。**
   - 数えたのは Detached の interactive task の sheet で、21 個だった(shot `tasks-1280.png`)。VR の 390px 画面では 3 件 × 21 = 63 個。
   - 高さは 390px で、Active 3 件のとき 4446px、All 8 件のとき 8806px(VR、`tasks-390.png`、`tasks-all-390.png`)。
   - 元の設計(`cf78719c`、2026-06-02)は「行をタップすると開く」だった。しかし `.task-sheet{display:flex}` が UA の `[hidden]` に勝ち、一度も隠れなかった。`cce36553`(2026-10-29)がその隠す処理を削除した。
3. **新しい UI が毎回文字列ベースで入り、あとからカード化を指示している。**
   - task 行の meta は約 20 項目を 1 本の文字列につないでいる(`main.js:8592-8668`。390px で 6 行に折り返す。VR 不統一 6)。
   - Issues 一覧も同じ形(VR 不統一 5)。
4. **スマホで押せないボタンが出る。**
   - `.picker-actions` には `flex-wrap` がなく(`webui/static/style.css:1206`)、mobile では `min-width:6rem` になる(`style.css:1241`)。
   - その結果、Runner keys の「＋ Enroll」と Issue 詳細の「← 一覧」が画面の左外に出る(VR、`dlg-runner-keys-390.png`、`dlg-issue-detail-390.png`)。
   - 8 個の tab を 1 行に詰めたため、「Git」tab の幅が 28px になっている(VR、`index.html:36-43`)。
5. **入口が散っていて、同じ役割の画面が 2 か所にある**(§7 に 17 件)。
   - schedule は作成と一覧が分かれている。
   - 管理系の chip が grid の選択と同じ行に並んでいる(`index.html:89-98`)。
   - 結果はすべて `#cmd-output` に出るが、これは Tasks tab の最下部にあり、390px では見えない(`mg.` §2 末尾)。

## 1A. operator の使用の申告

この表は operator の**申告**(operator 申告、2026-12-09。parent session 経由)である。**測定ではない**。

- 棚卸しの「頻度未確認」は、この表に行がある機能に限って、この申告で置き換える。
- 行のない機能と、「未回答」の行は、引き続き頻度が分かっていない。
- 文言はこの文書の要約で、発言の引用ではない。

| # | 機能 | 申告の要約 | 主に関わる棚卸し ID | この申告を根拠にした決定 |
|---|---|---|---|---|
| UR-1 | プレビュー | 日常的に開いている(使う頻度が高い) | `tk.C9`、`ss.P1-P4` | §5.2(live な task の主要操作) |
| UR-2 | ファイル(worktree の閲覧) | わりとよく使う | `tk.C33`、`dt.#1-5` | §5.2(live な task の主要操作。終了 task は「worktree」の分類に、worktree が残っているときだけ)、§11 U9 |
| UR-3 | 再開(Resume) | よく使う。使うのは今の 1 タップのボタンで、条件付きの Resume… dialog はほとんど使わない。4 種のうちどれかに決まってはいない。行き先は「assigned の runner が分かっていて使えるならそこ、使えないなら any runner」。会話を継ぐかも、毎回の判断(いずれも後からの回答) | `tk.C19-C24`、`ss.T8` | §5.2 D3、§11 U5 |
| UR-4 | 通知(知らせる / 見張り) | 最近は使う。使わない時期も長かった | `tk.C11`、`ss.W1-W6` | §5.2(3 つ目の主要操作)、§8.4、§11 U8 |
| UR-5 | Board | 時々見る。普段はあまり見ない | `dt.#13-19` | §3.1 N1、§11 U3 |
| UR-6 | grid | TUI ではよく使う。WebUI では画面が小さいので、あまり使わない | `tk.C10, C17, C18, G1, G2`、`ss.P5-P11` | §8.3、§10 D-8 |
| UR-7 | Reattach | 少ない。プレビューで足りることが多い | `tk.C8`、`ss.T4` | §3.1 N1(端末を常設の nav から外す)、§5.2 |
| UR-8 | Cancel | 最終手段。あまり使わない | `tk.C35` | §5.2(主要操作に出さない) |
| UR-9 | コマンド実行 | agent が示した harness-cli の形を、そのまま貼って実行する用途で使う。入口は**画面下のコマンド欄**(現在の `#cmd-input`)。詳細の「⌨ コマンド実行…」は主な入口ではない(どちらも operator 申告、2026-12-09。入口は後からの回答) | `tk.H1-H20`(`tk.C32` は主でない) | §3.1 N1・N8、§8.5、§11 U3・U7 |
| UR-10 | 権限 | よく使う。全 capability の chip を一度に並べる形がつらい(後からの回答) | `tk.C26-C28`、`mg.#6-10, #46-50` | §17(後続の節) |
| UR-11 | Git | あまり使わない(後からの回答) | `tk.C34`、`dt.#6-9` | §5.2(主要から外す) |
| UR-12 | その他の管理系(Schedules / Issues / Credentials / Actions / Runners) | **未回答** | `tk.C25, C29, C30`、`mg.#14-45` | — |

## 2. 過去の設計との関係

| 過去の設計 | その意図 | この設計での扱い |
|---|---|---|
| `cf78719c`(2026-06-02)「tappable task rows with action sheet」 | 行をタップして操作を開く。id を手でコピーしない | **意図を実現し直す**。行のタップで詳細(§5)を開く。sheet を一覧の中に展開しない |
| 2026-06-02 mobile tab layout(`docs/superpowers/specs/2026-06-02-webui-mobile-tab-layout-design.md` §1・§3.2) | 主な用途は「スマホから端末で対話」。既定の tab はタスク。tab を切り替えたら scroll を先頭に戻す | 既定の画面はタスクのまま。端末は、attach 中は header の chip から 1 タップ(§3.1 N1)。「端末で対話」という主な用途は、operator 申告(UR-1、UR-7)ではプレビューに移っている。**scroll は画面ごとに保持する**: 詳細から戻ったとき、一覧の位置を戻す。先頭に戻すと、多数の task の中で位置を失うため |
| 2026-07-18 task list redesign(`docs/superpowers/specs/2026-07-18-webui-task-list-redesign-design.md`)の Problem 1〜4 | 1: live が埋もれる。2: 探せない。3: 行が読めない。4: 「最近動いたものを先に」 | 1 は状態の group で解く。2 は検索と id を 1 つの欄にまとめる。3 は行を 3 行に固定し、meta を詳細へ移す。**4 は既定を変える**(§4.2)。activity 順は、行が動く原因そのものである。その spec §3 の「row click toggles sheet」は CSS の理由で実現していなかった(`cce36553` の本文) |
| `cce36553`(2026-10-29) | 常に開いている sheet を正とし、隠す処理を消す。本文に「operator はそれで使っている」とある | **改める**。operator は 2026-12-09 にこれを一番の痛みとした(operator, 2026-12-09) |
| `5fcc8ebc`(2026-11-16)「id で開く」 | 並び替わる一覧の外に、動かない操作の場所を置く | 行の固定(§4.3)と詳細の route(§5)で同じ目的を満たす。dialog は drop する(§10 D-3。DECIDED(operator, 2026-12-09)) |
| 2026-08-01 desktop tabs(`docs/superpowers/specs/2026-08-01-webui-desktop-tabs-design.md`) | デスクトップも tab にして、縦の長さと scroll の捕捉をなくす | 1280px では左に縦の nav を置き、一覧と詳細を 2 列にする(§9)。縦に積み上げる構成には戻さない |

## 3. 全体の導線

### 3.1 決定

| # | 決定 | 状態 | 根拠 |
|---|---|---|---|
| N1 | 390px では **下部の nav に 5 項目**を置く: タスク / 通知 / コマンド / Board / その他。**端末は常設の nav から外し**、attach 中(共有 xterm に attach しているか、chat を開いている間)だけ、header の固定の枠に `⌨ 4eb2c352` の chip を出す。chip を押すと端末へ行く。attach していないときの端末は、管理ハブの「端末」から開く(§8.2 の案内を出す)。上部の tab 8 個は廃止する | DECIDED(operator, 2026-12-09。§11 U3 の B)。通知を nav に置くことは U8 の A(同日に DECIDED) | 8 tab を 1 行にした結果、Git tab が幅 28px になった(VR)。端末へ入る Reattach は少ない(UR-7)。空いた枠は、貼り付けで使うコマンド欄(UR-9。入口はコマンド欄と回答済みなので、nav の候補で最も強い)と、時々見る Board(UR-5)に充てる。chip の枠を header に固定で確保するのは、chip が出たり消えたりしても header の他の項目が動かないようにするため(§5.2 D2 と同じ理由)。5 項目なら 1 項目 78px(390 ÷ 5)、4 項目なら 97.5px(390 ÷ 4)。どちらも §12-5 の 44px を超える。下部に置く理由は、片手の親指が届く位置であること(実測ではない) |
| N2 | 「その他」は**管理ハブ**を開く(§6)。管理系(Schedules / Issues / Credentials / Actions / Runners / 権限)と data 系(ファイル / Git / 接続)をここに束ねる | PROPOSED | 管理系の入口は現在 4 か所に散っている: Runners の h2(`index.html:52`)、grid 行の chip(`index.html:94-97`)、`<details id="caps-audit">`、接続 tab(VR 導線表) |
| N3 | **新規作成を一覧の最下部から外す**。一覧の上部と管理ハブの「＋」から、全画面の**新規作成画面**を開く(§8.1) | PROPOSED | 現在は一覧の下にある(`index.html:133`)。390px では Issues の＋New が約 2800px 先へ飛ぶ(VR 導線 2) |
| N4 | **概要 tab を廃止**し、内容を各画面へ振り分ける: 介入待ちとタスク数は一覧の state group、ホストは Runners、ポートは接続、Board 数は Board | DECIDED(operator, 2026-12-09。U6 の D-7) | 概要の 5 節(shot `overview-390.png`)は、一覧の state group(`cli/task_order.go:71`)と同じ分け方をしている。live task は 3 か所に重複して出ている(VR 不統一 11) |
| N5 | 1280px では**左に縦の nav** を置き、管理系の各画面を nav に直接並べる。管理ハブは 390px 専用 | PROPOSED | 1280px では縦の余白がある。1 つ下の階層へ降りる操作を省ける |
| N6 | 接続状態は **header の pill 1 か所**に出す。再接続中と切断中だけ、帯を重ねる | DECIDED(operator, 2026-12-09。U6 の D-2・D-6) | pill と帯が同じ情報を出している(VR 不統一 11、`ss.N3`) |
| N7 | header の 📱 🐢 ☕ ↻ は **⋯ メニュー**に入れる。on になっているものだけ、header に小さな印を出す | PROPOSED | 390px で header が 2 行に折れている(shot `overview-390.png`)。1280px では 4 個とも 25px 高で押しにくい(VR 1280 表) |
| N8 | **コマンド**は 390px では独立の画面にする(下部 nav の「コマンド」、または header の `›_` から開く)。1280px では画面下に常駐するバーにする。**agent が示した `harness-cli …` の行を貼って実行する使い方(UR-9)を要件にする**(貼り付け、履歴、改行を含む貼り付け、結果の見え方。要件の本体は §8.5)。ボタン操作の結果は toast と、この画面の出力履歴の両方に出す | PROPOSED。使う入口がこのコマンド欄であることは operator 申告(UR-9、2026-12-09)。詳細の「⌨ コマンド実行…」との関係は §11 U7 | 現在の出力 pane は Tasks tab の最下部にあり(`index.html:312-318`)、390px で dialog を閉じても結果が画面外になる(`mg.` §2 末尾)。現在の入力欄は 1 行の `<input type="text">`(`index.html:314`)で、先頭の `harness-cli` を受け付けない(§8.5) |
| N9 | **要求だけを書く**: 各画面は URL で表される。ブラウザの戻る(Android の戻るを含む)は 1 つ前の画面に戻す。URL を開き直せば同じ画面が出る。**URL の形はこの文書では決めず、構造の設計書(next-architecture)が持つ** | 要求: PROPOSED。形: next-architecture の決定 | 詳細・新規作成・管理系に戻り先が要る。概要の行から `openTaskActionsDialog` を開いている(`main.js:5003-5006`)ように、画面をまたぐ入口が既に複数ある。形について守る制約: wasm は dial のたび(再接続を含む)に `location.hash` 全体を query として読み、`psk=` を取り出す(`cli/psk_js.go:14-32`、`resolveBinderPSK` は `cli/client.go:176`)。そのため route は fragment の中で `psk=` の隣に置き、`psk=` を消してはならない。消すと、次の再接続で認証に失敗する。phase 0 の router はこれに合わせて `#psk=…&v=task/<id>` の形を採っている(branch `harness/a8314472…` の commit `40a4494f`、`webui/static/next/kernel/router.js`) |

URL の形と router の実装は next-architecture が決める。この文書が求めるのは §12 の受け入れ条件だけである。

### 3.2 画面の一覧と持ち主

| 画面 | 種類 | 持ち主(単位) | 入口 |
|---|---|---|---|
| app shell(header、下部 nav / 左 nav、接続 pill と帯、⋯ メニュー、toast の置き場) | 常駐 | **kernel** | — |
| 一覧(リスト表示とツリー表示を含む) | 画面(既定の画面) | **tasks** | nav「タスク」 |
| 詳細 | 画面 | **tasks** | 一覧の行、検索で id を確定、通知 feed、Runners の task 行、ツリーの node |
| 詳細の配下: PTY 記録、会話記録 | 画面 | **session** | 詳細の「記録」 |
| コマンド | 画面(1280px では常駐バー) | **tasks**(`tk.H` の持ち主) | nav「コマンド」、header `›_` |
| 端末(共有 xterm / chat) | 画面 | **session** | attach 中の header の chip、Reattach、チャット、新規作成の結果、管理ハブの「端末」、1280px の左 nav |
| preview | overlay | **session** | 詳細の 🔍、通知 feed、コマンド `preview` |
| grid | overlay | **session** | 一覧の「▦」、詳細の ▦、コマンド `grid` |
| 通知(feed、送信、見張り中) | 画面 | **session** | nav「通知」、toast のタップ |
| 新規作成 / 編集(session / schedule / issue) | 画面 | **manage** | 一覧の「＋」、Schedules・Issues の＋New / ✎ Edit |
| 管理ハブ | 画面(390px のみ) | **kernel**(目次であり、中身を持たない) | nav「その他」 |
| Schedules(一覧 / 詳細) | 画面 | **manage** | 管理ハブ、詳細の ⏱ |
| Issues(一覧 / 詳細 / 決定) | 画面 | **manage** | 管理ハブ、詳細の ⚑ |
| Credentials(一覧 / 発行 / secret 表示) | 画面 | **manage** | 管理ハブ、credential task の詳細 |
| Actions(一覧 / 定義) | 画面 | **manage** | 管理ハブ |
| Runners(runner、登録鍵、dial、log) | 画面 | **manage** | 管理ハブ |
| 権限(棚卸し、spawn 既定の権限) | 画面 | **manage** | 管理ハブ |
| ファイル | 画面 | **data** | 詳細「worktree」、管理ハブ |
| Git | 画面 | **data** | 詳細「worktree」、ファイルの行、管理ハブ |
| file preview / editor | overlay | **data** | ファイル、Git、接続の Raw |
| Board | 画面 | **data** | nav「Board」 |
| 接続(topology、一覧、trsf、forward、exec、Raw) | 画面 | **data** | 管理ハブ |
| dialog 部品(確認、入力、選択) | dialog | **kit** | 各画面 |
| 個別の dialog: watch、Resume…、runner picker | dialog | **session** | 詳細、端末、grid |
| 個別の dialog: 再付与 / what-if、親タスク変更、名前、action 実行 | dialog | **manage** | 詳細 |

棚卸し同士で持ち主の主張が重なっている箇所がある。次のように割り当てた。

- ツリー / reach / what-if は `tk.F1-F4`、`mg.#47-49`、`dt.#10-11` の 3 つが主張している。**画面は一覧の一部なので tasks の持ち物**とする。SVG の描画部品の持ち主は next-architecture が決める。
- 権限の棚卸しは `tk.F5`、`mg.#46`、`dt.#12` が主張している。**権限画面として manage の持ち物**とする。
- 見張り中の一覧は `ss.W6` と `dt.#25` が主張している。**通知画面へ移し、session の持ち物**とする(§7 の 15)。

## 4. 一覧

### 4.1 行に出すもの

決定 L1(PROPOSED): 行は**3 行に固定**し、各行を 1 行で打ち切る(末尾は …)。

```
● Detached  wait:2m  my-repo        claude+skills
  テストの修正中: 3/5 件 通過                  3m
  4eb2c352  interactive  from=cli  err=…
```

| 行内の位置 | 載せるもの | 出典 |
|---|---|---|
| 1 行目 | 状態の dot と label。lifecycle / program badge。名前、なければ repo の末尾。busy / idle badge。agent | `tk.B1-B5`。名前は `t.name`(`renameTask` が読む値、`main.js:6833`) |
| 2 行目 | now 行(progress と age。なければ title。どちらもなければ prompt の先頭) | `tk.B7`、`tk.B8` |
| 3 行目(淡色) | id の先頭 8 桁、kind、origin。**ある場合だけ**: `held_for=`、`err=`(赤) | `tk.B6` の一部。ほかの meta はすべて詳細の「情報」へ移す |

根拠:

- 行の高さが変わらなければ、下の行がずれない。現在は `idle:Ns` や `held_for` が描画のたびに変わり、折り返し位置が動く(`tk.` §4 H3)。
- meta は 20 項目で、390px では 6 行に折れる(VR 不統一 6)。
- `held_for` と `err` は、その場で行動が要る項目なので行に残す。

「0 を省かない」規則(cowrite / viewer / execs など。`main.js:8642-8659` の comment)は、詳細の「情報」で守る。行に出さないのは「表示する場所を移した」のであって、0 のときだけ省いているのではない。

行のタップで詳細を開く。**行の中にボタンを置かない。**

### 4.2 既定の並び

決定 L2(DECIDED(operator, 2026-12-09)。§11 U1 の A): **既定を `state` に変える**。

- 並びの規則は Go の `cli.OrderTasks` が持ち(`cli/task_order.go:119-134`)、`harness.orderTasks` を通して使う(`cmd/harness-webui-wasm/main.go:1743-1764`)。WebUI は規則を書き写さない。
- 変えるのは WebUI の既定値(`main.js:522` の `"activity"`)と、localStorage の `taskOrder` に何も保存されていないときの値だけである。
- **TUI(既定は `created`、`tui/tasks.go:186`)と CLI(`ls --order`、`cli/verb/table.go:2299-2301`)は変えない。**

根拠:

- state の group 順 `needs you / ready / working / no report / queued / finished`(`cli/task_order.go:71`)は、operator が行動すべき順である。概要 tab の「介入待ち」も同じ分け方をしている(shot `overview-390.png`)。
- activity 順は、出力のたびに行を先頭へ上げる(§1 の 1)。

state 順でも、group の中は activity 順で(`cli/task_order.go:130`)、lifecycle が変わると行は group をまたいで移る。**行が動く問題は、並びの規則を変えても消えない。** そこで §4.3 で止める。

group の見出しは Go が返す label(`needs you` など。`cli/task_order.go:62-67`)をそのまま出す。JS 側で訳さない(規則の写しを作らないため)。`finished` の group は既定で畳んだ状態にし、件数だけ出す。畳んだかどうかは browser に保存する。

### 4.3 操作中は行を動かさない(行の固定)

決定 L3(DECIDED(operator, 2026-12-09)。§11 U2 の A。並べ直すのは明示したときだけ)。

1. 一覧は、表示している **id の並び**を持つ。poll や task event で snapshot が来たら、**行の中身だけ**を更新する。行の上下位置は変えない。
2. 新しく並べ直した結果が、表示中の並びと違う場合は、上端に**並べ直しバー**を出す。

   ```
   ▲ 並べ直す — 移動 2 件・新しい task 1 件
   ```

3. 並べ直すのは、次の 3 つのときだけである。
   - (a) operator が並べ直しバーを押したとき
   - (b) 並び・絞り込み・検索語を変えたとき
   - (c) ページを開いた直後の最初の描画

   **詳細から戻ったときは並べ直さず、scroll の位置も戻す。**
4. 新しい task は、並べ直すまで行として挿入しない(バーの件数に入れる)。例外として、この browser の新規作成から作った task は、作った直後に詳細(session なら端末)へ移るので、一覧の位置に影響しない。
5. 絞り込みの外に出た行(Active 表示中に終わった task など)は、並べ直すまでその場に残し、状態の label で終わったことを示す。行を抜くと下の行がずれるため。
6. `needs you` に入った task の数は、並べ直しバーと関係なく、一覧の上端の chip に常に最新の数を出す(§4.4)。

根拠: 行が動く原因は 2 つある。並びの再計算(activity 順)と、DOM の全削除(`innerHTML`)である(`tk.` §4 H1、H2)。(1) と (3) で 2 つとも止まる。

成立しない条件・反例: (3) により、operator が押さない限り、並びはページを開いたときのまま古くなっていく。待っている task が下の方に埋もれたままになりうる。(6) の chip と並べ直しバーの件数で、それを知らせる。

### 4.4 絞り込みと、多数の task

決定 L4(PROPOSED)。

上端の構成(390px):

```
[🔍 検索 / id               ] [＋]
(needs you 1) (Active 5) (Finished 20) (All 25)
[一覧|ツリー]   並び: state ▾        ▦
```

| 部品 | 中身 | 出典・根拠 |
|---|---|---|
| 検索欄 | 現在の key(id / repo / status / agent / prompt)に、**name / progress / title を加える**。語は空白区切りの AND(`main.js:8475-8482`) | name で探せないことは `tk.A2` が「探せない」の一因として挙げている |
| 検索欄の id 入力 | 入力が 1 件の id に前方一致したら、結果に「開く」を出し、Enter で詳細を開く。見つからず、bound で省いた分があるときは、全件を取り直してから探す(`main.js:7523-7528` の挙動を移す) | 「id で開く」欄(`index.html:83-87`)を検索欄にまとめる。「id で開く」dialog の drop(D-3)は DECIDED(operator, 2026-12-09) なので、この欄がその役を受け持つ |
| 状態 chip | `needs you` / Active / Finished / All。件数付き。`needs you` は state group と同じ判定。その数は `orderTasks` が返す group の件数を使い、JS では判定しない | `tk.A1` |
| 一覧 / ツリーの切替 | §4.5 | `tk.F1` |
| 並び select | 5 mode。browser に保存する(`main.js:520-527`) | `tk.A3` |
| ▦ | grid overlay を開く(§8.3) | `tk.G1` |
| ＋ | 新規作成画面 | N3 |
| 末尾の注記 | 「終了 task は新しい 100 件まで(省いたものなし)[すべて表示]」 | `tk.A5`。bound の規則は変えない |

### 4.5 ツリー表示

決定 L5(DECIDED(operator, 2026-12-09)。§11 U4 の A。**2026-12-22 に operator が改めた**): **1280px は SVG(現状の `renderTaskTreeGraph`)、600px 以下は字下げしたアウトライン**で表示する。

**改めた点(DECIDED(operator, 2026-12-22))**: 600px 以下にも「🌳 図で表示」の切り替えを置き、押すと SVG を横スクロールで出す。既定はアウトラインのまま。切り替えは browser に保存する(`tasks/state.js` の `treeDiagram`、判定は `tasks/tree_model.js` の `treeUsesSvg`)。

- 改めた理由: 権限の関係は SVG の方が読みやすい(operator, 2026-12-22)。アウトラインは印で示すだけで、grant の辺(誰が誰に付与したか)を描かない(U4 の利害に書いた「grant の辺は描けず」がそのまま不足になった)。
- 置き換えではなく足したので、下の根拠(390px で SVG は横スクロールになる)は、既定をアウトラインにする理由として残る。

- アウトラインの行は §4.1 の 3 行を使い、親子の深さだけ左に字下げする。
- 並びと深さは snapshot の `taskTree`(wasm が計算した順と gutter。`main.js:532`)をそのまま使う。

根拠:

- 390px で SVG は幅 1064px になり、内部の横スクロールになる(VR、`tasks-tree-390.png`)。
- 字下げ表示は過去に「カードが高くて読めない」として撤去された(`main.js:808-814`)。原因は行の高さであり、§4.1 で 3 行に固定するので、その原因はなくなる。

reach、what-if、権限で強調は、アウトラインでは行に印(act / see / 変更あり / 持ち主)を付けて表す。印の文言は Go の `reachOf` / `whatIf` の結果から作る。

ツリーの node や行のタップでは、詳細を開く。現在の `revealTaskInList`(`main.js:792`)は「一覧で見せる」動作だが、詳細を開く動作に置き換える。

## 5. 詳細(task 1 件)

### 5.1 構成

```
← タスク                       ⋯
● Detached  my-repo  claude+skills
4eb2c35298b3acfd6768f6cc90af18c9  [⧉]
テストの修正中: 3/5 件 通過  (3m)
──────────────────────────────────
[🔍 プレビュー][📁 ファイル][🔔 知らせる…]   ← 主要操作(最大 3)
──────────────────────────────────
▸ 情報        (meta 全項目、extra args、prompt 全文)
見る          [↪ Reattach][▦ この配下][▦ 配下のみ]   (☑ grid に含める は grid overlay へ。D-8 (b))
実行状態      [⇄ background に切替…][🧹 進捗を消す]
記録          [▤ PTY 記録][✎ 会話記録]
worktree      [⎇ Git][⌨ コマンド実行…][▶ action…]
権限          [🎯 到達範囲][🔮 プレビュー][🔑 再付与…]
関係と名前    [🌳 ツリーで見る][⇄ 親タスク変更…][✎ 名前…]
紐づき        [⏱ Schedule][⚑ Issue]
危険          [✕ Cancel]
```

決定 D1(PROPOSED): 詳細は 1 件だけを出す。その他の操作は**見出しを付けて展開した状態**で並べ、各見出しの下ではボタンを折り返す(390px で 2 列)。「情報」だけは既定で畳む。

根拠: 21 個のボタンが問題になったのは「全 task に常に出る」ことである(§1 の 2)。1 件の画面に全部を出しても、一覧の長さは増えない。見出しで分ければ、目的のボタンを分類から探せる。

決定 D2(PROPOSED): **状態が変わって主要操作の組が入れ替わるとき**の扱い。

- 入れ替わった組は、pointer が押されている間は押せない状態で描く。次の `pointerup` の後に押せる状態にする。
- 組が変わったことは、1 行の帯で示す(例: `Detached → Failed`)。

根拠: 押す直前に、同じ位置のボタンが別の操作に替わると、意図しない操作が走る。`tk.` §4 H6 は一覧についての推論だが、詳細の主要操作でも同じことが起きうる。時間で待つ値は根拠を持たないので使わず、pointer の状態で判定する。

### 5.2 主要操作(状態別、最大 3)

| 状態(kind) | 主要操作 | 状態 | 根拠 |
|---|---|---|---|
| Detached / Running(Interactive / Oneshot) | 🔍 プレビュー、📁 ファイル、🔔 知らせる… | 1・2 つ目: PROPOSED。3 つ目: DECIDED(operator, 2026-12-09。U10 の A) | 下の項目 |
| Detached / Running(Stream) | 💬 チャット、📁 ファイル、🔔 知らせる… | 1・2 つ目: PROPOSED。3 つ目: DECIDED(operator, 2026-12-09。U10 の A) | Stream にはプレビューがなく(`main.js:8859-8862`)、chat がその代わりの「見る」になる。worktree は live なので読める(`server/file_transfer.go:31-33`) |
| Held | 🔔 知らせる…、⇄ foreground / background に切替 | PROPOSED | Held で出る操作はこの 2 つ(`main.js:8903`)。Held は Running / Detached ではないので、ファイルは server が拒否する(`server/file_transfer.go:32-33, 111-112`) |
| Queued / Pending | 🔔 知らせる… | PROPOSED | 出る操作は progress の見張りだけ(`task_models.js:234-236`) |
| Failed / Succeeded / Cancelled | **▶ 会話を継いで再開**、**▶ 新しく再開**(どちらも行き先の runner を自動で選び、label に行き先を出す)。**この 2 つだけ** | 再開の 2 つ: DECIDED(operator, 2026-12-09。U5 の A)。ファイルは主要に出さず「worktree」の分類に置く(U9 の A。出す条件は下の「終了 task とファイル」) | 下の D3 と「終了 task とファイル」。⎇ Git はあまり使わない(UR-11)ので主要に出さず、「worktree」の分類に置く |
| Credential(有効) | ⟳ Re-key…、🔑 Credentials | PROPOSED | credential に対する操作(`main.js:8814-8815`) |
| Credential(終了) | 🔑 Credentials | PROPOSED | — |

live な PTY の 3 つの根拠:

- **プレビュー**: 日常的に開いている(UR-1)。
- **ファイル**: わりとよく使う(UR-2)。
- **Reattach** は主要から外し、「見る」の分類へ移す。少なく、プレビューで足りることが多い(UR-7)。
- **知らせる…** を 3 つ目に置く(DECIDED(operator, 2026-12-09)。§11 U10 の A)。使う時期と使わない時期がある(UR-4)。
  - 使わない時期のコストは 1 枠の幅だけである。押しても選択 dialog が開くだけで、何も送らない(`main.js:7547-7582`)。誤タップの害は dialog を閉じる 1 手である。
  - 使う時期に主要から外すと、毎回「実行状態」の分類まで scroll することになる。
  - この 2 つのコストは釣り合わない。
- **Cancel** は「危険」の分類のまま、主要には出さない。最終手段で、あまり使わない(UR-8)。
  - 主要操作は画面に入って最初に指が届く位置で、よく押すボタン(プレビュー、ファイル)と隣り合う。そこに置かないことが、誤タップを減らす。
  - 確認 dialog(`main.js:9035`)は残す。

決定 D3(DECIDED(operator, 2026-12-09)。§11 U5 の A): 終了した task の再開の入口。

**主要操作に再開のボタンを 2 つ置く**: 「▶ 会話を継いで再開」(`resumeConversation` あり)と「▶ 新しく再開」(なし)。どちらも行き先の runner をボタンが選ぶ。

- 行き先の規則:
  - task の assignedTo の runner が使えるなら、そこへ(`tk.C20` / `C19` と同じ要求)。
  - 使えないなら any runner へ(`tk.C22` / `C21` と同じ要求)。
- label に行き先を出す。例:
  - `▶ 会話を継いで再開 → host-a`
  - `▶ 新しく再開 → any runner(host-a は満杯)`
- 2 つのボタンは新しい機能ではない。棚卸しの C19〜C22 の要求のどれかを、規則で選んで送る入口である。台帳の行は増えない。
- 根拠:
  - operator は 2 つの軸をどちらも状況で選んでいる(UR-3。後からの回答)。
    - 行き先: assigned の runner が使えるならそこ、使えないなら any runner。
    - 会話: 継ぐか継がないかを毎回決める。
  - 行き先は snapshot の値から機械的に決められるので、ボタンが選ぶ。
  - 会話は operator が決めるので、ボタンを分ける。
  - 主要操作は、この 2 つだけになる(ファイルは「worktree」の分類に、条件付きで出す。下の「終了 task とファイル」)。
- **反例**: any runner へ落ちてはいけない repo がありうる。例は、assigned の runner にしかない環境に依存する作業である。
  - このため、any runner へ落ちるときは、label にそれを必ず出す(`→ any runner(host-a は満杯)`)。押す前に読めるようにする。
  - assigned だけに送る明示のボタン(`tk.C19` / `C20`)は、その他の操作の「再開」に残す。
  - 落ちてはいけない repo かどうかを、WebUI が知る手段はない(task の情報にそうした印はない)。そのため自動で止めることはしない。

「使える」の判定(現在のコードを読んだ結果。推測を含めない):

| assigned の runner の状態 | 今の server の挙動(foreground の resume) | このボタンの行き先 |
|---|---|---|
| 接続していない | 候補が 0 件。runner を指定した要求は `PinnedNotFound` で拒否される(`server/task_handler.go:2100-2101`)。候補は接続中の runner から作られ(`Registry.Candidates`、`server/registry.go:549-559`)、切断した runner は registry から消える(`server/registry.go:319`) | any runner |
| 接続していて満杯(`len(ActiveTasks) >= MaxTasks`。snapshot では status `Busy`、`server/registry.go:183-192`) | **拒否される。待ち行列には入らない。** interactive の open は queue できず、`RunnerBusy` で即座に失敗する(`server/task_handler.go:2176-2179` とその comment)。WebUI には `runner busy` という error として届き(`cli/open_interactive_wasm.go:185-186`)、今の 1 タップ再開は `alert` を出して終わる(`main.js:6964`) | any runner |
| 接続していて空きがある(status `Idle`) | 受け付けられる | assigned |
| task に assignedTo がない | — | any runner |

- 判定は直前の snapshot(`lastRunnerRows`)で行う。
- snapshot の後に runner が満杯になると、要求は `RunnerBusy` で拒否される。そのときは error を `alert` で終わらせない。同じ場所に `any runner で再開` のボタンを出す。
- any runner を選んでも、repo を扱う runner が 1 台だけでその runner が満杯なら、同じく `RunnerBusy` になる。複数の (runner, agent) が当てはまれば、runner picker が開く(`server/task_handler.go:2166-2170`、`routeAmbiguous` `main.js:7219`)。
- background の再開は queue に入る(`server/task_handler.go:2056` の comment)。ただし background の task には 1 タップ再開を出さない(`main.js:6974`)。このボタンは foreground の再開にだけ使う。

- agent は task 自身のものを使う(agent を空で送り、server が task の profile を取る。`resumeArgsModel` `task_models.js:772-775`)。別の agent で再開するときは、その他の操作の「再開」の分類にある Agent select と 4 種を使う。

その他の操作の「再開」の分類に、次を置く。

- 明示の 4 種(`tk.C19-C22`)
- Agent select(`tk.C24`)
- ▶ Resume…(`tk.C23`)

background の task では、主要の 2 つの再開ボタンの代わりに ▶ Resume… を出す。background の task は prompt と deadline を要するため(`main.js:6941-6953`)。

**終了 task とファイル(server の制約。§11 U9)**:

- ファイルはわりとよく使う(UR-2)。
- しかし server は、Running / Detached 以外の task のファイル一覧と転送を `NoSuchTask` で拒否する(`server/file_transfer.go:31-33, 111-112`)。
  - ファイル画面の task select も、live な task だけを並べる(`main.js:3343-3347`)。
  - 現在の sheet は、終了 task にも 📁 を出している(`main.js:9021-9027`。gate がない)。押しても一覧は出ないはずである(コードからの推論。画面では未確認)。
- 一方、⌨ コマンド実行(exec)は、終了 task でも worktree が disk に残っていれば動く(`main.js:8993-8996` の comment: 未 commit の作業を残して終わった task は tree を保つ)。ファイルだけが status で拒否されている。

**決定(DECIDED(operator, 2026-12-09)。§11 U9 の A)**: 終了 task の未 commit のファイルも、WebUI で見られるようにする。

- **終了 task の 📁 ファイルは、worktree が残っている task にだけ出す。それ以外は隠す。**
  - 残るのは、dirty のまま終わった task である。runner は終了時に `RemoveIfClean` を呼び、未 commit の変更があれば worktree を消さずに残す(`runner/session.go:1083-1088`)。
  - exec は status ではなく、この worktree があるかどうかだけで動く(`runner/exec_run.go:32-33` の comment)。
  - clean に終わった task は worktree が消えているので、出さない。
- 置き場は「worktree」の分類である。主要操作は再開の 2 つのまま(U5 の A)。
- ⎇ Git は、どの状態でも「worktree」の分類に置く。commit 済みの内容は、retained branch から読める(`main.js:9028-9029`)。

**依存(server の変更)**:

- 今の server は、Running / Detached 以外の task のファイル操作を拒否する(`server/file_transfer.go:31-33, 111-112`)。
- この判定を「worktree が残っているか」に変える変更は、**別の spec と別の担当の仕事**であり、この設計書の範囲の外である。
- その変更が land するまで、終了 task の 📁 ファイルは**すべて隠す**。押しても server が拒否するボタンを出さないため。
- 「worktree が残っているか」を WebUI が知る手段は、今はない。
  - task の snapshot にその印はない。
  - exec が `no_worktree` を返すことで分かるだけである(`runner/protocol/message.bgn:6586-6588`)。
  - そのため、server の変更の spec には、この情報を WebUI に渡す方法も含める必要がある(表示の条件として、この設計書が求めること)。

### 5.3 その他の操作: 34 種の割り当て

棚卸し `tk.C1-C35`(C24 は select なので、ボタンは 34 種)を、**1 つ残らず 1 か所に**割り当てる。主要操作に出したボタンは、その状態ではその他の操作に出さない。

| 分類 | ボタン(`tk.` ID) | 種数 |
|---|---|---|
| (見出しの横) | ⧉ Copy id(C1) | 1 |
| 見る | 💬 チャット(C7)、↪ Reattach(C8)、🔍 プレビュー(C9)、☑ グリッドに含める(C10。置き場は詳細ではなく grid overlay。下の例外 2)、▦ この配下をグリッド(C17)、▦ 配下のみ(C18) | 6 |
| 実行状態 | 🔔 知らせる…(C11)、🧹 進捗を消す(C12)、⇄ foreground に切替(C13)、⇄ background に切替…(C14) | 4 |
| 再開 | ▶ Resume assigned(C19)、▶ Resume conversation assigned(C20)、▶ Resume any runner(C21)、▶ Resume conversation any runner(C22)、▶ Resume…(C23)。C24 の Agent select もこの分類に置く。終了 task の主要の「▶ 会話を継いで再開」と「▶ 新しく再開」は、C19〜C22 のどれかを規則で選んで送る入口で、新しい種ではない(§5.2 D3) | 5 |
| 記録 | ▤ PTY 記録(C15)、✎ 会話記録(C16) | 2 |
| worktree | 📁 ファイル(C33)、⎇ Git(C34)、⌨ コマンド実行(C32)、▶ action を実行(C31) | 4 |
| 権限 | 🎯 到達範囲を見る(C26)、🔮 caps set / spawn をプレビュー(C27)、🔑 caps/scope 再付与(C28) | 3 |
| 関係と名前 | 🌳 ツリーで見る(C25)、⇄ 親タスク変更(C29)、✎ 名前を変える(C30) | 3 |
| 紐づき | ⏱ Schedule(C2)、⚑ Issue(C3)、🔑 Credentials(C4)、⟳ Re-key…(C5) | 4 |
| 危険 | ✕ Cancel(C35)、✕ Revoke(C6) | 2 |
| **計** | | **34** |

表示条件は現在の `buildTaskSheet` の gate(`main.js:8723-9043`。`tk.` §3 の状態別の表)をそのまま使う。分類は表示する場所を変えるだけで、出す・出さないの条件は変えない。ただし例外が 2 つある。

1. **📁 ファイル(C33)は、Running / Detached の task と、worktree が残っている終了 task に出す**(DECIDED(operator, 2026-12-09)。U9 の A)。
   - 終了 task の分は、server の変更が land するまで隠す(§5.2「依存」)。
   - Held・Queued には出さない(PROPOSED。server が拒否するため。`server/file_transfer.go:31-33, 111-112`)。
   - live な task では、機能は変わらず届く。台帳の行(`T-051`)の機能は落ちない。
2. **☑ グリッドに含める(C10)は、詳細から外し、grid overlay の「含める session」panel に置く**(DECIDED(operator, 2026-12-09)。U6 の D-8 (b))。置き場が変わるだけで、34 種の数は変わらない。

### 5.4 詳細の「情報」

| 載せるもの | 出典 |
|---|---|
| meta の全項目(0 も表示する) | `tk.B6`(`main.js:8596-8668`) |
| 完全な id と完全な repo path | `tk.B9`(現在は hover でしか見えず、tap では届かない) |
| progress の全文と age、title、prompt の全文 | `tk.B7`、`tk.B8` |
| extra args、one-shot の注記、credential meta | `tk.D1-D3` |

key と値の表として描く。1 本の文字列につながない(§1 の 3)。

## 6. 管理ハブと管理系の画面

### 6.1 管理ハブ(390px)

```
← その他
管理
  ⏱ Schedules        3 件
  ⚑ Issues           open 2
  🔑 Credentials     1 件
  ⚙ Actions          4 件
  🖥 Runners         2 接続 · 鍵 3
  🛡 権限            棚卸し · spawn 既定
データ
  📁 ファイル
  ⎇ Git
  🔌 接続            forward 1 · exec 0
セッション
  ⌨ 端末            attach なし(§8.2 の案内)
```

件数は、既に poll で持っている値だけから出す。「端末」の行は第 2 版で足した。端末を常設の nav から外したので(§3.1 N1)、attach していないときの入口になる。ハブを開くために新しい RPC は呼ばない。

### 6.2 管理系の画面の共通の形

決定 M1(PROPOSED): Schedules / Issues / Credentials / Actions / Runners は、どれも同じ形にする。

- **一覧画面**: 上に「＋ 新規」。行は §4.1 と同じ 3 行の形(kit の行部品)。
- **詳細画面**: 戻る、見出し、本文、操作。操作のボタンは本文の下で折り返す。

根拠:

- 現在は 6 個の dialog が `.schedules-modal` の幅を共有している。footer に 5〜6 個のボタンを並べ、左にはみ出している(VR はみ出し表、`mg.#15, #20, #36`)。
- 画面にすれば、footer の幅に頼らずに済み、戻る操作も使える。

| 画面 | 一覧に出すもの | 詳細の操作 | 出典 |
|---|---|---|---|
| Schedules | `schedule ls` の行(文言は Go) | Run now / ✎ Edit(→ 新規作成の編集) / Delete / task →(紐づいた task へ) | `mg.#14-18` |
| Issues | `issue ls` の行 | Decide and start / Drop / Propose / ✎ Edit(→ 新規作成の編集) / Reopen / Delete | `mg.#19-26` |
| Credentials | `credential ls` の行と ⧉ | ＋ 発行 / Re-key / Revoke。発行の結果の secret はこの画面でだけ 1 回出す | `mg.#27-31` |
| Actions | `action ls` の行 | ＋ New / ✎ Edit / Delete(定義の form は画面内で開く) | `mg.#32-34` |
| Runners | 接続中の runner の行(状態、agent、roots、保持している task) | 行: ⏏ Kick / 📜 Log。画面の上: 📜 Server log。節「登録鍵」: ＋ Enroll / ✕ Unenroll / ⧉。節「dial」: ＋ Dial record / ✕ Remove / ⇄ Dial once | `mg.#36-45` |
| 権限 | 権限の棚卸し(capability ごとの持ち主) | 持ち主を押すとツリーへ移る。節「spawn 既定の権限」(§8.1 と同じ state) | `mg.#46`、`mg.#53` |

決定 M2(PROPOSED): **Issues の Decide の form は、使う権限を form の中に表示する**。

- 権限は spawn 既定の権限で、現在の Compose の panel と同じ state である(`main.js:1245-1249`)。
- form には「権限: caps none · scope subtree [変更]」の 1 行を出す。[変更] は権限画面の「spawn 既定の権限」節を開く。

根拠: 現在は、権限の出どころが dialog から見えない(`mg.#21`)。

## 7. 同じ役割の画面が 2 か所にあるものの統合

| # | 現状(出典) | 統合後 | 状態 |
|---|---|---|---|
| 1 | schedule の作成と編集は Compose、一覧・詳細・実行・削除は dialog(`mg.` §3-1) | Schedules 画面の＋新規 / ✎ Edit は、新規作成画面を schedule のタブ(編集モード)で開く。保存したら schedule の詳細へ戻る | PROPOSED |
| 2 | issue の起票は Compose、編集は dialog 内(`mg.` §3-2) | 起票も編集も新規作成画面で行う。保存したら issue の詳細へ戻る | PROPOSED |
| 3 | caps / scope の編集 UI が 5 か所にあり、実装は 2 系統(`mg.` §3-3) | 画面上は**同じ 1 つの権限 block** を、新規作成 / 再付与 / Resume… / credential 発行 / delegation の 5 か所で使う。部品の実装は next-architecture が決める | PROPOSED |
| 4 | 再付与と what-if が同じ dialog で、入口が 3 つ(`mg.` §3-4) | 詳細の「権限」に 🔮 と 🔑 を残す(34 種の割り当てを守る)。どちらも同じ dialog をモード違いで開く。🔮 は残す(§10 D-4) | 🔮 を残すこと: DECIDED(operator, 2026-12-09。U6 の D-4)。同じ dialog を 2 つのモードで開く形: PROPOSED |
| 5 | ツリーを開く入口が 5 つ(`mg.` §3-5) | 入口はすべて残す。行き先は一覧のツリー表示 1 つ | PROPOSED |
| 6 | Server log は Runners の h2、Runner log は runner の行(`mg.` §3-6) | Runners 画面の上部と各行に置く。dialog は 1 つのまま | PROPOSED |
| 7 | runner の管理が、Runner keys dialog と runner 行に分かれている(`mg.` §3-7) | Runners 画面 1 つにまとめる(§6.2) | PROPOSED |
| 8 | credential の入口が 3 つ(`mg.` §3-8) | Credentials 画面。詳細の 🔑 Credentials はそこへの link として残す(§10 D-5) | link を残すこと: DECIDED(operator, 2026-12-09。U6 の D-5)。Credentials 画面へまとめること: PROPOSED |
| 9 | 管理系の chip が grid の選択と同じ行にある(`index.html:89-98`) | 管理ハブ / 左 nav へ移す。grid の選択は grid の中へ移す(下の 13) | PROPOSED |
| 10 | live task が runner 行・一覧・概要の 3 か所に出る(VR 不統一 11) | 一覧と Runners の 2 か所にする(概要は N4 で廃止)。Runners の task 行は詳細への link | PROPOSED |
| 11 | 接続状態が pill と帯の 2 か所(VR 不統一 11) | N6 | DECIDED(operator, 2026-12-09。U6 の D-2・D-6) |
| 12 | 「通知」という語が、送る form と見張りの両方を指す(VR 不統一 10) | 見張りの menu の label を「🔔 知らせる…」に変える。「通知」は画面名(feed と送信)だけに使う | PROPOSED |
| 13 | grid の選択が 3 か所: sheet の toggle、☑全 / ☐全解除、grid(`ss.P6`) | grid overlay の中に「含める session」の選択 panel を置き、☑全 / ☐全解除と詳細の ☑ をそこへ移す(§10 D-8 の (b)) | DECIDED(operator, 2026-12-09。U6 の D-8 (b)) |
| 14 | ファイル / Git は独立の tab で、task select を持つ(`dt.#1, #6`) | 詳細の「worktree」から、その task で開く。task select は画面内に残す(管理ハブから task なしで開いたとき用) | PROPOSED |
| 15 | 見張り中の一覧は接続 tab にあり(`index.html:376`)、見張りを仕掛けるのは 🔔(`ss.W6`) | 通知画面の節「見張り中」へ移す(kill を含む) | PROPOSED |
| 16 | 概要と、state 順の一覧(shot `overview-390.png`、`cli/task_order.go:71`) | N4 | DECIDED(operator, 2026-12-09。U6 の D-7) |
| 17 | 「id で開く」と検索欄(`index.html:80-87`) | 1 つの検索欄にまとめる(§4.4) | DECIDED(operator, 2026-12-09。U6 の D-3) |

## 8. その他の画面

### 8.1 新規作成 / 編集(manage)

決定 C1(PROPOSED): 全画面の form にし、上部に session / schedule / issue のタブを置く。

- **表示していないタブの欄は、描かず、送らない**(`composeFormFor`、`task_models.js:699`)。
- 現在は `[hidden]` が `display:flex` に負けて、別のタブの欄が見えている(VR 不統一 8・13)。この画面では、見えている欄と送る欄を一致させる(§12 の受け入れ条件)。

「権限」節は spawn 既定の権限を直接編集する。この state は全ての session 起動の既定でもある(`mg.` §5.3、`sessionReq` `main.js:402-452`)。そのため節の見出しに「この画面と、コマンドの `session new` と、Issues の Decide が使う既定」と書く。

送信後の移動先:

| 送信したもの | 移動先 |
|---|---|
| foreground の session | 端末 |
| stream の session | 端末(chat) |
| detached / background の session | 新しい task の詳細 |
| schedule / issue | 作成したものの詳細 |
| 編集 | 開いた元の詳細 |

### 8.2 端末(session)

- 入口(第 2 版): 390px では常設の nav に置かない(§3.1 N1)。入口は次のとおり。
  - attach 中に header に出る chip
  - 詳細の「見る」にある ↪ Reattach、💬 チャット
  - 新規作成の結果
  - 管理ハブの「端末」
  - 1280px の左 nav(§9)
- 共有 xterm は 1 つで、この画面にだけ置く(制約 (c)、§13)。
- chat を出すときは、同じ画面で xterm と touch keys を隠す(`main.js:5619-5623`)。
- 上部には次を置く。
  - attach 先の 1 行(`ss.T7`)
  - 「切断」(現在の「Stop streaming」。文言を変える。`ss.T5`)
  - 🔔 知らせる…
  - quick reattach(`ss.T6`)
- 何も attach していないときは、「タスクの詳細から Reattach する」案内と、live な session 上位 3 件への link を出す。根拠: 空の枠だけが出て案内がない(VR 導線、`terminal-empty-1280.png`)。
- 390px で soft keyboard が開いている間(visualViewport の高さが window より低い間)は、**下部の nav を隠す**。端末と touch keys の高さを確保するためで、現在の `100dvh - 4rem` の flex 列(`style.css:270-289`、`ss.T2`)と同じ目的である。

### 8.3 preview と grid(session、overlay)

- preview は全画面の overlay にする。⏸ の幅は 44px 以上にする(現在は 390px で 25×38。VR)。preview は日常的に使う(UR-1)ので、詳細の主要操作から 1 タップで開く(§5.2)。
- grid は全画面の overlay にする。上部に「含める session」の選択 panel を置く(§7 の 13)。
- 閉じると、開いた元の画面に戻る。

grid の扱い(第 2 版):

- grid は WebUI ではあまり使わない。画面が小さいためで、TUI ではよく使う(UR-6)。
- **grid の overlay は残す**(DECIDED(operator, 2026-12-09)。U6 の D-8 (b) は、☑ を grid overlay の panel へ移す案で、overlay があることを前提にしている)。
  - 機能は CLI・TUI・WebUI の 3 つにそろえる方針がある。その例外は「機能として不可能」な場合だけである(memory `feedback_features_span_all_three_uis`)。
  - grid の overlay を落とすと、TUI(grid の画面 `tui/grid.go`、`grid` verb の受け口 `tui/dispatch.go:112`、`cli.GridSet` の呼び出し `tui/app.go:2843`)にあって WebUI にない機能ができる。
  - コマンド `grid` だけを残すと、開いた先の表示がなくなる。
- **入口は目立たない場所に置く**(PROPOSED)。
  - 一覧の上端の `▦`(§4.4)と、詳細の「見る」の ▦ 2 種だけにする。
  - 一覧の上端の ▦ は小さい icon にする。
  - 主要操作には出さない。
- 詳細の ☑ グリッドに含める(C10)は、grid overlay の「含める session」panel へ移す(DECIDED(operator, 2026-12-09)。§10 D-8 の (b))。

### 8.4 通知(session)

節は 4 つ。

| 節 | 中身 | 出典 |
|---|---|---|
| feed | 通知の一覧。項目のタップでは、詳細・preview・reattach・chat・resume を出す | `ss.W1`、`ss.W3` |
| タスクの出来事 | task と runner の event の記録(新しい順、500 件まで、このページを開いてからの分)。コマンドの出力には混ぜない(operator, 2026-12-24)。toast と音は出さない | `tk.H19` |
| 送信 | operator が自分で通知を送る form | `ss.W4` |
| 見張り中 | 仕掛けた見張りの一覧と kill | `ss.W6`、`dt.#25` |

toast は kernel が全画面に出す(`ss.W2`)。

**nav に常設するか**: **今は常設の nav に置く。使わなくなったら見直す**(DECIDED(operator, 2026-12-09)。§11 U8 の A)。判断の材料は次のとおり。通知は、使う時期と使わない時期がある(UR-4)。この性質から、次の 2 つが同時に言える。

| 観点 | 内容 |
|---|---|
| 常設しない方へ働く | 使わない時期は、nav の 1 枠が空いたままになる |
| 常設する方へ働く | 届いた通知は、どの画面にいても toast で出る(kernel)。しかし feed の項目から preview・再開へ進む操作(`ss.W3`)と、見張り中の一覧は、この画面にしかない。使う時期にこれを 2 タップ先に置くと、毎回 1 手増える |

どちらのコストが大きいかを決めるには、「使う時期に、toast だけで済ませているか、feed を開いているか」の情報が要る。この情報がないまま、まず常設に置いた。見直すときは、U8 の B(header の 🔔)か C(管理ハブ)へ移す。

### 8.5 コマンド(tasks)

- 入力欄と出力履歴。出力は 2000 行まで(`main.js:4549`)。
- ボタン操作の結果(現在 `appendCmdOutput` に書いているもの)もここに入る。
- 1280px では画面下に常駐するバーにし、出力は畳める。
- verb の規則と dispatch は変えない(`tk.H2-H20`)。
- 置き場所以外は変えない。`ls --filtered` は、今は DOM の `.task-row` を読んでいる(`main.js:4851-4852`)。これは一覧が表示している行の model から作る(受け入れ条件 §12)。

**貼り付けで使うための要件**(第 2 版。根拠は UR-9: agent が示した `harness-cli …` の行を、このコマンド欄に貼って実行する):

| # | 要件 | 状態 | 根拠 |
|---|---|---|---|
| K1 | **行頭の `harness-cli` を受け付ける**。行頭の token が `harness-cli` なら取り除いて実行し、出力に「`harness-cli` を省いて実行した」と 1 行出す | PROPOSED | 現在は token[0] をそのまま verb として扱う(`cmdline.js:311-314`)ので、`harness-cli ls` は `unknown command: harness-cli` になる(`cmdline.js:959-960`)。agent が示す形は `harness-cli` で始まる |
| K2 | **入力欄を複数行の textarea にする**。390px で 3 行以上が見える高さにし、貼った行の全体を実行前に読めるようにする | PROPOSED | 現在は 1 行の `<input type="text" size="80">`(`index.html:314`)。長い 1 行は横に流れて、貼った内容を確かめられない |
| K3 | **改行を含む貼り付けを扱う**。行末の `\` と改行(shell の継続行)は、空白 1 つにつなぐ。それ以外の改行で区切られた複数の行は、実行前に「N 件のコマンド」と一覧で示す。operator が押したら 1 件ずつ順に実行し、失敗したら止める | PROPOSED | HTML の仕様では、`<input type="text">` は値の改行を取り除く(value sanitization の "strip newlines")。そのため現在の欄に複数行を貼ると、行がつながって別の命令になりうる(仕様からの推論で、browser での確認は未確認)。agent が示す例には継続行や複数行が含まれうる |
| K4 | **shell の構文を検出して止める**。`\|`、`>`、`&&`、`;`、`$(`、`` ` `` を含む行は実行しない。「この欄は shell ではない」と、その token を示す | PROPOSED | `tokenize`(`cmdline.js:61-84`)は引用符と `\` だけを扱う。`harness-cli ls \| jq` を貼ると、`\|` と `jq` が引数として verb に渡る |
| K5 | **履歴**: 実行した行を新しい順に並べ、タップで入力欄に戻す(mobile には ↑ キーがない)。1280px では ↑ / ↓ でも辿る。保存はページを開いている間だけにし、storage には書かない | PROPOSED | 現在は履歴がない(keydown は Enter だけを見る。`main.js:4917`)。貼る行に secret を含む引数が入りうるので、storage への保存は別の判断にする |
| K6 | **貼り付けの操作**: 入力欄は、長押しで出る OS の貼り付けに頼る。clipboard を読む「貼り付け」ボタンは作らない | PROPOSED | `navigator.clipboard.readText` は secure context を要する。WebUI は plain ws で開かれ、secure context ではない(制約 (a)、`main.js:4085-4090` の comment) |
| K7 | **結果の見え方**: 1 件の実行ごとに「入力行・成否・出力」を 1 つの塊として出し、実行した塊まで scroll する。長い出力は先頭の N 行で畳み、塊ごとに ⧉(`writeClipboardText`)を付ける。390px では入力欄を下端に置き、結果はその上に積む | PROPOSED | 現在は 1 本の `<pre>` に追記するだけで(`main.js:4550-4571`)、どこからがどの実行の結果か分からない |

K7 の N は 20 行とする(PROPOSED)。根拠: 390×844 の画面で、等幅 13px の行の高さを約 16px とすると、20 行は約 320px になり、画面の半分に収まる。残りに入力欄と直前の結果の見出しが入る。行の高さは推定で、実測ではない。

K4 で止める token は、K4 に挙げた 6 つで全部とする。

**詳細の「⌨ コマンド実行…」との関係**:

- 2 つは別物である。
  - コマンド欄: verb を WebUI の parser(`harness.parseCommand`)で解き、operator として wasm bridge から送る。
  - ⌨ コマンド実行…: 1 行を、その task の worktree の shell で実行する(`execRunToOutput(t.id, [line], {shell:true})`、`main.js:9003-9019`)。
- operator が使っている入口は、コマンド欄の方である(UR-9)。⌨ は主ではない。
- そのため ⌨ は、詳細の「worktree」の分類に置いたままにする(主要に出さない)。
- §11 U7 は、この回答で答えが出た状態として残す。

### 8.6 data の画面(ファイル / Git / Board / 接続)

**画面の中の配置は data の棚卸しの redo 判定に従う。** この文書が決めるのは、入口と、画面の外枠だけである。

| 画面 | 入口 | この文書が決めること |
|---|---|---|
| ファイル | 詳細の主要操作(live な task。§5.2)、詳細の「worktree」、管理ハブ | task が決まっていれば、その task で開く。終了した task からは、worktree が残っているときだけ開く(U9 の A。server の変更が land するまでは開かない。§5.2)。ボタンの説明文(英文 6 個。VR 不統一 9)は詳細の ⓘ に移す |
| Git | 詳細の worktree、ファイルの行、管理ハブ、コマンド `git` | 同上 |
| Board | 下部 nav | topic 一覧 → topic 画面 → 戻る。topic 画面の 7 個の運用ボタンは `⋯` に入れる(`dt.#15` の「過密」) |
| 接続 | 管理ハブ | 節を 5 つに分ける: topology / 接続一覧 / trsf / forward・exec / Raw。見張り中は通知へ移す(§7 の 15)。topology は 390px でも出す(画面幅に縮めて読める。operator, 2026-12-22。それまでは実装が 600px 以下で隠していた) |
| file preview / editor | ファイル、Git、接続の Raw | 全画面の overlay。HTML の sandbox iframe と pin はそのまま持ち越す(§13) |

## 9. 1280px の配置

決定 W1(PROPOSED)。

- **左の nav**(幅 200px): タスク / 通知 / Board / 端末 / 管理(Schedules・Issues・Credentials・Actions・Runners・権限) / データ(ファイル・Git・接続)。
  - 端末は 1280px では常に出す。縦に並ぶ nav には余白があるため。項目が出たり消えたりすると、下の項目の位置がずれるため。
  - コマンドは nav に置かず、画面下の常駐バーにする。
- **一覧**を選んでいるとき: 中央に一覧(幅 420px)、右に詳細を出す(2 列)。行を選ぶと右が替わり、URL も替わる(形は §3.1 N9)。
- **管理系**: 中央に一覧、右に詳細の 2 列。
- **端末**: 中央と右を合わせた全幅を使う。
- **コマンド**: 画面下に常駐するバー(1 行)。出力は上に開く。
- overlay と dialog は 390px と同じものを使う。dialog の幅は kit が決める。今の 6 通り(VR 不統一 2)を減らすのは kit の仕事である。

根拠:

- 1280px で 1 列に積むと、一覧の内側 scroll(`max-height:min(45vh,520px)`、`style.css:309`)で sheet が 1 件強しか見えない(`tasks-1280.png`)。2 列なら、一覧と 1 件の操作が同時に見える。
- desktop で縦に積まない方針は 2026-08-01 の desktop tabs spec と同じ。

## 10. drop 候補(U6 で決定済み)

使用頻度は、どの棚卸しでも測れていない(`tk.` §7、`mg.` §6、`ss.` §0、`dt.` §2)。第 2 版で、§1A の operator の申告がある機能に限って、それを使った。申告は測定ではない。

**operator は、各行を下の「決定」の列のとおりに決めた(DECIDED(operator, 2026-12-09)。U6。第 2 版の推奨と同じ)。** drop しなかったものは、§14 の対応表のとおり新しい画面に載せる。

| # | 候補 | 出典 | drop したときの利点 | drop したときの不利益 | 決定(DECIDED(operator, 2026-12-09)) |
|---|---|---|---|---|---|
| D-1 | `taskActivityMs`(JS で書き写した活動時刻) | `tk.G3` drop。`main.js:8464` と `cli/task_order.go:76` | grid の並びが Go の規則と一致する | なし(機能は `orderTasks("activity")` で代わる) | drop |
| D-2 | 「connected」を 1.5 秒出す帯 | `ss.N3` drop。`main.js:283-287` | 接続表示が pill 1 か所になる | scroll して pill が見えない位置にいると、回復に気づけない(`ss.N3` の反論)。N6 は header を固定するので、この不利益は小さい | drop |
| D-3 | 「id で開く」dialog(`#task-actions-modal`) | `index.html:979`、`main.js:7493-7545` | 検索欄(§4.4)と詳細の route が同じ役を果たす。dialog が 1 個減る | 現在の固定の場所(`5fcc8ebc`)に慣れた手順が変わる | drop |
| D-4 | 詳細の 🔮(caps set / spawn をプレビュー) | `tk.C27`、`mg.#49` | 再付与 dialog の中に プレビュー ボタン(`index.html:734`)があるので、入口が 1 つ減る | 「見るだけ」のつもりで開いても、適用ボタンのある dialog に入ることになる。spawn の what-if は 🔑 側のモード切替になる | 残す(34 種の割り当てを崩さないため) |
| D-5 | 詳細の 🔑 Credentials(credential task 用) | `tk.C4`、`mg.` §3-8 | 管理ハブの Credentials と同じ一覧を開くだけ(`main.js:8814`) | credential task から一覧へ移るのに 2 タップ増える | 残す(紐づきへの link として) |
| D-6 | 帯と pill の二重表示のうち、帯 | VR 不統一 11 | D-2 と同じ | 再接続中の試行回数と次回までの秒数(`main.js:289-291`)は帯にしか出ない | 帯は再接続中 / 切断中だけ残し、「connected」の帯だけを drop(= D-2) |
| D-7 | 概要 tab | `ss.O1` redo、N4 | 入口が 1 つ減る。一覧の state group と同じ情報になる | 1 画面でホスト・ポート・Board 数を見る場所がなくなる(管理ハブの件数で一部を補う) | drop(統合) |
| D-8 | 詳細の ☑ grid に含める | `tk.C10`、`ss.P6` redo。WebUI での grid の使用は少ない(UR-6) | 下の 3 案の表 | 下の 3 案の表 | **(b) 目立たない場所へ移す** |

**D-8 の 3 案**(第 2 版。(b) に決定)。grid の overlay を残すことは §8.3 に書いた(DECIDED。(b) が前提にしている)。

| 案 | 内容 | 利点 | 不利益 |
|---|---|---|---|
| (a) 残す | 詳細の「見る」に ☑ を置き、grid の選択 panel にも置く | task を見ているその場で、grid の対象から外せる | 少ししか使わない grid(UR-6)のために、詳細の全 live task に 1 ボタン増える。同じ状態を 2 か所で切り替える |
| **(b) 目立たない場所へ移す(決定)** | 詳細からは外し、grid overlay の「含める session」panel にだけ置く(§8.3)。☑全 / ☐全解除と同じ場所 | 選択が grid の中の 1 か所にまとまる。詳細のボタンが 1 つ減る。機能は落ちない(`gridExcluded` で除外する機能、`main.js:835`) | grid の対象を変えるには、grid を開く必要がある。WebUI で grid を使う頻度は低い(UR-6)ので、この追加の手は少ない |
| (c) 削除 | 個別の除外をやめる。grid は常に全 live session か作業集合(▦ この配下)にする | 状態が 1 つ減る | 個別に除外する機能が WebUI からなくなる。TUI と WebUI の差が広がる(§8.3 の 3 UI の方針)。台帳 `T-028` と `S-021` の機能を落とすことになる |

(b) を推奨した理由は、grid そのものを WebUI に残す判断(§8.3)と組になっていることである。grid を残すので、(c) の「機能を落とす」は避ける。WebUI での利用は少ないので、(a) のように全 task の詳細へ出すほどの場所は割かない。

決定の結果、§5.3 の 34 種の数は変わらない。

- D-4・D-5 は残す。
- D-8 は置き場だけが grid overlay に変わる。

drop した 4 行(D-1・D-2・D-3・D-7。D-6 は D-2 と同じもの)の目的がどこへ移るかは、§14 の冒頭に書いた。

## 11. USER decision

**残る USER decision(第 4 版の時点)**: なし。

- 第 3 版で残っていた U3・U8・U9 は、operator が 2026-12-09 に決めた。
- U9 の A は、server の変更(別の spec、別の担当)が land するまで画面に出ない(§5.2「依存」)。

全体の表。状態は最後の列に書く。

| # | 決めること | 選択肢 | 利害 | 推奨 / 状態 |
|---|---|---|---|---|
| U1 | 一覧の既定の並び(§4.2) | **A**: state / **B**: created(TUI と同じ) / **C**: activity(現状) | A: 行動が要るものが上に来る。lifecycle が変わると group を移る(§4.3 で止める)。B: 作った順で、位置が予測しやすい。待っている task が埋もれる。C: 現状のまま。行が動く原因そのもの | **DECIDED(operator, 2026-12-09): A**(state) |
| U2 | 並べ直すタイミング(§4.3) | **A**: 明示したとき(バー / 絞り込みの変更 / ページを開いたとき)だけ / **B**: A に加えて、一覧に一定時間触れていなければ自動で並べ直す / **C**: 現状(snapshot のたび) | A: 行は動かない。並びは operator が押すまで古いまま。B: 放っておけば新しくなる。触れていない時間の閾値に根拠がなく、閾値をまたいだ直後のタップが外れうる。C: 痛みが残る | **DECIDED(operator, 2026-12-09): A**(明示したときだけ) |
| U3 | 390px の下部 nav(N1。第 2 版で選択肢を作り直した) | **A**(第 1 版): タスク / 端末 / 通知 / Board / その他(5 項目、各 78px) / **B**: タスク / 通知 / コマンド / Board / その他(5 項目、各 78px)。端末は attach 中だけ header の chip / **C**: タスク / 通知 / コマンド / その他(4 項目、各 97.5px)。Board はその他の中 / **D**: タスク / コマンド / Board / その他(4 項目、各 97.5px)。通知は header の 🔔(U8 の B) | A: Reattach が少ない(UR-7)のに端末が 1 枠を使う。B: よく使うコマンド欄(UR-9)と時々見る Board(UR-5)が 1 タップ。78px は 44px の下限を十分に超える。C: 1 項目が広く、文字が詰まらない。Board が 2 タップになる。D: U8 で通知を header に移した場合だけ成り立つ。空いた枠は管理系(頻度は未回答、UR-12)の候補にもなるが、根拠がない | **B**。コマンド欄は使う入口と回答があり(UR-9)、nav の候補で最も強い。78px と 97.5px の差は、44px の下限に対してどちらも足りているので、決め手にならない。Board を 2 タップ先へ下げる理由はない。**DECIDED(operator, 2026-12-09): B**(タスク / 通知 / コマンド / Board / その他。端末は attach 中だけ header の chip) |
| U4 | 狭幅のツリー表示(§4.5) | **A**: 字下げのアウトライン / **B**: SVG と横スクロール(現状) | A: 390px で横スクロールなし。行の形が一覧と同じ。grant の辺(線)は描けず、印で示すことになる。B: 1280px と同じ図。390px で幅 1064px | **DECIDED(operator, 2026-12-09): A**(字下げのアウトライン)。**2026-12-22 に operator が改めた**: 既定は A のまま、「🌳 図で表示」で B に切り替えられる(§4.5) |
| U5 | 終了 task の再開の入口(D3。第 2 版で選択肢と推奨を変えた) | **前提**(UR-3): 再開はよく使う。使うのは 1 タップのボタンで、Resume… dialog はほとんど使わない。4 種のどれを最もよく使うかは決まっていない。行き先(assigned か any か)は「assigned が使えるならそこ、使えなければ any」、会話を継ぐかは毎回の判断、と回答があった / **A**: 主要に 2 つ「▶ 会話を継いで再開」「▶ 新しく再開」を置き、行き先はボタンが選ぶ(label に出す)。明示の 4 種と Agent select と Resume… はその他へ / **B**: 主要に 4 種をそのまま並べる / **C**: 主要に「▶ 再開…」1 つで、選択 dialog の中に 4 種 | A: 人が決めるのは会話の軸だけで、行き先は機械が決める。押す数は今と同じ 1 タップ。any へ落ちるときは label で分かる。落ちてはいけない repo では、operator が label を読む必要がある(D3 の反例)。B: 行き先を毎回人が読んで選ぶ。主要が 4 つになり、最大 3 を超える。C: 毎回 2 タップになり、申告と逆になる | **DECIDED(operator, 2026-12-09): A**(主要に「▶ 会話を継いで再開」「▶ 新しく再開」。行き先はボタンが選び label に出す。明示の 4 種と Resume… はその他へ) |
| U6 | drop 候補 D-1〜D-8(§10) | 各行ごとに drop / 残す。D-8 は (a) 残す / (b) 移す / (c) 削除 | §10 の表 | **DECIDED(operator, 2026-12-09)**: 各行を §10 の「決定」の列のとおり。D-1・D-2・D-3・D-7 は drop、D-4・D-5 は残す、D-6 は再接続中 / 切断中の帯だけ残す、D-8 は (b) |
| U7 | 「貼って実行する」の入口(§8.5) | **回答済み**: 入口は画面下のコマンド欄で、詳細の ⌨ は主ではない(UR-9、operator 申告、2026-12-09) | — | コマンド欄に K1〜K7 を入れる。⌨ は「worktree」の分類のまま |
| U8 | 通知を常設の nav に置くか(§8.4) | **A**: 常設の nav に置く(U3 の B) / **B**: nav から外し、header に未読件数付きの 🔔 を置く / **C**: 管理ハブの中だけに置く | A: 使う時期は feed から preview・再開へ 1 タップ。使わない時期も 1 枠を使う。B: 1 枠が空き、未読があることも header で分かる。header の項目が 1 つ増える(390px で header に `›_` ⋯ chip 🔔 pill が並ぶ)。C: 使う時期に毎回 2 タップになる | **A**(弱い推奨)。使う時期と使わない時期がある(UR-4)。どちらの時期が長いかと、使う時期に feed を開くかの情報がない。外すと戻すときの手順が変わるので、まず残す。根拠は弱い。**DECIDED(operator, 2026-12-09): A**(今は常設の nav に置く。使わなくなったら見直す) |
| U9 | 終了 task のファイル(§5.2) | **A**: server を変え、終了 task でも worktree が disk に残っていればファイルの一覧と取得を許す。gate を exec と揃える(`main.js:8993-8996`)。WebUI の外の変更で、別の spec が要る / **B**: WebUI だけで対応する。終了 task の「worktree」に、retained branch を Git の file 表示で読む「📁 ファイル(commit 済み)」を出す / **C**: 終了 task には 📁 を出さない | A: ファイルが終了 task でも live と同じ画面で読める(UR-2 の申告どおり)。server と protocol の判断が要る。B: WebUI の中で閉じる。読めるのは commit 済みの内容だけで、未 commit の変更は見えない。Git file 表示が tree の一覧を出せるかは未確認。C: 押しても拒否されるボタンが出ない。終了 task のファイルは、⎇ Git で commit 済みの内容を読むしかない。申告(UR-2)には合わない | **推奨 A**(B を、A ができるまでのつなぎにする)。理由: 未 commit の作業を残して終わった task の中身を見たい場面では、B では見えない。**DECIDED(operator, 2026-12-09): A**(終了 task の未 commit のファイルも見られるようにする)。server の判定の変更は別の spec と別の担当の仕事である。WebUI は、worktree が残っている終了 task にだけ 📁 を出し、それ以外は隠す。server の変更が land するまでは、終了 task の 📁 をすべて隠す(§5.2) |
| U10 | live な task の主要操作の 3 つ目(§5.2) | **A**: 🔔 知らせる… を置く / **B**: 置かない(2 つ) | A: 使う時期に 1 タップ。使わない時期は 1 枠の幅だけを使い、誤タップしても dialog が開くだけ(`main.js:7547-7582`)。B: 主要が 2 つに減り、押し間違いの候補が減る。使う時期には毎回「実行状態」まで scroll する | **DECIDED(operator, 2026-12-09): A**(🔔 知らせる…) |
| U11 | 権限の preset の中身(§17.3) | **A**: §17.3 の 4 つ / **B**: A から「issue を見張る」を外し、issue の bit は個別の chip で選ぶ / **C**: preset を作らず、chip を分類の見出しで畳むだけにする | A: よく使う組み合わせが 1 タップ。「issue を見張る」は読むために編集の bit を含む(読むだけの bit がない、`server/issue_handler.go:313`)。B: 編集の bit を「見張る」の名前で配らずに済む。issue を見張るには、個別の chip を開く。C: 中身を決めずに済む。どの組み合わせかを、毎回人が組み立てることになる | **DECIDED(operator, 2026-12-09): A**(§17.3 の 4 つ)。各 preset の中身(どの bit を入れるか)は、operator が後から直す前提のままである。結果の caps を送る前に示す(§17.2 の 2)ので、名前と中身のずれは画面で分かる |

## 12. 受け入れ条件(観測できるもの)

next-architecture と実装が満たすべき条件。どれも dummy harness と Playwright で観測できる。

1. **行が動かない。** 390px、Active の task 10 件以上、そのうち出力し続ける session が 1 件以上ある状態で、操作をせずに 3 回の poll(5 秒 × 3)を待つ。各行の `getBoundingClientRect().top` が変わらないこと。並べ直しバーを押すと変わってよい。
2. **行の DOM が残る。** 同じ条件で、ある行の要素を `MutationObserver` で見張り、poll をまたいでも要素そのものが削除されないこと(中身の更新はよい)。
3. **行の高さが一定。** 行の高さは、どの task でも同じ値であること(390px と 1280px のそれぞれで)。
4. **一覧の長さ。** 390px で task が 25 件のとき、`document.scrollingElement.scrollHeight` が、現在の 8 件の 8806px(VR)より小さいこと。
5. **押せないボタンがない。** 390px で、全画面・全 dialog・全 overlay について、可視の button の `rect.left >= 0` かつ `rect.right <= innerWidth` であること。高さ 44px 未満のボタンが、touch keys 以外にないこと。測り方は VR の `capture.js` と同じにする。
6. **34 種がすべて届く。** §5.3 の各ボタンに、`tk.` §3 の状態別の表の条件どおりに届くこと(各状態の task で数える)。届く場所は詳細だが、C10 だけは grid overlay である(D-8 (b))。例外は 📁(C33)で、live な task と、worktree が残っている終了 task にだけ出す(§5.3 の例外 1)。
7. **見える欄と送る欄が一致する。** 新規作成で、表示中のタブ以外の欄が `offsetParent !== null` にならないこと。
8. **戻ると位置が残る。** 一覧で 10 件目を開き、詳細から戻ったとき、scroll の位置と、並べ直しバーの件数が保たれていること。
9. **TUI と CLI が変わらない。** `cli/task_order.go` と `tui/` に差分がないこと(並びの既定を変えるのは WebUI 側だけ)。
10. **`ls --filtered`** の出力が、一覧が表示している行と、同じ順で同じ id を返すこと。
11. **貼った `harness-cli` の行が動く**(第 2 版)。コマンド欄に `harness-cli ls` を貼って実行すると、`ls` と同じ出力が出ること(K1)。
12. **改行を含む貼り付け**(第 2 版)。次の 2 つを満たすこと(K3)。
    - `session new --repo X \` と改行と `--prompt hi` を貼ると、1 件のコマンドとして実行される。
    - 継続行のない 2 行を貼ると、「2 件のコマンド」と示され、押すまで何も実行されない。
13. **shell 構文を止める**(第 2 版)。`ls | jq .` を貼って実行すると、何も送らずに、`|` を理由として示すこと(K4)。
14. **履歴**(第 2 版)。3 件を実行した後、履歴の一覧から 2 件目をタップすると、入力欄にその行が戻ること。ページを開き直すと履歴は空であること(K5)。
15. **端末の chip**(第 2 版)。attach していない間は header の chip の枠が空で、attach すると chip が出ること。出たり消えたりしても、header の他の項目の `getBoundingClientRect().left` が変わらないこと(§3.1 N1)。
16. **再開の行き先**(第 2 版)。いずれも §5.2 D3。
    - assigned の runner が満杯(snapshot の status が `Busy`)の終了 task では、2 つの再開ボタンの label が `any runner` を示し、押すと runner を指定しない要求が出ること。
    - assigned の runner が `Idle` なら、label が `host-a` などの runner 名を示すこと。
    - snapshot の後に満杯になって `RunnerBusy` が返ったとき、`alert` ではなく `any runner で再開` のボタンが出ること。
17. **終了 task のファイル**(第 4 版で改めた)。いずれも U9 の A。
    - 終了 task の主要操作には、再開の 2 つだけが出ること。live な task では、📁 が主要操作に出ること。Held・Queued の詳細には 📁 が出ないこと。
    - server の変更が land する前: 終了 task の詳細に 📁 が出ないこと。
    - land した後: dirty のまま終わった(worktree が残った)終了 task では「worktree」に 📁 が出て、未 commit のファイルが一覧に出ること。clean に終わった終了 task では 📁 が出ないこと。

## 13. 持ち越す挙動の実装位置と、置く画面

これらは作り直さず、現在の実装の意味をそのまま移す。

| 挙動 | 現在の実装位置 | 置く画面(単位) |
|---|---|---|
| 共有 xterm の書き手は 1 つ | `main.js:4923`(`new Terminal` は 1 個)、`main.js:4932`(`harness_xtermWrite`)、`showTerminalView` `main.js:5681`、`attachEpoch` `main.js:5098, 5131, 7057, 7241`。Go 側: `cli/open_interactive_wasm.go:63-79, 146-148, 327-338` | 端末画面だけ(session)。preview / grid は別の xterm と cowrite で表示する(`main.js:7802`) |
| 再接続 | `webui/static/reconnect.js:27, 46, 80, 92`、`main.js:258-342`(`registerOnConnected` `:268`)、`cmd/harness-webui-wasm/reconnect.go` | kernel(全画面) |
| plain ws での clipboard の fallback | `writeClipboardText` `main.js:4090-4114`(`execCommand("copy")`、画面内に置いた透明な textarea)。関数名とファイルを `clipboard_test.mjs:26-39` が固定している | kit(⧉ を持つ全画面) |
| keep-awake(unmuted の無音 video) | `main.js:46-168`、`makeVideo` `main.js:56-80` | kernel(⋯ メニュー) |
| board の seq(64 bit の 10 進文字列と BigInt) | `cmd/harness-webui-wasm/main.go:2715-2718`、`webui/static/board.js:20, 106` | Board 画面(data) |
| HTML プレビューの sandbox iframe | sandbox の token `main.js:2507-2508`、`previewShimSource` `files.js:565-694`、`previewFetchTargetAllowed` `files.js:520`、pin の解放 `main.js:3771, 3991` | file preview overlay(data) |
| 53 bit の capability 演算 | `capHas` / `capOr` / `capXor`(`task_models.js:838-844`) | 権限 block(manage)と、ツリーの印(tasks) |
| credential の secret は 1 回だけ見せ、保持しない | `main.js:1482-1485, 1669-1671, 1698-1737, 4888-4897` | Credentials 画面(manage) |
| 再付与は、開いたときの値をすべて書き戻す | `main.js:6645-6656, 6775-6787` | 再付与 dialog(manage) |

画面構成の変更が、これらの挙動に影響する点:

- **secret**: 画面を離れたら secret を DOM から消す。現在は dialog の close event で消している(`main.js:1734`)。新しい構成では、画面の unmount がこれに当たる。コマンドの `credential new` で発行したときは、Credentials 画面へ移動して表示する。現在 dialog を開いている(`main.js:4888-4893`)のに当たる。
- **再付与**: dialog を開いている間は、task の checklist を作り直さない(`main.js:8504-8508`)。この挙動を移す。

## 14. 機能の対応表(どの機能も落とさない)

棚卸しの全 ID を、新しい画面に割り当てる。「→」の先は §3.2 の画面名。

**台帳との突き合わせ**(第 2 版):

- パリティ台帳(commit `6b3f339f`)は 219 行ある。
  - 再現コマンド: `git show 6b3f339f:docs/superpowers/specs/2026-12-09-webui-next-parity-ledger.md | grep -cE '^\| [TMSD]-[0-9]{3} '` → `219`
- 台帳の行とこの表の行の対応:

| 台帳の行 | この表の行 |
|---|---|
| `T-001`〜`T-085` | 14.1 の A1〜A9、B1〜B9、C1〜C35、D1〜D3、E1〜E2、F1〜F4、G1〜G3、H1〜H20。台帳の 2 列目の棚卸し ID と一致する |
| `M-001`〜`M-056` | 14.2 の #1〜#56 |
| `S-001`〜`S-049` | 14.3 の T1〜S1 |
| `D-001`〜`D-029` | 14.4 の #1〜#29 |

- 台帳にない行が 2 つある。14.1 の A10(Runner の task 行)と F5(権限の棚卸し)である。tasks の棚卸しが、他の領域の行として対象外にしたもので、台帳では `M-042` と `M-046` に入っている。
- 第 2 版・第 3 版は、行の置き場を変えただけで、行を足しても消してもいない。台帳の 219 行は、どれも下の表のどこかに置き場がある。

**第 3 版での再確認**:

- 台帳の行数は 219 のまま(上の再現コマンドを第 3 版で再実行した)。
- 下の表の ID は第 2 版と同じで、増減はない。
- 第 3 版で置き場が変わった行:

| 台帳の行 | 機能 | 第 3 版での置き場 |
|---|---|---|
| `T-051` | 📁 ファイル(C33) | live な task: 主要操作。worktree が残っている終了 task: 「worktree」の分類(U9 の A。server の変更が land するまでは隠す)。Held・Queued: 出さない。機能は live な task で届く |
| `T-028` | ☑ グリッドに含める(C10) | grid overlay の「含める session」panel(D-8 (b)) |

drop に決まった行(U6)の目的の移り先:

| drop | 台帳の行 | 目的の移り先 | 落ちるもの |
|---|---|---|---|
| D-1 | `T-065`(G3 `taskActivityMs`) | grid の並びを `orderTasks("activity")` で決める | JS の書き写し(実装)。機能はない |
| D-2 / D-6 | `S-029`(N3 connected の帯) | header の pill(N6)。再接続中・切断中の帯は残す | 回復時に 1.5 秒出る帯だけ |
| D-3 | `T-006`(A6)と `S-012`(T12)の dialog の部分 | 検索欄(§4.4)と詳細の画面 | 固定位置の dialog だけ。id で task を開く機能は残る |
| D-7 | `S-048`(O1 概要) | 介入待ちと件数は一覧の state group。ホストは Runners、ポートは接続、Board 数は Board(N4) | 1 画面にまとめた表示だけ |

どの行も、目的の移り先がある。消えるのは表示の形と JS の写しだけで、operator が使う機能は落ちない。

### 14.1 tasks の棚卸し(`tk.`、85 行と対象外 2 行)

| ID | 機能 | 新しい場所 |
|---|---|---|
| A1 | 状態 chip | 一覧(§4.4) |
| A2 | 文字列 filter | 一覧の検索欄(key を追加) |
| A3 | 並び select | 一覧(既定は U1) |
| A4 | group 見出し | 一覧 |
| A5 | 終了 task の bound の表示と切替 | 一覧の末尾 |
| A6 | id で開く | 一覧の検索欄に統合(dialog は D-3 で drop。DECIDED) |
| A7 | 空表示 | 一覧 |
| A8 | 自動更新 | kernel(行の固定は §4.3) |
| A9 | reveal | ツリー / Runners から詳細を開く |
| A10 | Runner の task 行 | Runners |
| B1-B5 | dot、badge、repo、busy、agent | 一覧の行 1 行目 |
| B6 | meta 全項目 | 詳細の情報(held_for と err は行にも出す) |
| B7 | now 行 | 一覧の行 2 行目(全文は詳細) |
| B8 | prompt | 一覧の行 2 行目の代替(全文は詳細) |
| B9 | tooltip | 詳細の情報(完全な id と path) |
| C1-C35 | sheet のボタン | 詳細(§5.2 / §5.3)。第 2 版で動いたもの: C8 Reattach は「見る」へ。C33 ファイルは live の主要へ。終了 task では、worktree が残っているときだけ「worktree」に出す(U9 の A。server の変更待ち)。Held・Queued では出さない。C34 Git は「worktree」へ。C19-C22 は、終了 task の主要の 2 つの再開ボタン(行き先を自動で選ぶ。U5 A、DECIDED)から送られる。明示の 4 種、C24 Agent select、C23 Resume… は、その他の「再開」に残る。C10 は grid overlay へ(D-8 (b)、DECIDED) |
| D1-D3 | 情報行 | 詳細の情報 |
| E1 | 常に開く sheet | 詳細へ置き換え |
| E2 | 毎回の作り直し | 受け入れ条件 §12-2 |
| F1-F4 | ツリー、強調、reach、what-if | 一覧のツリー表示 |
| F5 | 権限の棚卸し | 権限 |
| G1 | グリッド表示 | 一覧の ▦ → grid |
| G2 | ☑全 / ☐全解除 | grid overlay の選択 panel |
| G3 | `taskActivityMs` | D-1 で drop(DECIDED)。grid の並びは `orderTasks("activity")` |
| H1 | 入力と出力 | コマンド(下部 nav。貼り付けの要件 K1〜K7、§8.5) |
| H2-H20 | verb、banner、toast | コマンド(toast は kernel) |

### 14.2 manage の棚卸し(`mg.#`)

| ID | 機能 | 新しい場所 |
|---|---|---|
| 1 | Compose の tab | 新規作成のタブ |
| 2-10 | session を開く、指定、条件、PTY など、caps、scope、scope-for、委譲、spawn の上限 | 新規作成の session タブ。6-10 は権限 block |
| 11 | schedule を作る | 新規作成の schedule タブ(Schedules の＋新規からも) |
| 12 | schedule を編集 | 新規作成の編集モード |
| 13 | issue を起票 | 新規作成の issue タブ(Issues の＋新規からも) |
| 14-18 | Schedules の一覧、詳細、Run、Delete、task → | Schedules |
| 19-26 | Issues の一覧、詳細、Decide、Drop、Propose、Edit、Reopen、Delete | Issues(Edit は新規作成の編集モード) |
| 27-31 | Credentials の一覧、発行、Re-key、Revoke、secret | Credentials |
| 32-34 | Actions の一覧、定義、削除 | Actions |
| 35 | action を実行 | 詳細の worktree → action 実行 dialog |
| 36-41 | 鍵、Enroll、Unenroll、Dial record、Remove、Dial once | Runners の「登録鍵」と「dial」 |
| 42-45 | Runners 行、Kick、Runner log、Server log | Runners |
| 46 | 権限の棚卸し | 権限 |
| 47-48 | 強調 / 🌳、reach | 一覧のツリー表示(入口は詳細の権限、関係と名前) |
| 49-50 | what-if、再付与 | 再付与 dialog(入口は詳細の権限) |
| 51 | 親タスク変更 | 親タスク変更 dialog |
| 52 | 名前を変える | 名前 dialog(kit の入力 dialog。native prompt から置き換え) |
| 53 | `caps set-defaults` | コマンド(state は権限の spawn 既定と同じ) |
| 54-55 | caps の text、`issue close` | コマンド |
| 56 | `notify_models.js` | 通知 |

### 14.3 session の棚卸し(`ss.`)

| ID | 機能 | 新しい場所 |
|---|---|---|
| T1-T2 | 共有 xterm、サイズの追従 | 端末 |
| T3 | session を開いて端末に載せる | 新規作成 → 端末 |
| T4 | Reattach | 詳細の「見る」(主要ではない。UR-7)、preview、grid、通知 feed、端末の quick |
| T5 | Detach | 端末の「切断」 |
| T6 | 遠端からの close の通知と quick reattach | 端末 |
| T7 | attach 先の表示 | 端末の上部 |
| T8 | Resume して端末に載せる | 詳細の主要の 2 つの再開ボタンと、その他の「再開」(終了 task。§5.2 D3) |
| T9 | runner 選択 | runner picker dialog |
| T10 | touch keys | 端末、preview |
| T11 | fg / bg の切替 | 詳細の実行状態(deadline は kit の入力 dialog) |
| T12 | id で開く | 一覧の検索欄 |
| C1-C3 | chat、承認・質問への応答、turn | 端末(chat の表示) |
| P1-P4 | preview、一時停止、表示モード、preview から Reattach | preview overlay |
| P5-P11 | grid、除外、作業集合、セルの操作、stream セル、badge、再開 | grid overlay |
| N1 | 接続 pill | kernel の header |
| N2 | 再接続の帯 | kernel(暗色にする。VR と `ss.N2`) |
| N3 | connected の帯 | D-2 で drop(DECIDED)。回復は header の pill で示す |
| N4-N5 | 復帰時の再接続、poll | kernel |
| N6-N7 | モバイルモード、低帯域 | kernel の ⋯ |
| N8 | #psk の再読込 | kernel |
| N9-N10 | 再読込、keep-awake | kernel の ⋯ |
| N11 | clipboard | kit |
| W1-W2 | feed、toast と音 | 通知、kernel |
| W3 | feed の項目からの操作 | 通知 |
| W4 | 通知の送信 | 通知 |
| W5 | 監視 menu | watch dialog(「🔔 知らせる…」) |
| W6 | 見張り中の一覧 | 通知の「見張り中」 |
| W7 | task event | kernel(banner の行はコマンドへ) |
| R1-R3 | PTY 記録、on/off、会話記録 | 詳細の配下の画面 |
| O1 | 概要 | D-7 で drop(統合。DECIDED)。中身は一覧の state group、Runners、接続、Board へ |
| S1 | sheet 上のボタン | 詳細 |

### 14.4 data の棚卸し(`dt.#`)

| ID | 機能 | 新しい場所 |
|---|---|---|
| 1-5 | Files の一覧、作成・削除、転送、preview、編集 | ファイル、file preview / editor overlay |
| 6-9 | Git の status 系、base、submodule、他画面からの遷移 | Git |
| 10-11 | ツリーの SVG、reach / what-if | 一覧のツリー表示、再付与 dialog |
| 12 | 権限の棚卸し | 権限 |
| 13-19 | Board の topics、閲覧・送信、運用、購読者、Archives、Chains、Export | Board |
| 20-24 | topology、接続一覧、trsf、forward、exec | 接続 |
| 25 | watcher の一覧 | 通知の「見張り中」 |
| 26 | Raw TCP / HTTP | 接続 |
| 27-29 | `task_models.js`、`selects.js`、wasm bridge | 画面を持たない。各単位が使う(持ち主は next-architecture) |

## 15. ワイヤーフレーム

記法は次のとおり。

- `[ ]` はボタン。`( )` は chip。`▾` は select。
- 390px の図は幅 36 文字。1280px の図は比率だけを示し、寸法は §9 に書いた。

### 15.1 一覧(390px)

```
┌────────────────────────────────────┐
│ タスク     [⌨ 4eb2c352] ● 接続中 ⋯│ kernel。chip の枠は常に確保
├────────────────────────────────────┤
│ [🔍 検索 / id               ] [＋] │
│ (needs you 1)(Active 5)(Fin 20)(All)│
│ [一覧|ツリー]     並び: state ▾  [▦]│
│ ▲ 並べ直す — 移動 2・新しい task 1 │ 出す必要があるときだけ
│ needs you (1)                      │
│ ● Detached wait:2m my-repo  claude │
│   テストの修正中: 3/5 件     3m    │
│   4eb2c352 interactive from=cli    │
│ working (2)                        │
│ ● Running  work:10s api     claude │
│   …                                │
│ ▶ finished (20)                    │ 畳んだ状態
│ 終了 task は新しい 100 件まで [全て]│
├────────────────────────────────────┤
│ タスク 通知 コマンド Board その他  │ kernel(U3 の B。各 78px)
└────────────────────────────────────┘
```

### 15.2 一覧と詳細(1280px)

```
┌──────────┬────────────────────────┬────────────────────────────────────────┐
│ harness  │[🔍 検索/id      ] [＋] │ ← ● Detached my-repo claude  4eb2c352 ⧉│
│ ●接続中 ⋯│(needs 1)(Act)(Fin)(All)│ [🔍 プレビュー][📁 ファイル][🔔 知らせる…]│
│──────────│[一覧|ツリー] state▾ [▦]│ ▸ 情報                                 │
│ タスク   │ needs you (1)          │ 見る       [↪ Reattach][▦ 配下][▦ 配下のみ]│
│ 通知     │ ● Detached wait:2m …   │ 実行状態   [⇄ background…][🧹 進捗]   │
│ Board    │ working (2)            │ 記録       [▤ PTY][✎ 会話]             │
│ 端末     │ ● Running …            │ worktree   [⎇][⌨ コマンド…][▶ action]   │
│ 管理     │ ▶ finished (20)        │ 権限       [🎯][🔮][🔑 再付与…]        │
│  Schedules│                       │ 関係と名前 [🌳][⇄ 親…][✎ 名前…]        │
│  Issues  │                        │ 紐づき     [⏱ Schedule]                │
│  …       │                        │ 危険       [✕ Cancel]                  │
│ データ   │                        │                                        │
├──────────┴────────────────────────┴────────────────────────────────────────┤
│ ›_ [コマンド                                              ] [Run]  ▴ 出力(3)│
└────────────────────────────────────────────────────────────────────────────┘
```

### 15.3 詳細(390px)

live な task は §5.1 の図。終了 task は次の図(第 4 版。U5 A と U9 A は DECIDED)。

```
← タスク                       ⋯
● Failed  my-repo  claude+skills
4eb2c35298b3acfd6768f6cc90af18c9  [⧉]
err=… (1 行)
──────────────────────────────────
[▶ 会話を継いで再開 → host-a      ]   ← 主要操作(2)
[▶ 新しく再開 → host-a            ]      満杯なら → any runner(host-a は満杯)
──────────────────────────────────
▸ 情報
見る          [▦ この配下][▦ 配下のみ]
再開          [▶ Resume assigned][▶ … conversation assigned]
              [▶ Resume any runner][▶ … conversation any]
              Agent ▾   [▶ Resume…]
記録          [▤ PTY 記録][✎ 会話記録]
worktree      [📁 ファイル][⎇ Git][⌨ コマンド実行…][▶ action…]
              (📁 は worktree が残っている task だけ。server の変更が land するまでは隠す)
権限 / 関係と名前 / 紐づき(live と同じ)
```

### 15.4 ツリー(390px のアウトライン / 1280px の SVG)

```
390:                                  1280: 一覧の列が SVG に替わる
│ [一覧|ツリー]  reach: 4eb2c352 view ✕│   ┌────────────────────────┐
│ ● Detached orchestrator     act    │   │  (node)──(node)        │
│   └ ● Running worker-a      see    │   │     └──(node)  grant ─→│
│     └ ● Succeeded worker-b  —      │   └────────────────────────┘
```

### 15.5 新規作成(390px と 1280px)

```
390:                                   1280: 中央 + 右の 2 列分を使う 1 枚の form
┌────────────────────────────────────┐   [session|schedule|issue]
│ ← 新規作成                         │   Repo ▾  Host ▾  Agent ▾
│ [session|schedule|issue]           │   …(390 と同じ欄を 2 列で並べる)
│ Repo ▾ / Host ▾ / Agent ▾          │   ▸ 権限(既定)…
│ Prompt [                         ] │                         [session を開く]
│ 種類 ○interactive ○one-shot ○stream│
│ ▸ 権限: caps none · scope subtree  │
│   (この画面・session new・Decide の既定)│
│ ▸ 録画など                         │
│ [        session を開く          ] │ 主操作は全幅
└────────────────────────────────────┘
```

### 15.6 管理ハブ(390px のみ)

§6.1 の図。

### 15.7 管理系の一覧と詳細(Schedules / Issues / Credentials / Actions で共通)

```
390 一覧:                           390 詳細:
┌──────────────────────────────┐    ┌──────────────────────────────┐
│ ← Issues               [＋新規]│    │ ← Issues                     │
│ ● open  ログイン失敗  repo   2│    │ ● open  ログイン失敗          │
│   proposals 2 · 3h            │    │ body(written by the filer)   │
│ ● closed …                    │    │ proposals …                  │
└──────────────────────────────┘    │ 決定: [proposal ▾] deadline[ ]│
                                    │ 権限: caps none · subtree [変更]│
                                    │ [Decide and start][Drop]      │
                                    │ [Propose][✎ Edit][Reopen]     │
                                    │ [Delete]                      │ 折り返す
                                    └──────────────────────────────┘
1280: 中央に一覧、右に詳細(§15.2 と同じ 2 列)
```

### 15.8 Runners(390px)

```
┌────────────────────────────────────┐
│ ← Runners              [📜 Server log]│
│ 接続中                              │
│ ● Idle host-a 3/4 linux [⏏][📜]   │
│   python bash · /…/repo            │
│   task: Detached 4eb2c352 → (詳細) │
│ 登録鍵                    [＋ Enroll]│
│ ▢ label · prefix  [⧉][✕ Unenroll]  │
│ dial                  [＋ Dial record]│
│ ▢ … [⇄ Dial once][✕ Remove]        │
└────────────────────────────────────┘
1280: 中央に runner / 鍵 / dial の一覧、右に選んだ行の詳細と log
```

### 15.9 権限(390px)

```
┌────────────────────────────────────┐
│ ← 権限                             │
│ spawn 既定の権限  caps none [編集]  │
│ 棚卸し ☐終了も ☐持ち主0も [↻]      │
│ exec_run (act) global  3 holders ▸ │
│   4eb2c352 → ツリー                 │
└────────────────────────────────────┘
1280: 同じ節を中央の列に置き、右にツリー
```

### 15.10 端末(390px と 1280px)

```
390:                                   1280: 中央と右の全幅。touch keys も出す
┌────────────────────────────────────┐   (第 5 版までは「幅 > 600px では出さない現状の挙動に従う」と書いていたが、旧 page の #touch-keys は幅によらず出ていた。隠すのは chat 表示のときだけ(main.js:5635)。2026-12-22 に訂正)
│ attached: 4eb2c352 my-repo [切断] 🔔│
│┌──────────────────────────────────┐│
││ xterm                            ││
│└──────────────────────────────────┘│
│ [Ctrl][Esc][Tab][↑][↓][←][→][⇞][⇟] │ touch keys
├────────────────────────────────────┤
│ タスク 通知 コマンド Board その他  │ keyboard が開いている間は隠す
└────────────────────────────────────┘
```

### 15.11 preview / grid overlay

```
390 preview:                          390 grid:
┌────────────────────────────────────┐ ┌────────────────────────────────────┐
│ ✕ 4eb2c352 wait:2m [⏸][⤓][↪]      │ │ ✕ grid (scope: all)  [含める ▾]    │
│ (縮小した xterm)                    │ │ ┌ cell ⏸ ⤓ ↪ 🔔 ✕ ┐                │
│ [Ctrl][Esc]…                       │ │ └─────────────────┘ 1 列に並べる   │
└────────────────────────────────────┘ └────────────────────────────────────┘
1280: 同じ overlay。grid は格子に並べる
```

### 15.12 通知(390px)

```
┌────────────────────────────────────┐
│ 通知                               │
│ [feed|送信|見張り中 (2)]            │
│ 12:03 warn 4eb2c352 idle  ▸ 操作    │
│ …                                  │
└────────────────────────────────────┘
1280: 中央に feed、右に送信と見張り中
```

### 15.13 コマンド(390px)

```
┌────────────────────────────────────┐
│ コマンド                  [履歴 ▾] │ K5
│ ┌ > ls                     ✓  ⧉ ┐ │ 実行ごとの塊(K7)
│ │ 4eb2c352 Detached …            │ │
│ └ (+12 行) ▸                     ┘ │ 20 行を超えたら畳む
│ ┌ > session new --repo X …  ✗ ⧉ ┐ │
│ └ error: …                       ┘ │
│ ┌──────────────────────────────┐   │
│ │ harness-cli session new \    │   │ textarea(K2)。3 行以上
│ │   --repo X --prompt "…"      │   │ 先頭の harness-cli は省いて実行(K1)
│ └──────────────────────────────┘   │
│ 2 行 → 1 件のコマンド       [Run] │ 改行の扱いを実行前に示す(K3)
└────────────────────────────────────┘
1280: §15.2 の下端のバー。入力欄は複数行に伸び、出力は上に開く
```

### 15.14 ファイル / Git / Board / 接続(外枠だけ。中身は data の棚卸しに従う)

```
390 ファイル:                         390 Board:
│ ← ファイル  task: 4eb2c352 ▾      │ │ Board  [Topics|Chains|Archives] │
│ /src/  [↑][↻][⋯]                   │ │ topic-a  12 msgs  2m            │
│ ▢ main.go     4KB  [Git]           │ │ → topic 画面: 本文、送信欄、⋯(運用)│
│ [Push][Pull][Preview][Edit][⋯]     │
390 Git: 同じ外枠で status / diff / log。390 接続: 5 節の見出しを畳んで並べる
1280: どれも中央と右の 2 列(一覧 / 内容)
```

### 15.15 dialog(kit)

```
確認:                                 入力:
┌──────────────────────────┐          ┌──────────────────────────┐
│ Cancel task 4eb2c352?    │          │ 名前 (空で消す)            │
│ [キャンセル] [✕ Cancel]   │          │ [                       ]│
└──────────────────────────┘          │ [キャンセル] [保存]        │
ボタンは折り返し、左にはみ出さない    └──────────────────────────┘
```

## 16. dialog と画面の使い分け

決定 G1(PROPOSED)。

| 形 | 使うとき | 例 |
|---|---|---|
| **画面**(URL を持ち、戻れる) | 一覧があって詳細へ降りる。または、あとで同じ場所へ戻りたい。または、form が 1 画面に収まらない | 一覧、詳細、新規作成 / 編集、管理系、記録、ファイル、Git、Board、接続、通知、コマンド |
| **overlay**(全面、閉じると元の画面) | 今の文脈の上で、見たり打鍵したりする | preview、grid、file preview / editor |
| **dialog**(kit) | 判断 1 つ、短い入力 1 つ、選択肢から 1 つ。中で一覧から詳細へ降りない | 確認、名前、background の deadline、コマンド実行の 1 行、watch の選択、Resume…、runner picker、親タスク変更、再付与 / what-if、action 実行 |

native の `confirm` / `prompt` / `alert`(45 箇所。spec `2026-12-09-webui-ui-primitives-design.md` @ `60f4d900` §1)は、すべて kit の dialog に置き換える。根拠は、見た目と閉じ方が揃わないこと(VR 不統一 3・4)。

再付与 / what-if を dialog にしたのは、例外に近い判断である。dialog として長いが、「↩ ダイアログに戻る」で入力を保ったまま開き直す流れ(`main.js:590-661`)が、dialog であることを前提にしている。390px では kit の全画面サイズで出す。

## 17. 後続: 権限の編集を「目的」から始める

この節は、第 2 版の後に足した後続の節である。方向は operator の回答(UR-10)から取った。

| 部分 | 状態 |
|---|---|
| §17.3 の preset を 4 つ置くこと(U11 の A) | DECIDED(operator, 2026-12-09) |
| 5 つ目の preset「runner を用意する」を足すこと、中身を runner の bit だけにすること | DECIDED(operator, 2026-12-21)。どの runner の bit を入れるかはこの文書が選んだ(§17.3) |
| 各 preset に入れる bit | この文書の案のまま。operator が後から直す前提で決定した |
| §17.2 の block の形(preset → 結果の caps → 畳んだ chip) | PROPOSED。operator の回答の方向に沿うが、形として決定したわけではない |

### 17.1 問題

- 権限はよく使う(UR-10)。
- 全 capability の chip を一度に並べる形がつらい(UR-10)。
- 現在の権限 block は `buildCapChips`(`main.js:5907-5947`)で、capability を 1 つずつ chip にして全部並べる。capability は 37 個ある。
  - 根拠: `Capability_All` = 137438953471 = 2^37 − 1(`runner/protocol/message.go:95593`)。
- 同じ block を 5 か所で使っている(`mg.#6`。§7 の 3)。

### 17.2 権限 block の形(PROPOSED)

上から順に、次の 3 段を置く。

1. **目的の preset**(複数選択)。選んだ preset の bit の和を caps にする。和は `capOr` で取る(制約 (d)。素の `|` を使わない)。
2. **結果の caps をその場で示す**。
   - preset や chip を変えるたびに、結果の caps label(`capsLabelFor`、`main.js:5893`)を出す。
   - 既存の task に対しては、何が変わるかを what-if で出す(`harness.whatIf`、`cmd/harness-webui-wasm/main.go:1410`。いまの 🔮 と同じ答え)。
   - 新しい spawn では、what-if の spawn mode で出す(`main.js:6715-6723`)。
   - 送る前に結果が見えるので、preset の中身を覚えていなくてよい。
3. **個別の chip は畳む**(「個別に選ぶ (37)」の `<details>`)。開けば今と同じ chip が並び、preset で選んだ bit は on で表示される。

scope と scope-for は preset に含めない。preset が決めるのは caps の bit だけである。scope は今の controls のまま、別の段に置く。

### 17.3 preset(DECIDED(operator, 2026-12-09)。§11 U11 の A。中身は operator が直す前提)

| preset | 入れる capability(`Capability.String()` の名前) | 名前の出典 | 意図 |
|---|---|---|---|
| 見るだけ | `exec_view`、`file_read`、`transcript_read`、`board_observe` | `runner/protocol/message.go:95607, 95621, 95625, 95657` | 何も変えずに覗く |
| 作業する(ファイル + 実行) | `file_read`、`file_write`、`exec_run`、`exec_view` | `message.go:95607, 95609, 95625, 95631` | worktree の読み書きと実行 |
| 子を管理する | `spawn`、`resume`、`cancel` | `message.go:95601, 95603, 95641` | 子 task を作る・再開する・止める |
| issue を見張る | `issue_edit` | `message.go:95671` | issue の一覧と内容を読む。下の注を参照 |
| runner を用意する | `runner_enroll`、`runner_admin` | `runner/protocol/message.bgn` の `enum Capability` | 自分の task 1 件のために runner を借りるときの runner の側: runner の鍵をその task に bind して enroll し、dial record を足す(`docs/operations.md`「runner_admin is scoped by the record's key」)。既定の scope(subtree)なら、2 つの bit は自分の task に bind した鍵にしか届かない。task を作るか再開するかは「子を管理する」と組み合わせて選ぶ(2 つの preset は bit を共有しない)。`runner_view` は入れない(rental が待つのは `runner dial ls` で、`ls` ではない)。DECIDED(operator, 2026-12-21): preset を足すことと、spawn / resume を含めず runner の bit だけにすること |

注: issue を読む範囲は、`issue_edit` か `issue_decide` のどちらかで決まる(`server/issue_handler.go:313`、`IssueReadReach(authority.IssueEditCap, authority.IssueDecideCap)`)。読むだけの bit はない。

- そのため「issue を見張る」preset は、読むために `issue_edit` を含み、結果として編集もできる。
- 狭い方として `issue_edit` を選んだ。`issue_decide` は task を起動できるため。
- この「読むと編集もできる」点は、結果の caps(17.2 の 2)に `issue_edit` として表示されるので、送る前に分かる。

### 17.4 受け入れ条件(この節の分)

1. 権限 block を開いた直後、capability の chip が 1 つも見えていないこと(「個別に選ぶ」が畳まれている)。
2. preset「作業する」を選ぶと、結果の caps label が `file_read,file_write,exec_view,exec_run` に当たる表示になること。label の並びは `capsLabelFor` が決める。
3. bit 32 以上の capability(例: `issue_edit` = 2^35)を含む preset を選んでも、結果の値が欠けないこと(制約 (d) の観測できる失敗の確認)。
