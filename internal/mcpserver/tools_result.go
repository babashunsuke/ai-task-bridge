package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// ================= Results =================

type TestCaseIn struct {
	Name     string `json:"name" jsonschema:"test name"`
	Executed bool   `json:"executed" jsonschema:"whether it was run; record tests you did not run as false"`
	Result   string `json:"result,omitempty" jsonschema:"passed/failed/skipped/blocked"`
	Detail   string `json:"detail,omitempty" jsonschema:"details"`
}

type EnvironmentIn struct {
	OS        string `json:"os,omitempty" jsonschema:"OS and version"`
	Software  string `json:"software_versions,omitempty" jsonschema:"software versions under test"`
	GitCommit string `json:"git_commit,omitempty" jsonschema:"Git commit under test"`
	Host      string `json:"host,omitempty" jsonschema:"hostname"`
	Notes     string `json:"notes,omitempty" jsonschema:"notes"`
}

type ReproductionIn struct {
	Steps           []string `json:"steps,omitempty" jsonschema:"reproduction steps"`
	Expected        string   `json:"expected,omitempty" jsonschema:"expected behavior"`
	Actual          string   `json:"actual,omitempty" jsonschema:"actual behavior"`
	ReproCount      int      `json:"reproduction_count,omitempty" jsonschema:"number of reproduction attempts"`
	Passed          int      `json:"passed,omitempty" jsonschema:"number of successes"`
	Failed          int      `json:"failed,omitempty" jsonschema:"number of failures"`
	CauseCandidates []string `json:"cause_candidates,omitempty" jsonschema:"candidate causes"`
	RelatedCode     []string `json:"related_source_code,omitempty" jsonschema:"related source code"`
	ProposedFix     string   `json:"proposed_fix,omitempty" jsonschema:"proposed fix"`
	RemainingIssues []string `json:"remaining_issues,omitempty" jsonschema:"remaining issues"`
	NotExecuted     []string `json:"not_executed_tests,omitempty" jsonschema:"tests not executed"`
}

type FactIn struct {
	Statement string `json:"statement" jsonschema:"the fact or assumption"`
	Verified  bool   `json:"verified,omitempty" jsonschema:"verified by tests or other evidence"`
	Evidence  string `json:"evidence,omitempty" jsonschema:"evidence, e.g. log file name"`
}

type SubmitResultIn struct {
	TaskID         string          `json:"task_id" jsonschema:"task ID"`
	LeaseID        string          `json:"lease_id" jsonschema:"lease ID"`
	Summary        string          `json:"summary" jsonschema:"summary of the work result"`
	Markdown       string          `json:"markdown,omitempty" jsonschema:"human-readable body (Markdown); generated automatically if omitted"`
	ReproStatus    string          `json:"repro_status,omitempty" jsonschema:"reproduced/not-reproduced/inconclusive/not-tested"`
	Environment    *EnvironmentIn  `json:"environment,omitempty" jsonschema:"test environment"`
	TestsPerformed []TestCaseIn    `json:"tests_performed,omitempty" jsonschema:"tests performed"`
	Reproduction   *ReproductionIn `json:"reproduction,omitempty" jsonschema:"details of the bug reproduction test"`
	Facts          []FactIn        `json:"facts,omitempty" jsonschema:"verified facts"`
	Assumptions    []FactIn        `json:"assumptions,omitempty" jsonschema:"assumptions / unverified"`
	Artifacts      []string        `json:"artifacts,omitempty" jsonschema:"related artifact IDs"`
}

type ResultOut struct {
	ResultID      int64               `json:"result_id"`
	TaskID        string              `json:"task_id"`
	Run           int                 `json:"run"`
	SubmittedBy   string              `json:"submitted_by"`
	Summary       string              `json:"summary"`
	ReproStatus   string              `json:"reproduction_status"`
	ReviewStatus  string              `json:"review_status"`
	ReviewComment string              `json:"review_comment,omitempty"`
	ReviewedBy    string              `json:"reviewed_by,omitempty"`
	Markdown      string              `json:"markdown"`
	Payload       model.ResultPayload `json:"payload"`
	CreatedAt     string              `json:"created_at"`
}

