package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

type handlers struct {
	deps Deps
}

// ---------- 共通出力型 ----------

type Page struct {
	NextOffset *int `json:"next_offset"`
	Total      int  `json:"total"`
}

type ErrorOut struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

func addTool[In any](srv *mcp.Server, t *mcp.Tool, fn func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, any, error)) {
	mcp.AddTool(srv, t, fn)
}

// checkPerm は権限を検証します。
func (h *handlers) checkPerm(ctx context.Context, perm auth.Permission, tool string) (*auth.Principal, error) {
	p, err := h.currentPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	if err := auth.Check(p.Role, perm, tool); err != nil {
		return nil, err
	}
	return p, nil
}

// checkTaskProject はタスクのプロジェクト権限を検証します。
func (h *handlers) checkTaskProject(ctx context.Context, p *auth.Principal, taskID string) (*model.Task, error) {
	t, err := h.deps.Service.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if err := auth.CheckProject(p, t.Project); err != nil {
		return nil, err
	}
	return t, nil
}

// ================= 作業依頼・検索 =================

type SourceIn struct {
	System       string `json:"system,omitempty" jsonschema:"元システム。例: azure-devops"`
	Organization string `json:"organization,omitempty" jsonschema:"組織名"`
	Project      string `json:"project,omitempty" jsonschema:"元システム側のプロジェクト名"`
	WorkItemID   string `json:"work_item_id,omitempty" jsonschema:"ワークアイテムID (例: 12345)"`
	WorkItemType string `json:"work_item_type,omitempty" jsonschema:"Bug, Task, User Story, Feature, Issue など"`
	Revision     string `json:"revision,omitempty" jsonschema:"ワークアイテムのリビジョン"`
	SourceURL    string `json:"source_url,omitempty" jsonschema:"元項目のURL(転送許可済みのもの)"`
}

type RelatedItemIn struct {
	ID       string   `json:"id" jsonschema:"関連ワークアイテムID"`
	Relation string   `json:"relation,omitempty" jsonschema:"関連種別。例: parent, related, blocks"`
	Title    string   `json:"title,omitempty" jsonschema:"タイトル"`
	Body     string   `json:"body,omitempty" jsonschema:"本文"`
	Comments []string `json:"comments,omitempty" jsonschema:"コメント(転送許可済みのもの)"`
}

type ConstraintsIn struct {
	AllowSourceChanges    bool     `json:"allow_source_changes,omitempty" jsonschema:"ソースコード変更を許可するか。既定 false"`
	AllowProductionAccess bool     `json:"allow_production_access,omitempty" jsonschema:"本番環境へのアクセスを許可するか。既定 false"`
	AllowNetworkTest      bool     `json:"allow_network_test,omitempty" jsonschema:"ネットワークテストを許可するか。既定 false"`
	AllowedHosts          []string `json:"allowed_hosts,omitempty" jsonschema:"テストでアクセスしてよいホスト"`
	TimeLimitMinutes      int      `json:"time_limit_minutes,omitempty" jsonschema:"作業時間の上限(分)"`
	Notes                 string   `json:"notes,omitempty" jsonschema:"その他の制約"`
}

