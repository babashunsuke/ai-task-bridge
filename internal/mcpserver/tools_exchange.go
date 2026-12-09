package mcpserver

import (
	"context"
	"encoding/base64"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// ================= 情報交換 =================

type AddCommentIn struct {
	TaskID string `json:"task_id" jsonschema:"タスクID"`
	Body   string `json:"body" jsonschema:"コメント本文"`
}

type CommentOut struct {
	CommentID         int64  `json:"comment_id"`
	TaskID            string `json:"task_id"`
	Author            string `json:"author"`
	Kind              string `json:"kind"`
	Body              string `json:"body"`
	Reason            string `json:"reason,omitempty"`
	RelatedWorkItemID string `json:"related_work_item_id,omitempty"`
	Answered          bool   `json:"answered"`
	CreatedAt         string `json:"created_at"`
}

func toCommentOut(c *model.Comment) CommentOut {
	return CommentOut{
		CommentID: c.ID, TaskID: c.TaskID, Author: c.Author, Kind: string(c.Kind),
		Body: c.Body, Reason: c.Reason, RelatedWorkItemID: c.RelatedWorkItemID,
		Answered: c.Answered, CreatedAt: c.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
}

func (h *handlers) addComment(ctx context.Context, _ *mcp.CallToolRequest, in AddCommentIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermComment, "add_comment")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	c, err := h.deps.Service.AddComment(ctx, in.TaskID, p.AgentID, p.AgentName, in.Body)
	if err != nil {
		return toolError(err)
	}
	return toolResult(toCommentOut(c))
}

type ListCommentsIn struct {
	TaskID string   `json:"task_id" jsonschema:"タスクID"`
	Kind   []string `json:"kind,omitempty" jsonschema:"comment/information-request/information-provided/progress/system"`
	Limit  int      `json:"limit,omitempty" jsonschema:"取得件数(既定50, 最大200)"`
	Offset int      `json:"offset,omitempty" jsonschema:"開始位置"`
}

type ListCommentsOut struct {
	Items      []CommentOut `json:"items"`
	NextOffset *int         `json:"next_offset"`
	Total      int          `json:"total"`
}

func (h *handlers) listComments(ctx context.Context, _ *mcp.CallToolRequest, in ListCommentsIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "list_comments")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	limit, offset := h.resolvePage(in.Limit, in.Offset)
	var kinds []model.CommentKind
	for _, k := range in.Kind {
		kinds = append(kinds, model.CommentKind(k))
	}
	items, total, err := h.deps.Service.ListComments(ctx, in.TaskID, kinds, false, limit, offset)
	if err != nil {
		return toolError(err)
	}
	out := ListCommentsOut{Total: total, NextOffset: nextOffset(offset, limit, total)}
	for _, c := range items {
		out.Items = append(out.Items, toCommentOut(c))
	}
	return toolResult(out)
}

type RequestInformationIn struct {
	TaskID            string   `json:"task_id" jsonschema:"タスクID"`
	LeaseID           string   `json:"lease_id,omitempty" jsonschema:"リースID(確保中の場合)"`
	NeededInformation string   `json:"needed_information" jsonschema:"必要とする情報(知りたい事実)の説明"`
	Reason            string   `json:"reason,omitempty" jsonschema:"なぜ必要か"`
	RelatedWorkItemID string   `json:"related_work_item_id,omitempty" jsonschema:"関連ワークアイテムID"`
	Questions         []string `json:"questions,omitempty" jsonschema:"具体的な質問のリスト"`
}

func (h *handlers) requestInformation(ctx context.Context, _ *mcp.CallToolRequest, in RequestInformationIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermRequestInfo, "request_information")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	c, err := h.deps.Service.RequestInformation(ctx, task.RequestInformationParams{
		TaskID: in.TaskID, LeaseID: in.LeaseID, AgentID: p.AgentID,
		NeededInformation: in.NeededInformation, Reason: in.Reason,
		RelatedWorkItemID: in.RelatedWorkItemID, Questions: in.Questions,
	})
	if err != nil {
		return toolError(err)
	}
	return toolResult(toCommentOut(c))
}

type ListInfoReqIn struct {
	TaskID         string `json:"task_id,omitempty" jsonschema:"タスクID(省略時は全タスク)"`
	UnansweredOnly bool   `json:"unanswered_only,omitempty" jsonschema:"未回答のみ(既定 true)"`
	Limit          int    `json:"limit,omitempty" jsonschema:"取得件数"`
	Offset         int    `json:"offset,omitempty" jsonschema:"開始位置"`
}

