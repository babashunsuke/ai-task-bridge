package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// ================= Work management by agents =================

type ClaimTaskIn struct {
	TaskID string `json:"task_id" jsonschema:"task ID to claim"`
}

type ClaimOut struct {
	TaskID             string            `json:"task_id"`
	LeaseID            string            `json:"lease_id"`
	LeaseExpiresAt     string            `json:"lease_expires_at"`
	HeartbeatIntervalS int               `json:"heartbeat_interval_seconds"`
	Run                int               `json:"run"`
	Status             string            `json:"status"`
	Project            string            `json:"project"`
	TaskType           string            `json:"task_type"`
	Title              string            `json:"title"`
	Description        string            `json:"description"`
	Repository         string            `json:"repository,omitempty"`
	GitRef             string            `json:"git_ref,omitempty"`
	GitCommit          string            `json:"git_commit,omitempty"`
	RequestedActions   []string          `json:"requested_actions,omitempty"`
	AcceptanceCriteria []string          `json:"acceptance_criteria,omitempty"`
	Constraints        model.Constraints `json:"constraints"`
	GiteaIssue         *int              `json:"gitea_issue_number,omitempty"`
}

func toClaimOut(r *task.ClaimResult) ClaimOut {
	return ClaimOut{
		TaskID: r.Task.TaskID, LeaseID: r.LeaseID,
		LeaseExpiresAt:     r.LeaseExpiresAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		HeartbeatIntervalS: r.HeartbeatIntervalS, Run: r.Run, Status: string(r.Task.Status),
		Project: r.Task.Project, TaskType: r.Task.TaskType, Title: r.Task.Title,
		Description: r.Task.Description, Repository: r.Task.Repository, GitRef: r.Task.GitRef,
		GitCommit: r.Task.GitCommit, RequestedActions: r.Task.RequestedActions,
		AcceptanceCriteria: r.Task.AcceptanceCriteria, Constraints: r.Task.Constraints,
		GiteaIssue: r.Task.GiteaIssueNumber,
	}
}

func (h *handlers) claimTask(ctx context.Context, _ *mcp.CallToolRequest, in ClaimTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "claim_task")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	res, err := h.deps.Service.ClaimTask(ctx, task.ClaimParams{
		TaskID: in.TaskID, AgentID: p.AgentID,
		AllowsProject: p.HasProject, AllowsType: p.HasTaskType,
	})
	if err != nil {
		return toolError(err)
	}
	return toolResult(toClaimOut(res))
}

type ClaimNextIn struct {
	Project     []string `json:"project,omitempty" jsonschema:"projects to consider (default: all you support)"`
	TaskType    []string `json:"task_type,omitempty" jsonschema:"task types to consider"`
	PriorityMin string   `json:"priority_min,omitempty" jsonschema:"minimum priority: low/normal/high/urgent"`
}

type ClaimNextOut struct {
	Task *ClaimOut `json:"task"`
	Note string    `json:"note,omitempty"`
}

func (h *handlers) claimNext(ctx context.Context, _ *mcp.CallToolRequest, in ClaimNextIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "claim_next_task")
	if err != nil {
		return toolError(err)
	}
	projects := in.Project
	if len(projects) == 0 && len(p.SupportedProjects) > 0 && p.Role != auth.RoleAdmin {
		projects = p.SupportedProjects
	}
	for _, pr := range projects {
		if err := auth.CheckProject(p, pr); err != nil {
			return toolError(err)
		}
	}
	types := in.TaskType
	if len(types) == 0 && len(p.SupportedTaskTypes) > 0 && p.Role != auth.RoleAdmin {
		types = p.SupportedTaskTypes
	}
	if in.PriorityMin != "" && !model.Priority(in.PriorityMin).IsValid() {
		return toolError(bridgeerr.Invalid("invalid priority_min: %s", in.PriorityMin))
	}
	res, err := h.deps.Service.ClaimNextTask(ctx, task.ClaimNextParams{
		AgentID: p.AgentID, Projects: projects, TaskTypes: types,
		PriorityMin: model.Priority(in.PriorityMin),
	})
	if err != nil {
		return toolError(err)
	}
	if res == nil {
		return toolResult(ClaimNextOut{Task: nil, Note: "no queued task matches the criteria"})
	}
	out := toClaimOut(res)
	return toolResult(ClaimNextOut{Task: &out})
}