type SubmitTaskIn struct {
	Project            string          `json:"project" jsonschema:"対象プロジェクト(設定済みキー。例: sample-product)"`
	TaskType           string          `json:"task_type" jsonschema:"作業種別。例: bug-reproduction, test-plan, code-analysis"`
	Title              string          `json:"title" jsonschema:"タイトル"`
	Description        string          `json:"description" jsonschema:"作業依頼内容"`
	Priority           string          `json:"priority,omitempty" jsonschema:"low/normal/high/urgent (既定 normal)"`
	IdempotencyKey     string          `json:"idempotency_key,omitempty" jsonschema:"重複登録防止キー。同じキーの再送は既存タスクを返します"`
	Source             *SourceIn       `json:"source,omitempty" jsonschema:"元情報の識別情報"`
	RelatedItems       []RelatedItemIn `json:"related_items,omitempty" jsonschema:"関連ワークアイテム"`
	Repository         string          `json:"repository,omitempty" jsonschema:"対象リポジトリ"`
	GitRef             string          `json:"git_ref,omitempty" jsonschema:"対象ブランチ・タグ"`
	GitCommit          string          `json:"git_commit,omitempty" jsonschema:"検証対象コミット"`
	RequestedActions   []string        `json:"requested_actions,omitempty" jsonschema:"要求する作業"`
	Constraints        *ConstraintsIn  `json:"constraints,omitempty" jsonschema:"作業上の制約"`
	AcceptanceCriteria []string        `json:"acceptance_criteria,omitempty" jsonschema:"完了条件"`
}

type SubmitTaskOut struct {
	TaskID     string   `json:"task_id"`
	Status     string   `json:"status"`
	Attempt    int      `json:"attempt"`
	GiteaOwner string   `json:"gitea_owner,omitempty"`
	GiteaRepo  string   `json:"gitea_repo,omitempty"`
	GiteaIssue *int     `json:"gitea_issue_number,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

func (h *handlers) submitTask(ctx context.Context, _ *mcp.CallToolRequest, in SubmitTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermSubmitTask, "submit_task")
	if err != nil {
		return toolError(err)
	}
	if err := auth.CheckProject(p, in.Project); err != nil {
		return toolError(err)
	}
	if !p.HasTaskType(in.TaskType) {
		return toolError(bridgeerr.New(bridgeerr.CodeTaskTypeNotAllowed, false,
			"この作業種別は依頼できません: %s", in.TaskType))
	}
	src := model.Source{}
	if in.Source != nil {
		src = model.Source{
			System: in.Source.System, Organization: in.Source.Organization,
			Project: in.Source.Project, WorkItemID: in.Source.WorkItemID,
			WorkItemType: in.Source.WorkItemType, Revision: in.Source.Revision,
			SourceURL: in.Source.SourceURL,
		}
	}
	var related []model.RelatedItem
	for _, r := range in.RelatedItems {
		related = append(related, model.RelatedItem{
			ID: r.ID, Relation: r.Relation, Title: r.Title, Body: r.Body, Comments: r.Comments,
		})
	}
	cons := model.Constraints{}
	if in.Constraints != nil {
		cons = model.Constraints{
			AllowSourceChanges:    in.Constraints.AllowSourceChanges,
			AllowProductionAccess: in.Constraints.AllowProductionAccess,
			AllowNetworkTest:      in.Constraints.AllowNetworkTest,
			AllowedHosts:          in.Constraints.AllowedHosts,
			TimeLimitMinutes:      in.Constraints.TimeLimitMinutes,
			Notes:                 in.Constraints.Notes,
		}
	}
	t, created, err := h.deps.Service.CreateTask(ctx, task.CreateTaskParams{
		Project: in.Project, TaskType: in.TaskType, Title: in.Title, Description: in.Description,
		Priority: model.Priority(in.Priority), IdempotencyKey: in.IdempotencyKey,
		Source: src, RelatedItems: related, Repository: in.Repository, GitRef: in.GitRef,
		GitCommit: in.GitCommit, RequestedActions: in.RequestedActions, Constraints: cons,
		AcceptanceCriteria: in.AcceptanceCriteria, Requester: p.AgentID,
	})
	if err != nil {
		return toolError(err)
	}
	out := SubmitTaskOut{TaskID: t.TaskID, Status: string(t.Status), Attempt: t.Attempt,
		GiteaOwner: t.GiteaOwner, GiteaRepo: t.GiteaRepo, GiteaIssue: t.GiteaIssueNumber}
	if !created {
		out.Warnings = append(out.Warnings, "同じ idempotency_key のタスクが既に存在するため、既存タスクを返しました")
	} else if t.GiteaIssueNumber == nil && t.GiteaOwner != "" {
		out.Warnings = append(out.Warnings, "Gitea Issue は非同期で作成されます(番号は get_task で確認してください)")
	}
	return toolResult(out)
}

type ListTasksIn struct {
	Status        []string `json:"status,omitempty" jsonschema:"状態で絞り込み(例: queued, running)"`
	TaskType      []string `json:"task_type,omitempty" jsonschema:"作業種別で絞り込み"`
	Project       []string `json:"project,omitempty" jsonschema:"プロジェクトで絞り込み"`
	Priority      []string `json:"priority,omitempty" jsonschema:"優先度で絞り込み"`
	AssignedAgent string   `json:"assigned_agent,omitempty" jsonschema:"担当エージェントID"`
	Limit         int      `json:"limit,omitempty" jsonschema:"取得件数(既定50, 最大200)"`
	Offset        int      `json:"offset,omitempty" jsonschema:"開始位置(既定0)"`
}

type TaskSummary struct {
	TaskID        string `json:"task_id"`
	Project       string `json:"project"`
	TaskType      string `json:"task_type"`
	Title         string `json:"title"`
	Priority      string `json:"priority"`
	Status        string `json:"status"`
	AssignedAgent string `json:"assigned_agent,omitempty"`
	Attempt       int    `json:"attempt"`
	Progress      int    `json:"progress"`
	GiteaIssue    *int   `json:"gitea_issue_number,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
	WorkItemID    string `json:"work_item_id,omitempty"`
}