// unanswered は未回答のみモードの既定値(true)を扱います。
func (in ListInfoReqIn) unanswered() bool {
	// bool のゼロ値は false だが、仕様上の既定は true。true のみ受け付け、
	// false を明示したい場合は include_answered を使う。
	return !in.UnansweredOnly
}

func (h *handlers) listInfoRequests(ctx context.Context, _ *mcp.CallToolRequest, in ListInfoReqIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadTask, "list_information_requests")
	if err != nil {
		return toolError(err)
	}
	if in.TaskID != "" {
		if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
			return toolError(err)
		}
	}
	limit, offset := h.resolvePage(in.Limit, in.Offset)
	items, total, err := h.deps.Service.ListInformationRequests(ctx, in.TaskID, in.unanswered(), limit, offset)
	if err != nil {
		return toolError(err)
	}
	out := ListCommentsOut{Total: total, NextOffset: nextOffset(offset, limit, total)}
	for _, c := range items {
		out.Items = append(out.Items, toCommentOut(c))
	}
	return toolResult(out)
}

type ProvideInformationIn struct {
	CommentID int64  `json:"comment_id" jsonschema:"回答する情報要求のコメントID"`
	Body      string `json:"body" jsonschema:"提供する情報"`
}

func (h *handlers) provideInformation(ctx context.Context, _ *mcp.CallToolRequest, in ProvideInformationIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermProvideInfo, "provide_information")
	if err != nil {
		return toolError(err)
	}
	c, t, err := h.deps.Service.ProvideInformation(ctx, task.ProvideInformationParams{
		CommentID: in.CommentID, Body: in.Body, Provider: p.AgentID,
	})
	if err != nil {
		return toolError(err)
	}
	if err := auth.CheckProject(p, t.Project); err != nil {
		return toolError(err)
	}
	return toolResult(map[string]any{
		"comment": toCommentOut(c),
		"task_id": t.TaskID,
		"status":  t.Status,
	})
}

// ================= 成果物管理 =================

type UploadArtifactIn struct {
	TaskID        string `json:"task_id" jsonschema:"タスクID"`
	Filename      string `json:"filename" jsonschema:"ファイル名(パス不可)"`
	ContentBase64 string `json:"content_base64" jsonschema:"ファイル内容のBase64"`
	Category      string `json:"category,omitempty" jsonschema:"input/output/logs/attachments/screenshots/recordings (既定 output)"`
	ContentType   string `json:"content_type,omitempty" jsonschema:"MIMEタイプ"`
}

type ArtifactOut struct {
	ArtifactID   string `json:"artifact_id"`
	TaskID       string `json:"task_id"`
	Run          int    `json:"run"`
	Category     string `json:"category"`
	Filename     string `json:"filename"`
	RelativePath string `json:"relative_path"`
	SizeBytes    int64  `json:"size_bytes"`
	ContentType  string `json:"content_type"`
	SHA256       string `json:"sha256"`
	RegisteredBy string `json:"registered_by"`
	CreatedAt    string `json:"created_at"`
}

func toArtifactOut(a *model.Artifact) ArtifactOut {
	return ArtifactOut{
		ArtifactID: a.ID, TaskID: a.TaskID, Run: a.Run, Category: a.Category,
		Filename: a.Filename, RelativePath: a.RelativePath, SizeBytes: a.SizeBytes,
		ContentType: a.ContentType, SHA256: a.SHA256, RegisteredBy: a.RegisteredBy,
		CreatedAt: a.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
}

func (h *handlers) uploadArtifact(ctx context.Context, _ *mcp.CallToolRequest, in UploadArtifactIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermRegisterArtifact, "upload_artifact")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	data, err := base64.StdEncoding.DecodeString(in.ContentBase64)
	if err != nil {
		// URL-safe / 改行入りも許容する。
		data, err = base64.RawStdEncoding.DecodeString(in.ContentBase64)
		if err != nil {
			return toolError(bridgeerr.Invalid("content_base64 を Base64 として解析できません"))
		}
	}
	a, err := h.deps.Service.SaveArtifact(ctx, task.RegisterArtifactParams{
		TaskID: in.TaskID, Category: in.Category, Filename: in.Filename,
		ContentType: in.ContentType, Data: data, AgentID: p.AgentID,
	})
	if err != nil {
		return toolError(err)
	}
	return toolResult(toArtifactOut(a))
}

