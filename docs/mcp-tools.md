# MCP ツール仕様書

エンドポイント: `POST /mcp`(Streamable HTTP。`Accept: application/json, text/event-stream`)
認証: `Authorization: Bearer <token>` または `X-API-Key: <token>`

## 共通仕様

### エラー応答
すべてのツールは失敗時に次の構造化 JSON を返す(`isError: true`)。

```json
{
  "error": {
    "code": "INVALID_STATE_TRANSITION",
    "message": "queued から completed へは遷移できません",
    "retryable": false,
    "details": { "task_id": "TASK-000012", "from": "queued", "to": "completed" }
  }
}
```

| code | 意味 | retryable |
|---|---|---|
| INVALID_ARGUMENT | 入力不正 | false |
| UNAUTHENTICATED | 認証情報なし/不正 | false |
| FORBIDDEN | 権限外 | false |
| NOT_FOUND | 対象なし | false |
| CONFLICT | 二重登録・排他競合 | 条件付き true |
| INVALID_STATE_TRANSITION | 不正な状態遷移 | false |
| LEASE_EXPIRED / LEASE_MISMATCH | リース切れ・古いリース | true(再claim) |
| PROJECT_NOT_ALLOWED | プロジェクト権限外 | false |
| FILE_TOO_LARGE / PATH_REJECTED / STORAGE_QUOTA_EXCEEDED | ファイル関連 | false |
| INTERNAL | その他 | true |

### 引数検証エラーとの違い
引数がスキーマに合わない場合(SDK の入力検証で落ちる場合)は、上記の構造化エラーではなく
**プレーンテキスト**が返る(`isError: true`、`structuredContent` なし)。

例: `validating "arguments": unknown/unexpected property ...`

クライアントは次の両方をハンドリングする必要がある。

1. `isError: true` かつ `structuredContent.error` あり → ドメインエラー
2. `isError: true` かつ `structuredContent` なし → 入力検証エラー(メッセージ文字列)

### ページネーション
一覧系は `limit`(既定 50, 最大 200)と `offset`(既定 0)、または `cursor` を受け付け、
`{ "items": [...], "next_offset": 50 | null, "total": 123 }` を返す。

### クライアント識別
`agent_id` はサーバ側でトークンから確定する。ツール引数で `agent_id` を指定することはできない。

## 1. 作業依頼・検索

### 有効な task_type
`submit_task` / `claim_next_task` などで使える `task_type` は次の 13 種類のみ
(それ以外は `TASK_TYPE_NOT_ALLOWED`)。既定: `bug-reproduction`, `test-plan`,
`regression-test`, `integration-test`, `unit-test`, `code-analysis`, `code-review`,
`root-cause-analysis`, `security-test`, `performance-test`, `documentation`,
`technical-research`, `custom`。

### submit_task
新規作業依頼の登録。`requester` 以上。

> 引数名は `description`(本文)。`body` は受け付けない(未知プロパティは検証エラー)。

| 引数 | 型 | 必須 | 説明 |
|---|---|---|---|
| project | string | ✔ | 設定に登録済みのプロジェクトキー |
| task_type | string | ✔ | 例 `bug-reproduction` |
| title | string | ✔ | タイトル |
| description | string | ✔ | 依頼内容 |
| priority | string | | `low/normal/high/urgent`(既定 normal) |
| idempotency_key | string | | 重複登録防止キー |
| source | object | | `{system, organization, project, work_item_id, work_item_type, revision, source_url}` |
| related_items | array | | `[{id, relation, title, body, comments[]}]` |
| repository | string | | 対象リポジトリ |
| git_ref / git_commit | string | | |
| requested_actions | string[] | | |
| constraints | object | | `{allow_source_changes, allow_production_access, ...}` |
| acceptance_criteria | string[] | | |

戻り値: `{task_id, status, gitea_issue: {owner, repo, number|null}}`

### list_tasks
`status[], task_type[], project[], assigned_agent, priority[], limit, offset` で絞り込み。`observer` 以上。

### get_task
`task_id`。詳細(コメント件数・成果物件数・最新結果概要を含む)。

### find_tasks
`query`(タイトル・本文・コメントの部分一致)、`work_item_id`、`source_system`、`project`、`limit`、`offset`。

### cancel_task
`task_id`, `reason`。`requester` または `admin`。完了後のタスクは不可。

### retry_task
`task_id`, `reason`。`requester` または `admin`。`attempt` を増やし `queued` に戻す。

## 2. AI による作業管理(worker)

### claim_task
`task_id`。成功時 `{lease_id, lease_expires_at, heartbeat_interval_seconds, run, task}`。

