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

// ---------- shared output types ----------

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

// checkPerm verifies the caller has the permission.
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

// checkTaskProject verifies access to the task project.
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

// ================= Task submission and lookup =================

type SourceIn struct {
	System       string `json:"system,omitempty" jsonschema:"source system, e.g. azure-devops"`
	Organization string `json:"organization,omitempty" jsonschema:"organization name"`
	Project      string `json:"project,omitempty" jsonschema:"project name in the source system"`
	WorkItemID   string `json:"work_item_id,omitempty" jsonschema:"work item ID, e.g. 12345"`
	WorkItemType string `json:"work_item_type,omitempty" jsonschema:"work item type: Bug, Task, User Story, Feature, Issue, ..."`
	Revision     string `json:"revision,omitempty" jsonschema:"work item revision"`
	SourceURL    string `json:"source_url,omitempty" jsonschema:"URL of the source item (only if allowed to be shared)"`
}

type RelatedItemIn struct {
	ID       string   `json:"id" jsonschema:"related work item ID"`
	Relation string   `json:"relation,omitempty" jsonschema:"relation kind, e.g. parent, related, blocks"`
	Title    string   `json:"title,omitempty" jsonschema:"title"`
	Body     string   `json:"body,omitempty" jsonschema:"body"`
	Comments []string `json:"comments,omitempty" jsonschema:"comments (only if allowed to be shared)"`
}

type ConstraintsIn struct {
	AllowSourceChanges    bool     `json:"allow_source_changes,omitempty" jsonschema:"allow source code changes (default false)"`
	AllowProductionAccess bool     `json:"allow_production_access,omitempty" jsonschema:"allow access to production (default false)"`
	AllowNetworkTest      bool     `json:"allow_network_test,omitempty" jsonschema:"allow network testing (default false)"`
	AllowedHosts          []string `json:"allowed_hosts,omitempty" jsonschema:"hosts that may be accessed during testing"`
	TimeLimitMinutes      int      `json:"time_limit_minutes,omitempty" jsonschema:"time limit in minutes"`
	Notes                 string   `json:"notes,omitempty" jsonschema:"other constraints"`
}

type SubmitTaskIn struct {
	Project            string          `json:"project" jsonschema:"project key as configured, e.g. sample-product"`
	TaskType           string          `json:"task_type" jsonschema:"task type, e.g. bug-reproduction, test-plan, code-analysis"`
	Title              string          `json:"title" jsonschema:"title"`
	Description        string          `json:"description" jsonschema:"what should be done"`
	Priority           string          `json:"priority,omitempty" jsonschema:"low/normal/high/urgent (default normal)"`
	IdempotencyKey     string          `json:"idempotency_key,omitempty" jsonschema:"idempotency key; resending the same key returns the existing task"`
	Source             *SourceIn       `json:"source,omitempty" jsonschema:"identifiers of the source item"`
	RelatedItems       []RelatedItemIn `json:"related_items,omitempty" jsonschema:"related work items"`
	Repository         string          `json:"repository,omitempty" jsonschema:"target repository"`
	GitRef             string          `json:"git_ref,omitempty" jsonschema:"target branch or tag"`
	GitCommit          string          `json:"git_commit,omitempty" jsonschema:"commit under test"`
	RequestedActions   []string        `json:"requested_actions,omitempty" jsonschema:"requested actions"`
	Constraints        *ConstraintsIn  `json:"constraints,omitempty" jsonschema:"constraints for the work"`
	AcceptanceCriteria []string        `json:"acceptance_criteria,omitempty" jsonschema:"acceptance criteria"`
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
			"this task type cannot be submitted: %s", in.TaskType))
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
		out.Warnings = append(out.Warnings, "a task with the same idempotency_key already exists; returned the existing task")
	} else if t.GiteaIssueNumber == nil && t.GiteaOwner != "" {
		out.Warnings = append(out.Warnings, "the Gitea issue is created asynchronously (check the number with get_task)")
	}
	return toolResult(out)
}

type ListTasksIn struct {
	Status        []string `json:"status,omitempty" jsonschema:"filter by status, e.g. queued, running"`
	TaskType      []string `json:"task_type,omitempty" jsonschema:"filter by task type"`
	Project       []string `json:"project,omitempty" jsonschema:"filter by project"`
	Priority      []string `json:"priority,omitempty" jsonschema:"filter by priority"`
	AssignedAgent string   `json:"assigned_agent,omitempty" jsonschema:"assigned agent ID"`
	Limit         int      `json:"limit,omitempty" jsonschema:"maximum number of items (default 50, max 200)"`
	Offset        int      `json:"offset,omitempty" jsonschema:"offset (default 0)"`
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
			return toolError(bridgeerr.Invalid("invalid status: %s", s))
		}
		f.Statuses = append(f.Statuses, model.Status(s))
	}
	for _, pr := range in.Priority {
		if !model.Priority(pr).IsValid() {
			return toolError(bridgeerr.Invalid("invalid priority: %s", pr))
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
	TaskID string `json:"task_id" jsonschema:"task ID, e.g. TASK-000001"`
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
	Query        string   `json:"query,omitempty" jsonschema:"substring to match in title, description, or comments"`
	WorkItemID   string   `json:"work_item_id,omitempty" jsonschema:"work item ID in the source system"`
	SourceSystem string   `json:"source_system,omitempty" jsonschema:"source system, e.g. azure-devops"`
	Project      []string `json:"project,omitempty" jsonschema:"filter by project"`
	Limit        int      `json:"limit,omitempty" jsonschema:"maximum number of items (default 50, max 200)"`
	Offset       int      `json:"offset,omitempty" jsonschema:"offset"`
}

func (h *handlers) findTasks(ctx context.Context, _ *mcp.CallToolRequest, in FindTasksIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "find_tasks")
	if err != nil {
		return toolError(err)
	}
	if in.Query == "" && in.WorkItemID == "" && in.SourceSystem == "" {
		return toolError(bridgeerr.Invalid("specify one of query, work_item_id, or source_system"))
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
	TaskID string `json:"task_id" jsonschema:"task ID"`
	Reason string `json:"reason,omitempty" jsonschema:"reason for cancelling"`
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
		return toolError(bridgeerr.Forbidden("a task submitted by another requester cannot be cancelled"))
	}
	res, err := h.deps.Service.CancelTask(ctx, in.TaskID, p.AgentID, in.Reason)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": res.TaskID, "status": res.Status})
}

type RetryTaskIn struct {
	TaskID string `json:"task_id" jsonschema:"task ID"`
	Reason string `json:"reason,omitempty" jsonschema:"reason for retrying"`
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
		return toolError(bridgeerr.Forbidden("a task submitted by another requester cannot be retried"))
	}
	res, err := h.deps.Service.RetryTask(ctx, in.TaskID, p.AgentID, in.Reason)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": res.TaskID, "status": res.Status, "attempt": res.Attempt})
}
