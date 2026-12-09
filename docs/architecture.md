# AI Task Bridge アーキテクチャ設計書

版: 1.0 / 対象: Phase 1〜3

## 1. 目的とスコープ

ADOã¨ã¼ã¸ã§ã³ã(Azure DevOps アクセス権を持つ Windows 側 AI)と Linux 側 AI エージェントの間で、
作業依頼・追加情報交換・成果物受け渡し・結果確認を非同期的に行う MCP サーバ。

* Azure DevOps への直接アクセス機能は持たない(プロキシではない)
* ADO の PAT / ADOã¨ã¼ã¸ã§ã³ã の認証情報は受け取らない
* ブリッジ自身は LLM を呼び出さない

通信経路: `Azure DevOps ⇔ ADOã¨ã¼ã¸ã§ã³ã ⇔ AI Task Bridge ⇔ Linux AI`

## 2. 論理構成

```
                    ┌─────────────────────────────────────────────┐
  ADOã¨ã¼ã¸ã§ã³ã (requester)  │                 AI Task Bridge               │   Linux AI (worker)
  ────────────────► │  HTTP(TLS終端: Caddy)                        │ ◄────────────────
   Bearer Token     │   └─ /mcp  Streamable HTTP (MCP SDK)          │   Bearer Token
                    │        └─ internal/mcp   ツール定義・認可         │
                    │             └─ internal/task 業務ロジック        │
                    │                  ├─ internal/database (SQLite: 正本)
                    │                  ├─ internal/artifact (ファイルDL/UL)
                    │                  ├─ internal/gitea   (テスト可能な同期キュー)
                    │                  └─ internal/storage (/srv/ai-task-exchange)
                    └─────────────────────────────────────────────┘
                                    │ REST API (非同期・再試行)
                                    ▼
                              Gitea (可視化 / Issue)
```

## 3. レイヤ構成と責務

| レイヤ | パッケージ | 責務 |
|---|---|---|
| トランスポート | `internal/mcp` | MCP ツール定義(JSON Schema)、認証情報の解決、エラー整形 |
| 業務ロジック | `internal/task` | 状態遷移検証、リース、コメント、情報要求、結果 |
| 永続化 | `internal/database` | SQLite アクセス、トランザクション、マイグレーション適用 |
| エージェント | `internal/agent` | クライアント/エージェント ID、ロール、capability 判定 |
| 認証 | `internal/auth` | Bearer Token 検証、token→role/agent 解決 |
| 成果物 | `internal/artifact` | パス検証、ハッシュ、サイズ上限、アップロード/ダウンロード |
| ストレージ | `internal/storage` | ディレクトリ配置 `{project}/{task}/run-NNN/{input,output,logs,...}` |
| Gitea 同期 | `internal/gitea` | `TicketService` インタフェース実装、アウトボックス再試行 |
| 監査 | `internal/audit` | 操作監査ログ(秘匿情報マスク) |
| スケジューラ | `internal/scheduler` | リース回収、Gitea 同期再試行などの定期処理 |

**重要**: MCP 層はハンドラを薄く保ち、すべての状態変更を `internal/task` 経由にする。
`internal/task` は MCP に依存しないため CLI からも同じロジックを呼ぶ。

## 3.1 用語: project と Gitea リポジトリの関係

`project` は **AI Task Bridge 内部の概念**であり、Gitea には存在しません。
1つのプロジェクト(製品)は **複数の Gitea リポジトリ**を持てます。

```yaml
projects:
  - key: sample-product          # ブリッジ内部の識別子(製品のまとまり)
    repositories:                # この製品がまたがるリポジトリ群
      - { owner: example-org, repo: sample-product, primary: true }
      - { owner: example-org, repo: sample-driver, task_types: [unit-test, code-analysis] }
      - { owner: example-org, repo: sample-tools,  task_types: [documentation] }
```

### Issue の登録先の決め方

1. タスクの `task_type` に一致する `repositories[].task_types` があれば、そのリポジトリ
2. 一致が無ければ `primary: true` のリポジトリ

`primary` は各プロジェクトにちょうど1つ必須です(設定検証で強制)。

### project の使われ方(すべてブリッジ内部)

* `submit_task` / `list_tasks` などの `project` 引数
* エージェントの担当範囲(認可: `supported_projects`)
* 共通ストレージのディレクトリ分離 `<storage.root>/<project>/TASK-xxxxxx/run-NNN/`
* どの Gitea リポジトリへ Issue を作るかの解決(`repositories[]`)

Gitea API へ送るのは `owner` / `repo` / `number` / `title` / `body` / `labels` / `state` のみで、
`project` の値は送られません。そのため `gitea.enabled=false` でも `project` は成立し、
将来 Gitea 以外のチケット管理サービスへ切り替えても同じ `project` 概念を使えます。

## 4. SQLite を正本とする原則

* タスク状態・リース・試行・結果・コメント・監査履歴はすべて SQLite が正本
* Gitea は「人間が見るためのビュー」。Gitea 上の Issue/ラベル変更は SQLite に反映しない
* Gitea への書き込みは `gitea_outbox` テーブル経由の非同期処理とする。
  同期失敗時は outbox に残して再試行するため、タスク情報は消失しない
* MCP レスポンスに Gitea 送信の成功可否を混ぜない(タスク登録は Gitea 失敗でも成功)

## 5. 排他制御とリース

`claim_task` / `claim_next_task` は SQLite の `BEGIN IMMEDIATE` トランザクション内で
`UPDATE tasks SET ... WHERE task_id=? AND status='queued'` の影響行数で排他を判定する
(CAS 方式)。同一タスクの同時確保は構造的に不可能。

* 確保時に `lease_id` (UUID) と `lease_expires_at` を発行
* `heartbeat` でリース延長。期限切れリースは scheduler が `queued` に戻す(attempt は保持)
* 結果提出などの更新系は `lease_id` の一致を要求 → 古いリースからの上書きを拒否
* 再実行は `task_runs` に新しい run を作るため、過去の run の結果は消えない

## 6. 認証・認可

* `Authorization: Bearer <token>` / `X-API-Key: <token>`
* トークンは SHA-256 で保存(平文保存禁止)。設定ファイルには Credentials 名のみを書く
* トークン → クライアント(role, agent_id, allowed_projects, allowed_task_types)をサーバ側で確定
* MCP の引数で `agent_id` を指定しても無視する(なりすまし防止)
* ロール: `requester` / `worker` / `observer` / `admin`
* ツール単位の権限表 `internal/auth/policy.go`、プロジェクト単位は追加でフィルタ

## 7. セキュリティ設計の要点

* 汎用シェル実行・任意パス読み書き・ADO 中継 API は実装しない
* パスは `filepath.Clean` + `EvalSymlinks` + プレフィックス一致で検証
* サイズ上限(ファイル/ストレージ容量)を設定で制御
* ログは `slog` の構造化ログ。トークン・Credentials は出力しない(マスク関数を経由)
* 本番操作・ソース変更は `constraints` として宣言するが、**強制はワーカー側実行環境**の責務
  (設計書 §14 の記載どおり、フラグのみで安全性を保証しない)

## 8. 非機能

* アーキテクチャ: amd64 のみ。CGO 不要(`modernc.org/sqlite`)
* 常駐メモリは数百 MB 以下、単一プロセスで SQLite WAL を使用
* 再起動時は DB から状態復元(メモリに正本を持たない)