### claim_next_task
`project[]`, `task_type[]`, `priority_min` で条件指定。`project` は**配列**で渡す
(`{"project": ["sample-product"]}`)。文字列はスキーマエラーになる。
確保できるタスクがなければ `{task: null}`。

> 条件を省略するのではなく、自分が担当する project / task_type を明示することを推奨。
> 認可上の制限も、この条件に含まれていないとタスクを取得できない。

### start_task
`task_id`, `lease_id`。claimed → running。`run` ディレクトリを作成し `task_runs` に記録。

### release_task
`task_id`, `lease_id`, `reason`。queued に戻す(attempt は据え置き)。

### heartbeat
`task_id`, `lease_id`。`lease_expires_at` を延長し `{lease_expires_at}` を返す。

### update_progress
`task_id`, `lease_id`, `percent`, `note`。Gitea にコメント同期(issue 28)。

### block_task
`task_id`, `lease_id`, `reason`。→ blocked。

### fail_task
`task_id`, `lease_id`, `reason`, `retry`(既定 false)。retry=true なら queued に戻す。

## 3. 情報交換

### add_comment
`task_id`, `body`, `kind`(comment のみ)。

### list_comments
`task_id`, `kind[]`, `limit`, `offset`。

### request_information
`task_id`, `lease_id`(任意), `needed_information`, `reason`, `related_work_item_id`(任意)、`questions[]`。
タスクを `waiting-information` へ遷移させる。汎用の中継要求は受け付けない(`needed_information` は
「知りたい事実」の記述であり、コマンド実行や API 呼び出しの指示ではない)。

### list_information_requests
`task_id`(任意), `unanswered_only`(既定 true), `limit`, `offset`。

### provide_information
`comment_id`, `body`。情報要求に回答し、タスクを `claimed` に戻して作業再開を可能にする。

## 4. 成果物

### upload_artifact
`task_id`, `filename`, `content_base64`, `category`(input/output/logs/attachments/screenshots/recordings), `content_type`。
小容量ファイルのみ(設定 `max_upload_bytes`)。戻り値に SHA-256 と保存先。

### register_artifact
共通ストレージ上に既にあるファイルを登録。`task_id`, `relative_path`, `category`, `filename`(任意), `sha256`(任意・検証用)。
`relative_path` は共通ストレージルート配下に限定。

### list_artifacts
`task_id`, `category[]`, `run`, `limit`, `offset`。

### get_artifact
`artifact_id`。メタデータと取得方法(`mcp` なら base64、`http` なら URL)。

## 5. 結果

### submit_result
| 引数 | 必須 | 説明 |
|---|---|---|
| task_id, lease_id | ✔ | |
| summary | ✔ | 概要 |
| markdown | | 人間向け本文(未指定なら自動生成) |
| repro_status | bug-reproduction なら ✔ | reproduced / not-reproduced / inconclusive / not-tested |
| details | object | テスト実施内容・環境・再現手順・期待/実際・原因候補等(JSON) |
| artifacts | string[] | 登録済み成果物 ID |

タスクは `result-ready` へ。`run` は現在の attempt を使用(過去 run は上書きしない)。

### get_result
`task_id`, `run`(任意, 既定は最新)。

### list_results
`task_id`(任意), `project`, `repro_status`, `review_status`, `limit`, `offset`。

### review_result
`result_id`, `decision`(approved / revision-requested), `comment`。approved なら `reviewing`、revision なら `running`。

### request_revision
`result_id`, `comment`。修正・追加調査の依頼(running に戻す)。

### acknowledge_result
`result_id`, `note`。元システムへの反映済み通知。`published` へ。

### complete_task
`task_id`, `note`。`completed` へ。Gitea Issue をクローズ。

## 6. 権限マトリクス

| ツール | requester | worker | observer | admin |
|---|---|---|---|---|
| submit_task | ✔ | | | ✔ |
| list_tasks / get_task / find_tasks | ✔ | ✔ | ✔ | ✔ |
| cancel_task / retry_task | ✔ | | | ✔ |
| claim_* / start / release / heartbeat / progress / block / fail | | ✔ | | ✔ |
| add_comment / list_comments | ✔ | ✔ | ✔(list) | ✔ |
| request_information / provide_information | ✔(provide) | ✔(request) | | ✔ |
| list_information_requests | ✔ | ✔ | ✔ | ✔ |
| upload/register/list/get_artifact | ✔(register) | ✔ | ✔(list/get) | ✔ |
| submit_result / get/list_result | ✔(get/list) | ✔(submit) | ✔(get/list) | ✔ |
| review_result / request_revision | ✔ | | | ✔ |
| acknowledge_result / complete_task | ✔ | | | ✔ |