func toResultOut(r *model.Result) ResultOut {
	return ResultOut{
		ResultID: r.ID, TaskID: r.TaskID, Run: r.Run, SubmittedBy: r.SubmittedBy,
		Summary: r.Summary, ReproStatus: string(r.ReproStatus),
		ReviewStatus: string(r.ReviewStatus), ReviewComment: r.ReviewComment,
		ReviewedBy: r.ReviewedBy, Markdown: r.Markdown, Payload: r.Payload,
		CreatedAt: r.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
}

func (h *handlers) submitResult(ctx context.Context, _ *mcp.CallToolRequest, in SubmitResultIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermSubmitResult, "submit_result")
	if err != nil {
		return toolError(err)
	}
	t, err := h.checkTaskProject(ctx, p, in.TaskID)
	if err != nil {
		return toolError(err)
	}
	// bug-reproduction must state the reproduction outcome (never assume tests were run).
	if t.TaskType == "bug-reproduction" && in.ReproStatus == "" {
		return toolError(bridgeerr.Invalid(
			"repro_status is required for bug-reproduction (reproduced/not-reproduced/inconclusive/not-tested)"))
	}
	payload := model.ResultPayload{Summary: in.Summary}
	if in.Environment != nil {
		payload.Environment = model.Environment{
			OS: in.Environment.OS, Software: in.Environment.Software,
			GitCommit: in.Environment.GitCommit, Host: in.Environment.Host,
			Notes: in.Environment.Notes,
		}
	}
	for _, tc := range in.TestsPerformed {
		payload.TestsPerformed = append(payload.TestsPerformed, model.TestCase{
			Name: tc.Name, Executed: tc.Executed, Result: tc.Result, Detail: tc.Detail,
		})
	}
	if in.Reproduction != nil {
		payload.Reproduction = &model.ReproductionDetail{
			Steps: in.Reproduction.Steps, Expected: in.Reproduction.Expected,
			Actual: in.Reproduction.Actual, ReproCount: in.Reproduction.ReproCount,
			Passed: in.Reproduction.Passed, Failed: in.Reproduction.Failed,
			CauseCandidates: in.Reproduction.CauseCandidates,
			RelatedCode:     in.Reproduction.RelatedCode,
			ProposedFix:     in.Reproduction.ProposedFix,
			RemainingIssues: in.Reproduction.RemainingIssues,
			NotExecuted:     in.Reproduction.NotExecuted,
		}
	}
	for _, f := range in.Facts {
		payload.Facts = append(payload.Facts, model.Fact{Statement: f.Statement, Verified: f.Verified, Evidence: f.Evidence})
	}
	for _, f := range in.Assumptions {
		payload.Assumptions = append(payload.Assumptions, model.Fact{Statement: f.Statement, Verified: false, Evidence: f.Evidence})
	}
	r, err := h.deps.Service.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: in.TaskID, LeaseID: in.LeaseID, AgentID: p.AgentID, Summary: in.Summary,
		Markdown: in.Markdown, ReproStatus: model.ReproStatus(in.ReproStatus),
		Payload: payload, Artifacts: in.Artifacts,
	})
	if err != nil {
		return toolError(err)
	}
	return toolResult(toResultOut(r))
}

type GetResultIn struct {
	TaskID string `json:"task_id" jsonschema:"task ID"`
	Run    int    `json:"run,omitempty" jsonschema:"run number (default: latest)"`
}

func (h *handlers) getResult(ctx context.Context, _ *mcp.CallToolRequest, in GetResultIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "get_result")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	r, err := h.deps.Service.GetResult(ctx, in.TaskID, in.Run)
	if err != nil {
		return toolError(err)
	}
	return toolResult(toResultOut(r))
}

type ListResultsIn struct {
	TaskID       string `json:"task_id,omitempty" jsonschema:"task ID"`
	Project      string `json:"project,omitempty" jsonschema:"project"`
	ReproStatus  string `json:"repro_status,omitempty" jsonschema:"filter by reproduction status"`
	ReviewStatus string `json:"review_status,omitempty" jsonschema:"pending/approved/revision-requested"`
	Limit        int    `json:"limit,omitempty" jsonschema:"maximum number of items"`
	Offset       int    `json:"offset,omitempty" jsonschema:"offset"`
}

