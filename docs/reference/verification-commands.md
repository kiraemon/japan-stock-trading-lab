# 検証コマンドリファレンス

| コマンド | 検証対象・入力 | 主な結果 |
| --- | --- | --- |
| `python -B scripts/verify.py` | Goのテスト・静的検査、合成セッションと数量台帳のデモ、Pythonのテスト。 | 最初の失敗を表示して異常終了。全項目に成功すると正常終了。 |
| `go run ./cmd/kabu-research session-demo` | 組み込みの合成時系列8ケース。`-direction` は `long` または `short`、`-variant` は `A` または `B`。 | 各ケースの `passed`、完了状態、停止理由、未解消の仮想数量。ケース別結果と実行記録は `data/research/` に保存。 |
| `go run ./cmd/kabu-research paper-demo` | 組み込みの仮想注文・約定イベント。 | 数量台帳の状態、検証結果、チェックポイントの照合結果。デモ結果と実行記録は `data/research/` に保存。 |
| `go run ./cmd/kabu-research paper-recovery` | 停止した合成セッションの復元と、観測残高との照合。 | 照合状態、残数量、仮想決済の結果。実行例は[停止後照合](#合成ペーパー取引の停止後照合)を参照。 |
| `go test ./...` | Goのテスト。アーキテクチャの依存境界の検査を含む。 | パッケージごとのテスト結果。元の研究計画に依存するケースは対象ファイルがある場合に実行。 |
| `go vet ./...` | Goパッケージの静的検査。 | 診断があれば対象箇所と内容を表示。 |
| `python -B -m unittest discover -s research/python -t research/python -v` | メモリ上の合成分足を使ったMACD計算、分足集約、費用、約定順序のテスト。 | テスト単位の結果と合否。 |

セッションデモの `passed` は期待した状態との一致、`clean_finish` はシミュレーションが正常終了したかを示します。各行末の `open_quantity` は、最終状態の数量台帳に残っている未解消の仮想数量です。ペーパー台帳の `checkpoint_verified` は、保存したチェックポイントを照合できたかを示します。

## 合成ペーパー取引の停止後照合

`paper-recovery` は、仮銘柄100株の決済で40株だけ約定し、残りの決済状態が不明になったケースを扱います。PC内の合成データだけで動き、各コマンドを別のプロセスで実行できます。

### 復旧時に保証する振る舞い

| 条件 | 動作 |
| --- | --- |
| 履歴と別保存した確定位置で、セッションID・操作番号・ハッシュが一致する | `evidence_verified=true`。現在残高は台帳の照合状態に従って表示する。 |
| 確定位置が一致した状態で、同じ操作ID・同じ内容を再送する | 保存済みの操作結果を `receipt_reused=true` で返す。新しい約定や操作記録は追加しない。同じIDで内容が違う要求は拒否する。 |
| 確定位置が一致し、観測残高との照合が済んでいる | 未完了の注文がなければ、0株を超え残高以内の数量を明示した仮想決済を受け付ける。新規エントリーの停止は維持する。 |
| 照合待ちで、観測残高が欠けるか注文結果から算出した残高と違う | 残高の照合待ちを維持し、決済を拒否する。残高0株は観測値として明示する。 |
| 末尾の操作記録が欠ける、または確定位置を照合できない | 履歴を読める場合、`inspect` は `open_quantity=unknown` と、読めた範囲の `prefix_quantity` を表示する。`apply` は新しい操作を保存せず終了コード1で停止する。 |
| 操作の保存後に確定位置の保存が失敗する | 次の起動で不一致を検出し、残高確定と追加操作を保留する。両方の保存後に表示だけ失敗した場合は、同じ操作を再送すると保存済み結果を返す。 |

`evidence_verified` は履歴と確定位置の照合結果、`position_known` は現在残高の確定状態です。履歴と確定位置がともに同じ過去時点に戻った場合、その巻き戻りは検出できません。[仕様の合意 #15](https://github.com/kiraemon/japan-stock-trading-lab/issues/15) · [最新の確定位置 #20](https://github.com/kiraemon/japan-stock-trading-lab/issues/20) · [保存後の再送テスト #22](https://github.com/kiraemon/japan-stock-trading-lab/pull/22)

### 実行例

```sh
go run ./cmd/kabu-research paper-recovery -dir data/research/recovery-demo prepare
go run ./cmd/kabu-research paper-recovery -dir data/research/recovery-demo inspect
```

`prepare` は新規フォルダを作り、停止時点を `checkpoint.json` に保存します。確定した操作番号とハッシュは、既定で隣の `recovery-demo.evidence` に別に保存します。保存先を変更する場合は、各コマンドで同じ `-evidence-dir <folder>` を指定してください。準備には新規フォルダ2つが必要です。

直後の `inspect` は `evidence_verified=true` と、照合待ちであることを示す `open_quantity=60 position_known=false reconciliation_required=true` を表示します。復元した約定IDは `processed_fills` に表示します。

累計70株の決済が約定し、残りは取消済み、観測残高は30株という合成照合結果を、例えば `data/research/confirmation.json` に保存します。金額の整数表現は1円が10,000です。

```json
{"id":"confirm-30","kind":"reconcile","order_id":"exit","cumulative_filled":70,"average_price_scaled":990000,"resolved_state":"canceled","observed_position_quantity":30}
```

```sh
go run ./cmd/kabu-research paper-recovery -dir data/research/recovery-demo -request data/research/confirmation.json apply
```

残高0株を照合するときは、`cumulative_filled` を100、`resolved_state` を `filled` にし、観測値を `"observed_position_quantity":0` と明示します。

残高30株を確定した後は、新しい要求ファイルに `{"id":"close-remaining","kind":"close","quantity":30}` を保存し、同様に `apply` で処理できます。正常時は `virtual_fill=30` と `open_quantity=0` を表示します。新規エントリーの停止は維持されます。同じ約定の再受信は `{"id":"repeat-exit-fill","kind":"repeat_fill","fill_event_id":"quote-fill-6"}` で確認できます。

操作結果は記録フォルダの `attempt-*.json`、確定位置は別フォルダの `head-*.json` に保存します。フォルダを移したときは、別に維持した最新の確定位置を `-evidence-dir` で指定します。別保存に対応する前の旧版記録は、`inspect` で読めた範囲を参照できます。実行には、各フォルダでハードリンクを作成できるローカルファイルシステムが必要です。

[ローカルでの実行手順](../how-to/verify-locally.md)
