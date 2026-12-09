# テスト

## 実行

```bash
make test        # go test ./...
make test-race   # go test -race ./...
make vet         # go vet ./...
make check       # build + vet + test-race
make test-report # 結果を tests/results/ に保存
```

## テスト一覧(設計書 §19 との対応)

| ファイル | 検証内容 |
|---|---|
| internal/task/task_test.go | 登録・取得 / 冪等キー重複防止 / 同時確保(8並列で1成功) / 状態遷移検証 / リース期限切れ・回収 / 古いリースの更新拒否 / 再実行で過去結果保持 / 情報要求と回答 / 結果登録(未実施テスト保持) / 全ライフサイクル / プロジェクト・作業種別制限 |
| internal/storage/store_test.go | アップロード・ダウンロード / SHA-256 検証 / パストラバーサル拒否 / シンボリックリンク脱出拒否 / サイズ上限 |
| internal/auth/auth_test.go | 不正トークン拒否 / トークンはハッシュ保存 / 無効化エージェント拒否 / ロール権限 / プロジェクト権限 |
| internal/auth/secret_test.go | ログ・レスポンスに秘匿情報が出ないこと |
| internal/gitea/syncer_test.go | Issue 作成 / コメント追加 / 重複防止 / 同期失敗→復旧 / 上限到達で failed → 再同期 / ラベル |
| internal/database/db_test.go | マイグレーション / バックアップ・復元 / 再起動後の状態復元 |
| internal/mcpserver/server_test.go | 認証なし拒否 / ツール一覧・説明・スキーマ / §21 フルシナリオ / 権限外拒否 / エラー応答構造 / agent_id なりすまし不可 / パストラバーサル拒否 / ページネーション |

## 未実施

- 実際の Gitea サーバに対する結合テスト(環境にトークンが無く未実施。モックでは検証済み)
- 負荷・性能試験