type ListResultsOut struct {
	Items      []ResultOut `json:"items"`
	NextOffset *int        `json:"next_offset"`
	Total      int         `json:"total"`
}

func (h *handlers) listResults(ctx context.Context, _ *mcp.CallToolRequest, in ListResultsIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "list_results")
	if err != nil {
		return toolError(err)
	}
	if in.Project != "" {
		if err := auth.CheckProject(p, in.Project); err != nil {
			return toolError(err)
		}
	}
	limit, offset := h.resolvePage(in.Limit, in.Offset)
	items, total, err := h.deps.Service.ListResults(ctx, task.ResultFilter{
		TaskID: in.TaskID, Project: in.Project,
		ReproStatus:  model.ReproStatus(in.ReproStatus),
		ReviewStatus: model.ReviewStatus(in.ReviewStatus),
		Limit:        limit, Offset: offset,
	})
	if err != nil {
		return toolError(err)
	}
	out := ListResultsOut{Total: total, NextOffset: nextOffset(offset, limit, total)}
	for _, r := range items {
		out.Items = append(out.Items, toResultOut(r))
	}
	return toolResult(out)
}

type ReviewResultIn struct {
	ResultID int64  `json:"result_id" jsonschema:"result ID"`
	Decision string `json:"decision" jsonschema:"approved or revision-requested"`
	Comment  string `json:"comment,omitempty" jsonschema:"review comment (required for revision-requested)"`
}

func (h *handlers) reviewResult(ctx context.Context, _ *mcp.CallToolRequest, in ReviewResultIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReviewResult, "review_result")
	if err != nil {
		return toolError(err)
	}
	r, err := h.deps.Service.ReviewResult(ctx, in.ResultID, task.ReviewDecision(in.Decision), in.Comment, p.AgentID)
	if err != nil {
		return toolError(err)
	}
	return toolResult(toResultOut(r))
}

type RequestRevisionIn struct {
	ResultID int64  `json:"result_id" jsonschema:"result ID"`
	Comment  string `json:"comment" jsonschema:"what to correct or investigate further"`
}

func (h *handlers) requestRevision(ctx context.Context, _ *mcp.CallToolRequest, in RequestRevisionIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReviewResult, "request_revision")
	if err != nil {
		return toolError(err)
	}
	r, err := h.deps.Service.ReviewResult(ctx, in.ResultID, task.ReviewRevision, in.Comment, p.AgentID)
	if err != nil {
		return toolError(err)
	}
	return toolResult(toResultOut(r))
}

type AcknowledgeResultIn struct {
	ResultID int64  `json:"result_id" jsonschema:"result ID"`
	Note     string `json:"note,omitempty" jsonschema:"where and what was published, e.g. comment added to Azure DevOps #12345"`
}

func (h *handlers) acknowledgeResult(ctx context.Context, _ *mcp.CallToolRequest, in AcknowledgeResultIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermAcknowledge, "acknowledge_result")
	if err != nil {
		return toolError(err)
	}
	r, err := h.deps.Service.AcknowledgeResult(ctx, in.ResultID, in.Note, p.AgentID)
	if err != nil {
		return toolError(err)
	}
	return toolResult(toResultOut(r))
}

type CompleteTaskIn struct {
	TaskID string `json:"task_id" jsonschema:"task ID"`
	Note   string `json:"note,omitempty" jsonschema:"completion note"`
}

func (h *handlers) completeTask(ctx context.Context, _ *mcp.CallToolRequest, in CompleteTaskIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermAcknowledge, "complete_task")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	t, err := h.deps.Service.CompleteTask(ctx, in.TaskID, in.Note, p.AgentID)
	if err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{"task_id": t.TaskID, "status": t.Status,
		"completed_at": func() string {
			if t.CompletedAt == nil {
				return ""
			}
			return t.CompletedAt.Format("2006-01-02T15:04:05Z07:00")
		}()})
}