func toSummary(t *model.Task) TaskSummary {
	return TaskSummary{
		TaskID: t.TaskID, Project: t.Project, TaskType: t.TaskType, Title: t.Title,
		Priority: string(t.Priority), Status: string(t.Status), AssignedAgent: t.AssignedAgent,
		Attempt: t.Attempt, Progress: t.Progress, GiteaIssue: t.GiteaIssueNumber,
		CreatedAt:  t.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		UpdatedAt:  t.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
		WorkItemID: t.Source.WorkItemID,
	}
}

type ListTasksOut struct {
	Items      []TaskSummary `json:"items"`
	NextOffset *int          `json:"next_offset"`
	Total      int           `json:"total"`
}

func (h *handlers) listTasks(ctx context.Context, _ *mcp.CallToolRequest, in ListTasksIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "list_tasks")
	if err != nil {
		return toolError(err)
	}
	limit, offset := h.resolvePage(in.Limit, in.Offset)
	f := task.ListFilter{TaskTypes: in.TaskType, AssignedAgent: in.AssignedAgent, Limit: limit, Offset: offset}
	for _, s := range in.Status {
		if !model.Status(s).IsValid() {
			return toolError(bridgeerr.Invalid("status が不正です: %s", s))
		}
		f.Statuses = append(f.Statuses, model.Status(s))
	}
	for _, pr := range in.Priority {
		if !model.Priority(pr).IsValid() {
			return toolError(bridgeerr.Invalid("priority が不正です: %s", pr))
		}
		f.Priorities = append(f.Priorities, model.Priority(pr))
	}
	projects := in.Project
	if len(projects) == 0 && len(p.SupportedProjects) > 0 && p.Role != auth.RoleAdmin {
		projects = p.SupportedProjects
	}
	f.Projects = projects
	tasks, total, err := h.deps.Service.ListTasks(ctx, f)
	if err != nil {
		return toolError(err)
	}
	out := ListTasksOut{Total: total, NextOffset: nextOffset(offset, limit, total)}
	for _, t := range tasks {
		if !p.HasProject(t.Project) {
			continue
		}
		out.Items = append(out.Items, toSummary(t))
	}
	return toolResult(out)
}

type GetTaskIn struct {
	TaskID string `json:"task_id" jsonschema:"タスクID (例: TASK-000001)"`
}

