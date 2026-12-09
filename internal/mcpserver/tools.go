package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerTools registers every MCP tool with a description.
func registerTools(srv *mcp.Server, h *handlers) {
	// ---- Task submission and lookup ----
	addTool(srv, &mcp.Tool{
		Name: "submit_task",
		Description: "Submit a new work request (requester/admin). " +
			"project must be a configured project key; task_type is one of " +
			"bug-reproduction/test-plan/regression-test/integration-test/unit-test/" +
			"code-analysis/code-review/root-cause-analysis/security-test/" +
			"performance-test/documentation/technical-research/custom. " +
			"Resending with the same idempotency_key returns the existing task " +
			"(no duplicate is created). Gitea issues are created asynchronously.",
	}, h.submitTask)

	addTool(srv, &mcp.Tool{
		Name: "list_tasks",
		Description: "List tasks with optional filters: status, task_type, project, priority, " +
			"assigned_agent. Paginate with limit (default 50, max 200) and offset.",
	}, h.listTasks)

	addTool(srv, &mcp.Tool{
		Name: "get_task",
		Description: "Get full task details, including the request, constraints, acceptance " +
			"criteria, latest result, run history, and the number of unanswered " +
			"information requests.",
	}, h.getTask)

	addTool(srv, &mcp.Tool{
		Name: "find_tasks",
		Description: "Search tasks by keyword (title, description, comments) or by the source " +
			"system's work item ID. Use this to check whether a request already exists " +
			"for an Azure DevOps work item.",
	}, h.findTasks)

	addTool(srv, &mcp.Tool{
		Name: "cancel_task",
		Description: "Cancel a task (requester/admin). Completed or already cancelled tasks " +
			"cannot be changed.",
	}, h.cancelTask)

	addTool(srv, &mcp.Tool{
		Name: "retry_task",
		Description: "Return a task to the queue for another attempt (requester/admin). " +
			"The attempt counter increases and previous results are preserved per run.",
	}, h.retryTask)

	// ---- Work management by agents ----
	addTool(srv, &mcp.Tool{
		Name: "claim_task",
		Description: "Claim a task exclusively (worker/admin). On success a lease_id and its " +
			"expiry are returned. Extend the lease with heartbeat while working. " +
			"Returns CONFLICT if another agent already holds the task.",
	}, h.claimTask)

	addTool(srv, &mcp.Tool{
		Name: "claim_next_task",
		Description: "Claim the next highest-priority unclaimed task matching the filters " +
			"(worker/admin). Returns task=null when nothing is available.",
	}, h.claimNext)

	addTool(srv, &mcp.Tool{
		Name: "start_task",
		Description: "Start working on a claimed task (claimed -> running). Creates the run " +
			"directory in shared storage and returns its path. Requires lease_id.",
	}, h.startTask)

	addTool(srv, &mcp.Tool{
		Name:        "release_task",
		Description: "Release a task back to the queue so another agent can pick it up.",
	}, h.releaseTask)

	addTool(srv, &mcp.Tool{
		Name: "heartbeat",
		Description: "Report that work is still in progress and extend the lease. If the lease " +
			"expires, the task is reclaimed.",
	}, h.heartbeat)

	addTool(srv, &mcp.Tool{
		Name: "update_progress",
		Description: "Report progress percentage (0-100) and an optional note. " +
			"Progress is mirrored to the Gitea issue asynchronously.",
	}, h.updateProgress)

	addTool(srv, &mcp.Tool{
		Name:        "block_task",
		Description: "Report that work cannot continue (-> blocked). A reason is required.",
	}, h.blockTask)

	addTool(srv, &mcp.Tool{
		Name: "fail_task",
		Description: "Report that work failed (-> failed). Set retry=true to return the task " +
			"to the queue for another attempt.",
	}, h.failTask)

	// ---- Information exchange ----
	addTool(srv, &mcp.Tool{
		Name: "add_comment",
		Description: "Add a comment to a task. Comments are mirrored to the Gitea issue " +
			"asynchronously.",
	}, h.addComment)

	addTool(srv, &mcp.Tool{
		Name:        "list_comments",
		Description: "List comments on a task, optionally filtered by kind.",
	}, h.listComments)

	addTool(srv, &mcp.Tool{
		Name: "request_information",
		Description: "Request missing information (worker). The task moves to " +
			"waiting-information. Describe the facts you need in needed_information, " +
			"give a reason, list concrete questions, and set related_work_item_id if " +
			"relevant. Requests to run commands or call APIs are not accepted.",
	}, h.requestInformation)

	addTool(srv, &mcp.Tool{
		Name: "list_information_requests",
		Description: "List information requests (unanswered only by default). Requesters use " +
			"this to find what they need to answer.",
	}, h.listInfoRequests)

	addTool(srv, &mcp.Tool{
		Name: "provide_information",
		Description: "Answer an information request (requester/admin). After answering, the " +
			"task becomes workable again.",
	}, h.provideInformation)

	// ---- Artifacts ----
	addTool(srv, &mcp.Tool{
		Name: "upload_artifact",
		Description: "Register a small artifact as Base64 (limited by max_upload_bytes). " +
			"category is one of input/output/logs/attachments/screenshots/recordings. " +
			"The SHA-256 digest is computed automatically. For large files, place them in " +
			"shared storage and use register_artifact instead.",
	}, h.uploadArtifact)

	addTool(srv, &mcp.Tool{
		Name: "register_artifact",
		Description: "Register a file already present in shared storage as an artifact. " +
			"relative_path must stay inside the shared storage root. If sha256 is given, " +
			"it is verified.",
	}, h.registerArtifact)

	addTool(srv, &mcp.Tool{
		Name:        "list_artifacts",
		Description: "List artifacts (task_id is required; filter by category or run).",
	}, h.listArtifacts)

	addTool(srv, &mcp.Tool{
		Name: "get_artifact",
		Description: "Get artifact metadata and how to retrieve it (size, MIME type, SHA-256, " +
			"relative path). Large binaries are never embedded in MCP responses.",
	}, h.getArtifact)

	// ---- Results ----
	addTool(srv, &mcp.Tool{
		Name: "submit_result",
		Description: "Submit the work result (worker). The task moves to result-ready. " +
			"For bug-reproduction, repro_status (reproduced/not-reproduced/inconclusive/" +
			"not-tested) is required. Record tests you did not run with " +
			"tests_performed[].executed=false. If markdown is omitted it is generated " +
			"automatically.",
	}, h.submitResult)

	addTool(srv, &mcp.Tool{
		Name:        "get_result",
		Description: "Get a work result. Without run, returns the latest result.",
	}, h.getResult)

	addTool(srv, &mcp.Tool{
		Name: "list_results",
		Description: "List results, optionally filtered by project, repro_status, or " +
			"review_status.",
	}, h.listResults)

	addTool(srv, &mcp.Tool{
		Name: "review_result",
		Description: "Review a result (requester/admin). decision=approved moves the task to " +
			"reviewing; revision-requested returns it to running (comment is required).",
	}, h.reviewResult)

	addTool(srv, &mcp.Tool{
		Name: "request_revision",
		Description: "Request corrections or further investigation (requester/admin). " +
			"The task returns to running.",
	}, h.requestRevision)

	addTool(srv, &mcp.Tool{
		Name: "acknowledge_result",
		Description: "Report that the result has been published to the source system " +
			"(requester/admin). Only approved results are eligible; the task moves to " +
			"published.",
	}, h.acknowledgeResult)

	addTool(srv, &mcp.Tool{
		Name: "complete_task",
		Description: "Complete a task (requester/admin). The Gitea issue is closed. " +
			"Work that needs no publication to the source system can be completed " +
			"directly from reviewing.",
	}, h.completeTask)
}