type RegisterArtifactIn struct {
	TaskID       string `json:"task_id" jsonschema:"タスクID"`
	RelativePath string `json:"relative_path" jsonschema:"共通ストレージ上の相対パス(例: sample-product/TASK-000001/run-001/logs/test.log)"`
	Category     string `json:"category,omitempty" jsonschema:"input/output/logs/attachments/screenshots/recordings"`
	Filename     string `json:"filename,omitempty" jsonschema:"表示用ファイル名(省略時はパスの末尾)"`
	ContentType  string `json:"content_type,omitempty" jsonschema:"MIMEタイプ"`
	SHA256       string `json:"sha256,omitempty" jsonschema:"期待するSHA-256(指定時は検証)"`
}

func (h *handlers) registerArtifact(ctx context.Context, _ *mcp.CallToolRequest, in RegisterArtifactIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermRegisterArtifact, "register_artifact")
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
		return toolError(err)
	}
	a, err := h.deps.Service.SaveArtifact(ctx, task.RegisterArtifactParams{
		TaskID: in.TaskID, Category: in.Category, Filename: in.Filename,
		ContentType: in.ContentType, RelPath: in.RelativePath,
		ExpectedSHA256: in.SHA256, AgentID: p.AgentID,
	})
	if err != nil {
		return toolError(err)
	}
	return toolResult(toArtifactOut(a))
}

type ListArtifactsIn struct {
	TaskID   string   `json:"task_id,omitempty" jsonschema:"タスクID"`
	Category []string `json:"category,omitempty" jsonschema:"カテゴリで絞り込み"`
	Run      int      `json:"run,omitempty" jsonschema:"実行回数で絞り込み"`
	Limit    int      `json:"limit,omitempty" jsonschema:"取得件数"`
	Offset   int      `json:"offset,omitempty" jsonschema:"開始位置"`
}

type ListArtifactsOut struct {
	Items      []ArtifactOut `json:"items"`
	NextOffset *int          `json:"next_offset"`
	Total      int           `json:"total"`
}

func (h *handlers) listArtifacts(ctx context.Context, _ *mcp.CallToolRequest, in ListArtifactsIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadArtifact, "list_artifacts")
	if err != nil {
		return toolError(err)
	}
	if in.TaskID != "" {
		if _, err := h.checkTaskProject(ctx, p, in.TaskID); err != nil {
			return toolError(err)
		}
	} else if p.Role != auth.RoleAdmin {
		return toolError(bridgeerr.Invalid("task_id を指定してください"))
	}
	limit, offset := h.resolvePage(in.Limit, in.Offset)
	items, total, err := h.deps.Service.ListArtifacts(ctx, in.TaskID, in.Category, in.Run, limit, offset)
	if err != nil {
		return toolError(err)
	}
	out := ListArtifactsOut{Total: total, NextOffset: nextOffset(offset, limit, total)}
	for _, a := range items {
		out.Items = append(out.Items, toArtifactOut(a))
	}
	return toolResult(out)
}

type GetArtifactIn struct {
	ArtifactID string `json:"artifact_id" jsonschema:"成果物ID"`
}

func (h *handlers) getArtifact(ctx context.Context, _ *mcp.CallToolRequest, in GetArtifactIn) (*mcp.CallToolResult, any, error) {
	p, err := h.checkPerm(ctx, auth.PermReadArtifact, "get_artifact")
	if err != nil {
		return toolError(err)
	}
	a, err := h.deps.Service.GetArtifact(ctx, in.ArtifactID)
	if err != nil {
		return toolError(err)
	}
	if _, err := h.checkTaskProject(ctx, p, a.TaskID); err != nil {
		return toolError(err)
	}
	out := map[string]any{
		"artifact": toArtifactOut(a),
		"retrieval": map[string]any{
			"method":        "http",
			"description":   "共通ストレージ上のファイルです。管理者が許可した手段(共有ストレージ/SFTP等)で取得してください。",
			"relative_path": a.RelativePath,
			"sha256":        a.SHA256,
			"size_bytes":    a.SizeBytes,
		},
	}
	return toolResult(out)
}
