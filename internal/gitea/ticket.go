// Package gitea は Gitea Issue への同期を担当します。
// TicketService インタフェースにより他のチケット管理サービスへ差し替え可能です。
package gitea

import (
	"context"
	"errors"

	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// Ticket はチケット管理サービス上の Issue に対応します。
type Ticket struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// TicketService はチケット管理サービスの抽象です。
type TicketService interface {
	// CreateIssue は Issue を作成します。既に存在する場合(idempotency key 一致)は既存を返します。
	CreateIssue(ctx context.Context, req CreateIssueRequest) (*Ticket, error)
	// AddComment は Issue にコメントを追加します。dedupKey が同じものは再送されません。
	AddComment(ctx context.Context, owner, repo string, number int, body, dedupKey string) error
	// SetLabels は Issue のラベルを設定します(無ければ作成)。
	SetLabels(ctx context.Context, owner, repo string, number int, labels []string) error
	// CloseIssue は Issue をクローズします。
	CloseIssue(ctx context.Context, owner, repo string, number int) error
	// Ping は接続確認を行います。
	Ping(ctx context.Context) error
}

// CreateIssueRequest は Issue 作成内容です。
type CreateIssueRequest struct {
	Owner    string
	Repo     string
	Title    string
	Body     string
	Labels   []string
	DedupKey string
}

// ErrUnsupported は未対応操作を表します。
var ErrUnsupported = errors.New("gitea: unsupported operation")

// OutboxAction は Gitea 同期操作の種類です。
type OutboxAction string

const (
	ActionCreateIssue OutboxAction = "create_issue"
	ActionComment     OutboxAction = "comment"
	ActionLabels      OutboxAction = "labels"
	ActionCloseIssue  OutboxAction = "close_issue"
)

// IssueTitle は Issue タイトルを生成します(設計書 §10)。
func IssueTitle(t *model.Task) string {
	prefix := ""
	if t.Source.System != "" && t.Source.WorkItemID != "" {
		prefix = "[" + shortSystem(t.Source.System) + "#" + t.Source.WorkItemID + "]"
	}
	kind := "[" + upperType(t.TaskType) + "]"
	if prefix == "" {
		return kind + " " + t.Title
	}
	return prefix + kind + " " + t.Title
}

func shortSystem(system string) string {
	switch system {
	case "azure-devops", "ado":
		return "ADO"
	case "gitea":
		return "GITEA"
	default:
		return system
	}
}

func upperType(t string) string {
	out := make([]rune, 0, len(t))
	for _, r := range t {
		if r >= 'a' && r <= 'z' {
			r = r - 'a' + 'A'
		}
		out = append(out, r)
	}
	return string(out)
}
