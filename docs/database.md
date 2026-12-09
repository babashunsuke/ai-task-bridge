# AI Task Bridge データベース設計書

DB: SQLite3(WAL モード、`foreign_keys=ON`、`busy_timeout=5000ms`)
マイグレーション: `migrations/*.sql` を番号順に適用し、`schema_migrations` で適用済みを管理。

## 1. テーブル一覧

| テーブル | 目的 |
|---|---|
| schema_migrations | 適用済みマイグレーション |
| tasks | タスク(正本) |
| task_comments | コメント・情報要求・提供の履歴 |
| task_artifacts | 成果物メタデータ |
| task_results | 作業結果(構造化 JSON + Markdown) |
| task_runs | 実行回数ごとの履歴(再実行で消さない) |
| agents | エージェント定義(認証クライアント) |
| gitea_outbox | Gitea 同期アウトボックス(再試行) |
| audit_logs | 監査ログ |

## 2. tasks

| カラム | 型 | 説明 |
|---|---|---|
| schema_version | INTEGER | データ形式バージョン(現在 1) |
| task_id | TEXT PK | `TASK-000001` 形式 |
| idempotency_key | TEXT UNIQUE NULL | 重複登録防止キー |
| project | TEXT | 対象プロジェクト |
| task_type | TEXT | 作業種別(辞書で拡張可能) |
| title / description | TEXT | タイトル / 依頼内容 |
| priority | TEXT | low/normal/high/urgent |
| status | TEXT | queued/claimed/running/... |
| requester | TEXT | 依頼元クライアントID |
| assigned_agent | TEXT NULL | 確保したエージェント |
| source_json | TEXT | source 構造体(JSON) |
| related_items_json | TEXT | 関連ワークアイテム(JSON配列) |
| repository / git_ref / git_commit | TEXT | 対象ソース |
| requested_actions_json | TEXT | 要求作業(JSON配列) |
| constraints_json | TEXT | 制約(JSON) |
| acceptance_criteria_json | TEXT | 完了条件(JSON配列) |
| attempt | INTEGER | 実行回数 |
| lease_id | TEXT NULL | 現在のリースID |
| lease_expires_at | TEXT NULL | リース期限(RFC3339) |
| progress | INTEGER | 0–100 |
| progress_note | TEXT | 進捗メモ |
| block_reason / fail_reason | TEXT | 停止・失敗理由 |
| created_at / updated_at / completed_at | TEXT | 日時 |
| gitea_owner / gitea_repo | TEXT | 実際に Issue を作成した Gitea リポジトリ(設定 `projects[].repositories` から task_type で解決して記録) |
| gitea_issue_number | INTEGER NULL | Issue 番号(UNIQUE(owner,repo,number)) |

インデックス: status, project, task_type, assigned_agent, (gitea_owner,gitea_repo,gitea_issue_number)

## 3. task_comments

| カラム | 説明 |
|---|---|
| id INTEGER PK AUTOINCREMENT | |
| task_id | FK tasks |
| author / author_name | 投稿クライアント |
| kind | comment / information-request / information-provided / progress / system |
| body | 本文 |
| related_work_item_id | 関連ワークアイテム ID(任意) |
| reason | 情報要求の理由(任意) |
| answered | 情報要求の回答済みフラグ |
| created_at | |

## 4. task_results

`UNIQUE(task_id, run)`。古いリースや過去 run を上書きしない。

| カラム | 説明 |
|---|---|
| id | PK |
| task_id | FK |
| run | 実行回数スナップショット |
| submitted_by | 提出エージェント |
| summary | 概要 |
| repro_status | reproduced / not-reproduced / inconclusive / not-tested |
| payload_json | 構造化 JSON(12章の全項目) |
| markdown | 人間向け Markdown |
| review_status | pending / approved / revision-requested |
| review_comment | レビューコメント |
| reviewed_by / reviewed_at | |
| created_at | |

## 5. task_runs

`(task_id, run)` が PK。実行開始/終了、エージェント、lease_id、結果有無、保存先パスを記録。
再実行しても過去 run の記録・成果物・結果は残る。

## 6. agents

| カラム | 説明 |
|---|---|
| agent_id PK | 例 `sample-worker-agent` |
| agent_name / hostname / role | 表示名 / ホスト / ロール |
| capabilities_json | 能力タグ |
| supported_projects_json / supported_task_types_json | 対象範囲 |
| token_sha256 UNIQUE | トークンのハッシュのみ保存 |
| enabled | 有効フラグ |
| created_at / updated_at | |

## 7. gitea_outbox

| カラム | 説明 |
|---|---|
| id PK | |
| task_id | 対象タスク |
| action | create_issue / comment / label / close_issue / update_progress |
| payload_json | 送信内容 |
| dedup_key UNIQUE | 同一操作の二重送信防止(例 `issue:TASK-000001`, `comment:42`) |
| status | pending / done / failed |
| attempts / last_error / next_attempt_at | 再試行制御(指数バックオフ) |
| created_at / updated_at | |

## 8. audit_logs

`id, at, actor, actor_role, action, task_id, project, result(ok/denied/error), detail, remote_addr`
秘匿情報は書き込まない(トークンは `redact` 済みの値のみ)。

## 9. バックアップ

`VACUUM INTO` による一貫スナップショット + ストレージの rsync。
`ai-task-bridge backup` で `{backup_dir}/ai-task-bridge-YYYYMMDDHHMMSS.db` を生成。
復元はサービス停止 → ファイル置換 → 起動。
