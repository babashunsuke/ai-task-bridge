package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerTools は全 MCP ツールを説明文付きで登録します。
func registerTools(srv *mcp.Server, h *handlers) {
	// ---- 作業依頼・検索 ----
	addTool(srv, &mcp.Tool{
		Name: "submit_task",
		Description: "新しい作業依頼を登録します(requester/admin 用)。" +
			"project は設定済みキー、task_type は bug-reproduction/test-plan/regression-test/" +
			"integration-test/unit-test/code-analysis/code-review/root-cause-analysis/" +
			"security-test/performance-test/documentation/technical-research/custom などを指定します。" +
			"同じ idempotency_key で再送すると既存タスクを返します(重複登録されません)。" +
			"Gitea Issue は非同期で作成されます。",
	}, h.submitTask)

	addTool(srv, &mcp.Tool{
		Name: "list_tasks",
		Description: "条件を指定してタスク一覧を取得します。status/task_type/project/priority/assigned_agent で絞り込み、" +
			"limit(既定50,最大200)と offset でページングします。",
	}, h.listTasks)

	addTool(srv, &mcp.Tool{
		Name: "get_task",
		Description: "タスク詳細を取得します。依頼内容・制約・完了条件・最新結果・実行履歴・" +
			"未回答の情報要求件数を含みます。",
	}, h.getTask)

	addTool(srv, &mcp.Tool{
		Name: "find_tasks",
		Description: "キーワード(タイトル・本文・コメント)または元システムのワークアイテムIDでタスクを検索します。" +
			"Azure DevOps の作業項目に対する既存依頼の確認に使います。",
	}, h.findTasks)

	addTool(srv, &mcp.Tool{
		Name:        "cancel_task",
		Description: "タスクをキャンセルします(requester/admin)。完了済み・キャンセル済みのタスクは変更できません。",
	}, h.cancelTask)

	addTool(srv, &mcp.Tool{
		Name: "retry_task",
		Description: "タスクを再実行待ち(queued)に戻します(requester/admin)。" +
			"attempt が増え、過去の実行結果は run 番号付きで保持されます。",
	}, h.retryTask)

	// ---- AI による作業管理 ----
	addTool(srv, &mcp.Tool{
		Name: "claim_task",
		Description: "タスクを排他的に確保します(worker/admin)。成功すると lease_id と有効期限が返ります。" +
			"作業中は heartbeat でリースを延長してください。他のエージェントが確保済みなら CONFLICT を返します。",
	}, h.claimTask)

	addTool(srv, &mcp.Tool{
		Name: "claim_next_task",
		Description: "条件に合う次に優先度の高い未処理タスクを確保します(worker/admin)。" +
			"確保できるタスクが無い場合は task=null を返します。",
	}, h.claimNext)

	addTool(srv, &mcp.Tool{
		Name: "start_task",
		Description: "作業を開始します(claimed→running)。共通ストレージに run ディレクトリを作成し、" +
			"そのパスを返します。lease_id が必要です。",
	}, h.startTask)

	addTool(srv, &mcp.Tool{
		Name:        "release_task",
		Description: "タスクを解放して未処理(queued)に戻します。他の AI が続きを実行できます。",
	}, h.releaseTask)

	addTool(srv, &mcp.Tool{
		Name:        "heartbeat",
		Description: "作業継続を通知し、リースを延長します。リース期限切れになるとタスクは回収されます。",
	}, h.heartbeat)

	addTool(srv, &mcp.Tool{
		Name:        "update_progress",
		Description: "進捗率(0〜100)とメモを報告します。Gitea Issue にも非同期で反映されます。",
	}, h.updateProgress)

	addTool(srv, &mcp.Tool{
		Name:        "block_task",
		Description: "作業継続不能を報告します(→blocked)。理由を必ず指定してください。",
	}, h.blockTask)

	addTool(srv, &mcp.Tool{
		Name:        "fail_task",
		Description: "作業失敗を報告します(→failed)。retry=true を指定すると再実行待ち(queued)に戻ります。",
	}, h.failTask)

	// ---- 情報交換 ----
	addTool(srv, &mcp.Tool{
		Name:        "add_comment",
		Description: "タスクにコメントを追加します。Gitea Issue にも非同期で反映されます。",
	}, h.addComment)

	addTool(srv, &mcp.Tool{
		Name:        "list_comments",
		Description: "タスクのコメント一覧を取得します(kind で絞り込み可能)。",
	}, h.listComments)

	addTool(srv, &mcp.Tool{
		Name: "request_information",
		Description: "不足情報を要求します(worker)。タスクは waiting-information になります。" +
			"needed_information には「知りたい事実」を書き、reason に理由、" +
			"questions に具体的な質問、related_work_item_id に関連IDを指定します。" +
			"コマンド実行や API 呼び出しの要求は受理されません。",
	}, h.requestInformation)

	addTool(srv, &mcp.Tool{
		Name:        "list_information_requests",
		Description: "情報要求の一覧を取得します(既定は未回答のみ)。requester はここで回答対象を確認します。",
	}, h.listInfoRequests)

	addTool(srv, &mcp.Tool{
		Name:        "provide_information",
		Description: "情報要求に回答します(requester/admin)。回答後、タスクは再び作業可能になります。",
	}, h.provideInformation)

	// ---- 成果物 ----
	addTool(srv, &mcp.Tool{
		Name: "upload_artifact",
		Description: "小容量の成果物を Base64 で登録します(上限は設定 max_upload_bytes)。" +
			"category は input/output/logs/attachments/screenshots/recordings。SHA-256 を自動計算します。" +
			"大容量ファイルは共通ストレージに置いて register_artifact を使ってください。",
	}, h.uploadArtifact)

	addTool(srv, &mcp.Tool{
		Name: "register_artifact",
		Description: "共通ストレージ上に既にあるファイルを成果物として登録します。" +
			"relative_path は共通ストレージのルート配下に限られます。sha256 を指定すると検証します。",
	}, h.registerArtifact)

	addTool(srv, &mcp.Tool{
		Name:        "list_artifacts",
		Description: "成果物一覧を取得します(task_id 必須、category/run で絞り込み)。",
	}, h.listArtifacts)

	addTool(srv, &mcp.Tool{
		Name: "get_artifact",
		Description: "成果物のメタデータと取得方法を返します(サイズ・MIME・SHA-256・相対パス)。" +
			"MCP レスポンスに大容量バイナリは含めません。",
	}, h.getArtifact)

	// ---- 結果 ----
	addTool(srv, &mcp.Tool{
		Name: "submit_result",
		Description: "作業結果を提出します(worker)。タスクは result-ready になります。" +
			"bug-reproduction では repro_status(reproduced/not-reproduced/inconclusive/not-tested)が必須です。" +
			"実施していないテストは tests_performed[].executed=false で記録してください。" +
			"Markdown を省略すると自動生成されます。",
	}, h.submitResult)

	addTool(srv, &mcp.Tool{
		Name:        "get_result",
		Description: "作業結果を取得します。run を省略すると最新の結果を返します。",
	}, h.getResult)

	addTool(srv, &mcp.Tool{
		Name:        "list_results",
		Description: "作業結果の一覧を取得します(project/repro_status/review_status で絞り込み)。",
	}, h.listResults)

	addTool(srv, &mcp.Tool{
		Name: "review_result",
		Description: "結果を確認します(requester/admin)。decision=approved で reviewing、" +
			"revision-requested で作業中に戻します(revision は comment 必須)。",
	}, h.reviewResult)

	addTool(srv, &mcp.Tool{
		Name:        "request_revision",
		Description: "修正・追加調査を依頼します(requester/admin)。タスクは running に戻ります。",
	}, h.requestRevision)

	addTool(srv, &mcp.Tool{
		Name: "acknowledge_result",
		Description: "元システム(Azure DevOps 等)への反映が完了したことを通知します(requester/admin)。" +
			"承認済みの結果のみ対象で、タスクは published になります。",
	}, h.acknowledgeResult)

	addTool(srv, &mcp.Tool{
		Name: "complete_task",
		Description: "タスクを完了します(requester/admin)。Gitea Issue はクローズされます。" +
			"元システムへの反映が不要な作業は reviewing から直接完了できます。",
	}, h.completeTask)
}