type StartTaskIn struct {
	TaskID  string `json:"task_id" jsonschema:"task ID"`
	LeaseID string `json:"lease_id" jsonschema:"lease ID obtained from claim_task"`
}

func (h *handlers) startTask(ctx context.Context, _ *mcp.CallToolRequest, in StartTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "start_task")
	if err != nil {
		return toolError(err)
	}
	t, storagePath, err := h.deps.Service.StartTask(ctx, in.TaskID, in.LeaseID, p.AgentID)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{
		"task_id": t.TaskID, "status": t.Status, "attempt": t.Attempt,
		"storage_path": storagePath,
		"note": "Prepared the run directory in shared storage. " +
			"Register artifacts with upload_artifact / register_artifact.",
	})
}

type ReleaseTaskIn struct {
	TaskID  string `json:"task_id" jsonschema:"task ID"`
	LeaseID string `json:"lease_id" jsonschema:"lease ID"`
	Reason  string `json:"reason,omitempty" jsonschema:"reason for releasing"`
}

func (h *handlers) releaseTask(ctx context.Context, _ *mcp.CallToolRequest, in ReleaseTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "release_task")
	if err != nil {
		return toolError(err)
	}
	t, err := h.deps.Service.ReleaseTask(ctx, in.TaskID, in.LeaseID, p.AgentID, in.Reason)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": t.TaskID, "status": t.Status})
}

type HeartbeatIn struct {
	TaskID  string `json:"task_id" jsonschema:"task ID"`
	LeaseID string `json:"lease_id" jsonschema:"lease ID"`
}

func (h *handlers) heartbeat(ctx context.Context, _ *mcp.CallToolRequest, in HeartbeatIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "heartbeat")
	if err != nil {
		return toolError(err)
	}
	expires, err := h.deps.Service.Heartbeat(ctx, in.TaskID, in.LeaseID, p.AgentID)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{
		"task_id":                in.TaskID,
		"lease_expires_at":       expires.UTC().Format("2006-01-02T15:04:05Z07:00"),
		"next_heartbeat_seconds": 60,
	})
}

type UpdateProgressIn struct {
	TaskID  string `json:"task_id" jsonschema:"task ID"`
	LeaseID string `json:"lease_id" jsonschema:"lease ID"`
	Percent int    `json:"percent" jsonschema:"progress 0-100"`
	Note    string `json:"note,omitempty" jsonschema:"progress note"`
}

func (h *handlers) updateProgress(ctx context.Context, _ *mcp.CallToolRequest, in UpdateProgressIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "update_progress")
	if err != nil {
		return toolError(err)
	}
	t, err := h.deps.Service.UpdateProgress(ctx, in.TaskID, in.LeaseID, p.AgentID, in.Percent, in.Note, 5000)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": t.TaskID, "progress": t.Progress, "status": t.Status})
}

type BlockTaskIn struct {
	TaskID  string `json:"task_id" jsonschema:"task ID"`
	LeaseID string `json:"lease_id" jsonschema:"lease ID"`
	Reason  string `json:"reason" jsonschema:"reason the work cannot continue"`
}

func (h *handlers) blockTask(ctx context.Context, _ *mcp.CallToolRequest, in BlockTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "block_task")
	if err != nil {
		return toolError(err)
	}
	t, err := h.deps.Service.BlockTask(ctx, in.TaskID, in.LeaseID, p.AgentID, in.Reason)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": t.TaskID, "status": t.Status, "block_reason": t.BlockReason})
}

type FailTaskIn struct {
	TaskID  string `json:"task_id" jsonschema:"task ID"`
	LeaseID string `json:"lease_id" jsonschema:"lease ID"`
	Reason  string `json:"reason" jsonschema:"failure reason"`
	Retry   bool   `json:"retry,omitempty" jsonschema:"if true, return the task to the queue (queued)"`
}

func (h *handlers) failTask(ctx context.Context, _ *mcp.CallToolRequest, in FailTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermWorkTask, "fail_task")
	if err != nil {
		return toolError(err)
	}
	t, err := h.deps.Service.FailTask(ctx, in.TaskID, in.LeaseID, p.AgentID, in.Reason, in.Retry)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": t.TaskID, "status": t.Status, "fail_reason": t.FailReason})
}
