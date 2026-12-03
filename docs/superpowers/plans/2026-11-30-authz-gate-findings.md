# P3 前の F1–F12 調査

調査対象: `ff5f92b6`（認可実装は `86b1e068`）。2026-11-30。
元の一覧: [authz gate spec §6.2](../specs/2026-11-29-authz-gate-design.md#62-found-and-not-changed-here)。

本調査では認可実装を変更していない。P3 に進む前に、既存の挙動と修正判断を切り分ける。
新規の `server/authz_findings_test.go` は現状の characterization test であり、
この挙動を望ましい仕様として固定する意図はない。方針を変える際は期待値も変える。

## 確認方法と限界

operator による成功だけを根拠にせず、実際の `gate.TaskIdentity` と制限された grant を使った
server handler / store のテストで確認した。F9 は既存の購読者別配信テスト、F11 は PSK gate の
実際の encode/decode と正負の binder 認証も実行する。ネットワーク越しの dummy CLI 検証は
今回追加していない。先の 340 ケースの before/after 同等性は、以下の安全性を証明するものではない。

新規ケースは各指摘の代表的な成立条件を再現するもので、全フィールド・全 sink・全 race を
網羅したものではない。F10 は有効期限後、cleanup 前の保存状態をテスト内で作り、境界の差だけを
確認している。実環境でその状態に接続してデータを取り出す経路は証明していない。

## 調査結果

| ID | 確認結果 | 影響と判断 |
|---|---|---|
| F1 | 再現。親の prompt は消えるが、親の scope に書かれた非表示の別 task ID は返る。 | 親を表示する例外が authority の詳細も開示する。操作権限の追加は確認していない。name / conditions / descendant counts も `redactParentTaskInfo` の消去対象外（コード確認）。親に残すフィールドを決める必要がある。 |
| F2 | 再現。明示 ID で見える task の接続が snapshot から欠落する。逆に `scope=none` でも creator 配下の非表示 task の接続が snapshot に出る。 | `ConnList` は独自 BFS、`conns.status` は `Principal.VisibleSet`。単なる欠落ではなく過剰開示もある。接続の principal ID / address 等が対象。scope 縮小後も snapshot の独自 subtree 判定が残る。 |
| F3 | 再現。見えない対象への同じ resume 要求で、存在し `file_read` を保存している対象は `scope_not_permitted`、存在しない対象は `resume_not_found`。 | target gate より前に保存済み caps を使って要求 scope を検査するため。存在・保存 authority に依存する拒否の差であり、resume 成功は確認していない。対象の caps が違えば同じ結果になる反例もあり、任意の対象を必ず識別できるわけではない。 |
| F4 | 再現。`spawn` だけの非 global caller の `ls` は runner 0 件だが、複数 runner の open picker は hostname / matched root / runner ID を返す。 | runner の選択機能として実装されているが、一覧の非表示とは一致しない。root は要求 repo に適合するもの。root 全件の一覧が返るわけではない。 |
| F5 | 再現。非 global caller の runner 一覧は空でも、自身の background queued task に `no_candidate` が返る。 | `waitReasonFor` は候補 0 / 全 busy / 配置可能を区別する（後二者はコード確認）。runner の存在・capacity の集約情報を出すが、待機理由を知らせる機能でもある。 |
| F6 | 再現。progress の notify watcher は notify cap と対象 visibility の剥奪後も発火する。接続 teardown 後も notify が出る。board watcher は visibility 縮小後の progress を要求元自身の chat topic に保存し、要求元が読める。 | arm 時の権限が fire 時に再評価されない。board では非表示になった対象の新しい内容が要求元へ渡る。切断後の継続は notify/board の明示された設計だが、権限剥奪後の継続とは分けて決める必要がある。idle の notify/board も同じ構造（コード確認）。 |
| F7 | 再現。見える bound task の schedule detail / history に、非表示の creator / editor / history actor ID が出る。 | schedule 自体の read reach は検査される。関連 task の attribution は個別に隠さない。binding conflict の別 schedule ID も返る（コード確認）が、同じ bound task に対する schedule は通常 read reach に入るため、これ単独で非表示 schedule の漏洩とは断定しない。 |
| F8 | 再現。action 編集の拒否計算は非表示 task の holder も数える。 | action 定義は認められた caller 全員に見せる server configuration。隠れた holder 数が拒否結果から分かる。全 holder を検査すること自体は編集による authority の変更を防ぐため必要。件数の返し方は分離できる。schedule も同じ集計（コード確認）。 |
| F9 | 既存配信テストで再確認。通常の sibling event は来ない subscriber にも `task_pruned` は来る。 | 「削除後は visibility を評価できず、表示済み row が残る」ことへの明示的な対処。非表示 task ID / kind 等の存在情報も開示する。機密性を守るには削除前の audience を保持する等、stale row を防ぐ代替が必要。 |
| F10 | 境界の差を再現。期限切れ credential は `gateFacts.LiveRecord` で拒否されても、`storeReach.CapsOf` は保存済み `board_observe` を返す。 | raw reach は key / expiry を引数に持たない。一方 `boardState` は credential の生存・key を再検査し、revoke / rekey / expiry cleanup は board state と接続を破棄する。raw reach の差だけから接続の権限迂回を断定できない。background delivery と cleanup 間の扱いは追加確認対象。 |
| F11 | operator 扱いは確認。ただし server handshake は data_plane / unspecified でも operator PSK が必要。誤った鍵は両方とも拒否される。 | ClientKind の変更だけで task ticket から operator へ昇格する挙動は確認していない。operator PSK 未設定の server は別の信頼設定。runner 側の data plane は grant ID binder を使う別経路であり、この server PSK 判定と混同しない。 |
| F12 | requester `""` の operator grant は task requester の取消と一致しない。ただし対象 task に対する revoke は同じ grant を取り消す。 | operator は task requester ではない。operator PSK に対応する個別の requester revoke はないが、対象側の revoke が効かないという指摘ではない。この事実だけから authority revocation の欠陥とは判断しない。 |

## 根拠の対応

新規テスト: [server/authz_findings_test.go](../../../server/authz_findings_test.go)

- F1: `TestAuthzFindingF1ParentScopeIsDisclosed`。実装: `task_handler.go` の `handleList` / `redactParentTaskInfo`。
- F2: 調査時は `TestAuthzFindingF2ConnectionSnapshotIgnoresExplicitIDs`（欠落と過剰表示の両方向）。修正後は `TestAuthzFindingF2ConnectionSnapshotFollowsVisibleSet` が同じ 2 方向を `handleListConns` 経由で検査する。実装: `server.go` の `ConnList` / `publishConnEvent`。
- F3: 調査時は `TestAuthzFindingF3GrantBeforeResumeGate`。修正後は `TestAuthzFindingF3ResumeGateBeforeGrant` が両対象とも `resume_not_found` であることを検査する。実装: `handleOpenInteractiveWith` の `RequireResumeTarget` → `grantFor` / `resumedCaps` の順序。
- F4: `TestAuthzFindingF4CandidateMetadata`。制限付き principal から `handleOpenInteractive` の ambiguous picker まで実行。
- F5: `TestAuthzFindingF5WaitReasonWithoutRunnerList`。実装: `background_open.go` の `waitReasonFor`。
- F6: 調査時は `TestAuthzFindingF6NotifyAfterRevocation` / `TestAuthzFindingF6BoardAfterVisibilityRevocation`。修正後 (D20) は `TestAuthzFindingF6NotifyDroppedAfterRevocation` / `TestAuthzFindingF6BoardDroppedAfterVisibilityRevocation` が剥奪後の fire が捨てられること、切断だけなら notify が出ることを検査する。実装: `await_progress_handler.go` / `await_idle_handler.go` の fire が `gate.RequireWatcherFire` を通る。
- F7: `TestAuthzFindingF7ScheduleAttributionIsUnfiltered`。実装: `scheduleDetail` / `historyEntryWire` / `scheduleBinding`。
- F8: `TestAuthzFindingF8HiddenHoldersCounted`。実装: `actionEditRefusals` と `handleActionPut` の `HoldersRefused`。
- F9: 既存の `TestTaskEvents_FilteredByListVisibility`。実装: `server.go` の `TaskPruned` 分岐。
- F10: 調査時は `TestAuthzFindingF10RawReachIgnoresCredentialExpiry`。修正後 (D21) は `TestAuthzFindingF10ReachEndsAtCredentialExpiry` が期限後・cleanup 前の credential を `storeReach.Lapsed` が lapsed と答えることを検査する。board 側は `agentboard` の `TestLapsedReaderReadsAndPublishesNothing`。実装: `taskstore_reach.go` / `gate_facts.go` / `agent_taskcontrol.go` の `boardState`、`credential_handler.go` と `server.go` の credential cleanup。
- F15 (F10 の追加検証で発見): `agentboard` の `TestWaitInProgressStopsAtRevocation`。実装: `agentboard/board.go` の `Board.Wait`。
- F11: `TestAuthzFindingF11OperatorKindsRequirePSK`、既存の `TestNonAgentClientKindsRecordOperator` / `TestAuthenticatedConnectionRoles` / `TestUnauthenticatedConnectionHasNoRoleAuthority`。実装: `psk.go` の `binderKey` / `Check`、`RecordClientIdentity`。
- F12: `TestAuthzFindingF12OperatorGrantStillRevocableByTarget`。実装: `dataplane.go` の `revokeDataPlaneForTask`。

## 判断 (operator, 2026-12-01)

spec の D14–D16 と [Amendment 2026-12-01](../specs/2026-11-29-authz-gate-design.md#amendment-2026-12-01--f2-and-f3-fixed-before-p3-f6-with-p4-d14d16) が正本。

| ID | 判断 | 内容 |
|---|---|---|
| F2 | D14: P3 前に修正 | `ConnList` の独自 subtree BFS を廃し、`handleListConns` が caller の `Principal.VisibleSet()` を渡す。`conns.status` stream と同じ集合で判定する。明示 ID の task の接続は出る、scope 縮小で見えなくなった子孫の接続は出ない、live でない principal は何も見ない。 |
| F3 | D15: P3 前に修正 | `handleOpenInteractiveWith` で `RequireResumeTarget` を `grantFor` の前に移す。resume scope 外の対象は存在の有無によらず `resume_not_found`。他の `grantFor` 呼び出し元 (`set_caps` / credential re-key / schedule / action) は既に対象の gate が先にあり、同じ問題はない (コード確認)。 |
| F6 | D16: P4 で扱う。D20 (2026-12-02): 両 sink を fire 時に再検査 | spec §7 P4 の watcher fire (board sink が `BoardReach` を取る) と一緒に計画する。notify sink も fire 時に検査する (D20)。arm 時の identity を保存し、fire 時に解決し直す。切断だけでは止めない。 |
| F10 / F15 | D21 (2026-12-03): 修正 | 追加検証で、cleanup 前の delivery は実在した: fan-out が raw reach で期限切れ credential の board state を ping し、期限前に始めた `Board.Wait` が期限後のメッセージを返す。同じ検証で、`Board.Wait` が reach を開始時にしか判定しないこと (F15) も見つかった — `--keep-conns` で `board_observe` を外しても、進行中の wait は別 topic の ping で再走査し外した topic のメッセージを返す (reach spec D11 違反)。修正: `ReachSource.Lapsed` (期限切れ・失効の credential は全 topic で読めず書けない) と、wait の再走査前の reach 再判定。spec Amendment 2026-12-03。 |

F1 / F4 / F5 / F7 / F8 / F9 / F11 / F12 は未判断のまま。以下は当初の提案順で、F2 / F3 / F6 / F10 については上の判断で置き換えた。

## 次に判断する順序

1. F2 と F6: 現在の visibility / capability に反する新しい情報の配信を再現している。先に扱う候補。
2. F3: 対象認可より前の情報依存を除く候補。拒否結果が変わるため、既存 340 ケースとの単純一致では修正を判定できない。
3. F1 / F4 / F5 / F7 / F8 / F9: 開示してよい metadata の契約を決める。F1 は P3 の親 projection と直接重なる。
4. F10: 生存確認の責務と cleanup 前の delivery を追加検証する。F11 / F12 は今回の条件では仕様の説明を補う対象。

機能上、picker / 待機理由 / 履歴 / 削除同期は有用である。セキュリティ上は、認める metadata と
取り消し後の配信を明示する必要がある。非機能上は、F2 の独自 store 全件走査、F6 の fire 時検査、
F9 の削除前 audience 保持のコストが判断点になる。どの項目も「現状を維持する」と「安全と確認した」は同義ではない。

## 実行

runner が注入した接続情報を外して実行する:

```sh
env -u HARNESS_AUTH_TICKET -u HARNESS_TASK_ID -u HARNESS_RUNNER_ID \
  -u HARNESS_SERVER_CID -u HARNESS_SERVER_PUBKEY -u HARNESS_SERVER_PUBKEY_FILE \
  -u HARNESS_WS_PATH -u HARNESS_PROXY_VIA_RUNNER \
  go test ./server -run '^TestAuthzFinding|^TestTaskEvents_FilteredByListVisibility$|^TestNonAgentClientKindsRecordOperator$|^TestAuthenticatedConnectionRoles$|^TestUnauthenticatedConnectionHasNoRoleAuthority$' -count=1 -v
```

追加ケースは通常の `go test ./server` にも含まれる。

確認結果: 新規 12 件と上記関連テストは `go test -race` で PASS
（server package 1.879s）。`go vet ./server` と `git diff --check` も PASS。
F3 の最終ケースは wire encode → `TaskHandler.Handle` の central gate → resume handler を通している。