func (h *handlers) getTask(ctx context.Context, _ *mcp.CallToolRequest, in GetTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "get_task")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	d, err := h.deps.Service.GetTaskDetail(ctx, in.TaskID)
	if err != nil {
		return toolError(err)
	}
	return toolResult(d)
}

type FindTasksIn struct {
	Query        string   `json:"query,omitempty" jsonschema:"タイトル・本文・コメントの部分一致キーワード"`
	WorkItemID   string   `json:"work_item_id,omitempty" jsonschema:"元システムのワークアイテムID"`
	SourceSystem string   `json:"source_system,omitempty" jsonschema:"元システム(例: azure-devops)"`
	Project      []string `json:"project,omitempty" jsonschema:"プロジェクトで絞り込み"`
	Limit        int      `json:"limit,omitempty" jsonschema:"取得件数(既定50, 最大200)"`
	Offset       int      `json:"offset,omitempty" jsonschema:"開始位置"`
}

func (h *handlers) findTasks(ctx context.Context, _ *mcp.CallToolRequest, in FindTasksIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "find_tasks")
	if err != nil {
		return toolError(err)
	}
	if in.Query == "" && in.WorkItemID == "" && in.SourceSystem == "" {
		return toolError(bridgeerr.Invalid("query / work_item_id / source_system のいずれかを指定してください"))
	}
	limit, offset := h.resolvePage(in.Limit, in.Offset)
	projects := in.Project
	if len(projects) == 0 && len(p.SupportedProjects) > 0 && p.Role != auth.RoleAdmin {
		projects = p.SupportedProjects
	}
	tasks, total, err := h.deps.Service.FindTasks(ctx, task.SearchFilter{
		Query: in.Query, WorkItemID: in.WorkItemID, SourceSystem: in.SourceSystem,
		Projects: projects, Limit: limit, Offset: offset,
	})
	if err != nil {
		return toolError(err)
	}
	out := ListTasksOut{Total: total, NextOffset: nextOffset(offset, limit, total)}
	for _, t := range tasks {
		if !p.HasProject(t.Project) {
			continue
		}
		out.Items = append(out.Items, toSummary(t))
	}
	return toolResult(out)
}

type CancelTaskIn struct {
	TaskID string `json:"task_id" jsonschema:"タスクID"`
	Reason string `json:"reason,omitempty" jsonschema:"キャンセル理由"`
}

func (h *handlers) cancelTask(ctx context.Context, _ *mcp.CallToolRequest, in CancelTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermCancelTask, "cancel_task")
	if err != nil {
		return toolError(err)
	}
	t, err := h.checkTaskProject(ctx, p, in.TaskID)
	if err != nil {
		return toolError(err)
	}
	if p.Role == auth.RoleRequester && t.Requester != p.AgentID {
		return toolError(bridgeerr.Forbidden("他の依頼元が登録したタスクはキャンセルできません"))
	}
	res, err := h.deps.Service.CancelTask(ctx, in.TaskID, p.AgentID, in.Reason)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": res.TaskID, "status": res.Status})
}

type RetryTaskIn struct {
	TaskID string `json:"task_id" jsonschema:"タスクID"`
	Reason string `json:"reason,omitempty" jsonschema:"再実行理由"`
}

func (h *handlers) retryTask(ctx context.Context, _ *mcp.CallToolRequest, in RetryTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermRetryTask, "retry_task")
	if err != nil {
		return toolError(err)
	}
	t, err := h.checkTaskProject(ctx, p, in.TaskID)
	if err != nil {
		return toolError(err)
	}
	if p.Role == auth.RoleRequester && t.Requester != p.AgentID {
		return toolError(bridgeerr.Forbidden("他の依頼元が登録したタスクは再実行できません"))
	}
	res, err := h.deps.Service.RetryTask(ctx, in.TaskID, p.AgentID, in.Reason)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": res.TaskID, "status": res.Status, "attempt": res.Attempt})
}
