# アーキテクチャ

## コンポーネント構成

公開版の主なGoコンポーネントを合成セッションの経路を中心に示します。矢印は、呼び出す側から利用する側に向いています。

```mermaid
flowchart TB
  subgraph Cli["起動CLI"]
    Capture["データ収集<br/>jquants-capture・kabu-readonly"]
    Research["合成再生・研究<br/>kabu-research"]
    Inspect["閲覧・点検<br/>kabu-dashboard・kabu-inspect"]
  end

  subgraph Components["Goのコンポーネント"]
    Adapters["取得アダプタ<br/>jquantsbulk・jquantscli・kabu"]
    Gate["入力ゲート<br/>streamsignals"]
    Paper["仮想約定・数量台帳・復元<br/>papertrade"]
    S1["S1の仮想約定と持越し<br/>s1paper"]
    S1Runtime["S1のイベント記録と復元<br/>papers1runtime"]
    Journal["分割イベント記録<br/>paperrecordingv3"]
    View["ローカル表示・品質点検<br/>dashboard・inspectquality・inspecthistory"]
    Strategy["R001の判定ルール<br/>strategy/r001"]
    Contract["共通の判定・売買方向<br/>internal/strategy"]
    Market["共通の市場データ型<br/>marketdata"]
  end

  Capture --> Adapters
  Research --> Gate
  Research --> Paper
  Research --> Strategy
  Inspect --> View
  Gate --> Contract
  Paper --> Contract
  Strategy --> Contract
  Strategy --> Market
  S1 --> Market
  S1Runtime --> S1
  S1Runtime --> Journal
  S1Runtime --> Market
```

| 境界 | 受け渡し・責務 |
| --- | --- |
| 外部データ | 取得アダプタがJ-Quantsまたはkabuステーションへ接続し、収集CLIが取得結果をローカルに保存します。 |
| ローカルの入力と結果 | 研究CLIは組み込みの合成入力や保存済みデータを使い、再生結果を保存します。閲覧・点検CLIは保存された観測結果を参照します。 |
| 停止後の復旧 | [`kabu-research paper-recovery`](../../cmd/kabu-research/paper_recovery.go) が保存済みの履歴を読み、別に保持した確定位置と照合します。[papertrade](../../internal/features/papertrade) が数量台帳の復元と仮想決済を担当します。残高の表示・追加決済・再送の条件は[復旧CLIの現行仕様](../reference/verification-commands.md#復旧時に保証する振る舞い)、別保存を選んだ理由は[意思決定ログ](decisions/20-recovery-latest-record.md)を参照してください。 |
| 分割イベント記録 | [paperrecordingv3](../../internal/paperrecordingv3)は、イベントをハッシュでつないで保存し、破損や途中終了時には再読込できた範囲を返します。 |
| S1のペーパー | `s1paper` が時刻・気配に基づく仮想約定と複数営業日の建玉・余力を扱います。`papers1runtime` が板の正規化と台帳の記録・照合を担います。[S1ペーパーの契約](../reference/s1-paper.md) |
| Pythonの研究 | [MACDバックテスト](../../research/python/macd_backtest)は、合成分足、シグナル、仮想売買の計算をPythonで再現します。 |

合成 `session-demo` では、起動CLIがR001の参入判定を入力ゲートへ、退出判定をペーパーセッションへ渡します。戦略は確定足や観測時刻から判断し、仮想約定の価格と数量、台帳と復元は `papertrade` が担当します。

## ペーパー取引の処理フロー

```mermaid
flowchart LR
  A[確定分足] --> B[時刻・品質を検査]
  B --> C[戦略判断]
  C --> E[仮想約定]
  D[気配と時計] --> E
  E --> F[数量台帳]
  F --> G[保存と復元の照合]
```

- 戦略判断は確定時刻までに得た足を使います。仮想約定では、注文意図より後の気配の時刻と表示数量を検査します。
- 入力途絶や受付不明はそれぞれ状態として残します。未解消の仮想数量が残る場合は、その数量を確認できる形で止めます。
- 数量台帳のチェックポイントはペーパー取引の復元に使います。
- 外部接続の組み立ては `cmd` が担当します。依存境界は `internal/architecture` のテストで確認します。

公開版で確認できるのは、合成シナリオに対する実装と再現性です。市場での収益や実約定は別の評価になります。
