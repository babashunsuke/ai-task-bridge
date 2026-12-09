package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// ================= 作業結果管理 =================

type TestCaseIn struct {
	Name     string `json:"name" jsonschema:"テスト名"`
	Executed bool   `json:"executed" jsonschema:"実施したか。未実施は false で登録してください"`
	Result   string `json:"result,omitempty" jsonschema:"passed/failed/skipped/blocked"`
	Detail   string `json:"detail,omitempty" jsonschema:"詳細"`
}

type EnvironmentIn struct {
	OS        string `json:"os,omitempty" jsonschema:"OS とバージョン"`
	Software  string `json:"software_versions,omitempty" jsonschema:"対象ソフトウェアのバージョン"`
	GitCommit string `json:"git_commit,omitempty" jsonschema:"検証した Git コミット"`
	Host      string `json:"host,omitempty" jsonschema:"ホスト名"`
	Notes     string `json:"notes,omitempty" jsonschema:"備考"`
}

type ReproductionIn struct {
	Steps           []string `json:"steps,omitempty" jsonschema:"再現手順"`
	Expected        string   `json:"expected,omitempty" jsonschema:"期待される動作"`
	Actual          string   `json:"actual,omitempty" jsonschema:"実際の動作"`
	ReproCount      int      `json:"reproduction_count,omitempty" jsonschema:"再現回数"`
	Passed          int      `json:"passed,omitempty" jsonschema:"成功件数"`
	Failed          int      `json:"failed,omitempty" jsonschema:"失敗件数"`
	CauseCandidates []string `json:"cause_candidates,omitempty" jsonschema:"原因候補"`
	RelatedCode     []string `json:"related_source_code,omitempty" jsonschema:"関連ソースコード"`
	ProposedFix     string   `json:"proposed_fix,omitempty" jsonschema:"修正案"`
	RemainingIssues []string `json:"remaining_issues,omitempty" jsonschema:"残存課題"`
	NotExecuted     []string `json:"not_executed_tests,omitempty" jsonschema:"未実施のテスト"`
}

type FactIn struct {
	Statement string `json:"statement" jsonschema:"事実または推測の内容"`
	Verified  bool   `json:"verified,omitempty" jsonschema:"テスト等で確認済みか"`
	Evidence  string `json:"evidence,omitempty" jsonschema:"根拠(ログ名など)"`
}

type SubmitResultIn struct {
	TaskID         string          `json:"task_id" jsonschema:"タスクID"`
	LeaseID        string          `json:"lease_id" jsonschema:"リースID"`
	Summary        string          `json:"summary" jsonschema:"作業結果の概要"`
	Markdown       string          `json:"markdown,omitempty" jsonschema:"人間向け本文(Markdown)。省略時は自動生成"`
	ReproStatus    string          `json:"repro_status,omitempty" jsonschema:"reproduced/not-reproduced/inconclusive/not-tested"`
	Environment    *EnvironmentIn  `json:"environment,omitempty" jsonschema:"テスト環境"`
	TestsPerformed []TestCaseIn    `json:"tests_performed,omitempty" jsonschema:"実施したテスト一覧"`
	Reproduction   *ReproductionIn `json:"reproduction,omitempty" jsonschema:"BUG再現テストの詳細"`
	Facts          []FactIn        `json:"facts,omitempty" jsonschema:"確認された事実"`
	Assumptions    []FactIn        `json:"assumptions,omitempty" jsonschema:"推測・未確認事項"`
	Artifacts      []string        `json:"artifacts,omitempty" jsonschema:"関連する成果物ID"`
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
	// bug-reproduction では再現結果の明示を要求する(未実施を実施済み扱いしない)。
	if t.TaskType == "bug-reproduction" && in.ReproStatus == "" {
		return toolError(bridgeerr.Invalid(
			"bug-reproduction では repro_status が必須です (reproduced/not-reproduced/inconclusive/not-tested)"))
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
	TaskID string `json:"task_id" jsonschema:"タスクID"`
	Run    int    `json:"run,omitempty" jsonschema:"実行回数(省略時は最新)"`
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
	TaskID       string `json:"task_id,omitempty" jsonschema:"タスクID"`
	Project      string `json:"project,omitempty" jsonschema:"プロジェクト"`
	ReproStatus  string `json:"repro_status,omitempty" jsonschema:"再現結果で絞り込み"`
	ReviewStatus string `json:"review_status,omitempty" jsonschema:"pending/approved/revision-requested"`
	Limit        int    `json:"limit,omitempty" jsonschema:"取得件数"`
	Offset       int    `json:"offset,omitempty" jsonschema:"開始位置"`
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
	ResultID int64  `json:"result_id" jsonschema:"結果ID"`
	Decision string `json:"decision" jsonschema:"approved または revision-requested"`
	Comment  string `json:"comment,omitempty" jsonschema:"レビューコメント(revision-requested では必須)"`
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
	ResultID int64  `json:"result_id" jsonschema:"結果ID"`
	Comment  string `json:"comment" jsonschema:"修正・追加調査の内容"`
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
	ResultID int64  `json:"result_id" jsonschema:"結果ID"`
	Note     string `json:"note,omitempty" jsonschema:"反映先と内容(例: Azure DevOps #12345 にコメント登録済み)"`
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
	TaskID string `json:"task_id" jsonschema:"タスクID"`
	Note   string `json:"note,omitempty" jsonschema:"完了メモ"`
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
