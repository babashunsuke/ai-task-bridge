// Package gitea synchronises tasks to Gitea issues.
// The TicketService interface allows swapping in another ticket system.
package gitea

import (
	"context"
	"errors"

	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// Ticket represents an issue in a ticket system.
type Ticket struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// TicketService abstracts a ticket system.
type TicketService interface {
	// CreateIssue creates an issue, returning the existing one when the dedup key matches.
	CreateIssue(ctx context.Context, req CreateIssueRequest) (*Ticket, error)
	// AddComment adds a comment; the same dedupKey is not posted twice.
	AddComment(ctx context.Context, owner, repo string, number int, body, dedupKey string) error
	// SetLabels sets the issue labels, creating them if needed.
	SetLabels(ctx context.Context, owner, repo string, number int, labels []string) error
	// CloseIssue closes the issue.
	CloseIssue(ctx context.Context, owner, repo string, number int) error
	// Ping checks connectivity.
	Ping(ctx context.Context) error
}

// CreateIssueRequest describes an issue to create.
type CreateIssueRequest struct {
	Owner    string
	Repo     string
	Title    string
	Body     string
	Labels   []string
	DedupKey string
}

// ErrUnsupported indicates an unsupported operation.
var ErrUnsupported = errors.New("gitea: unsupported operation")

// OutboxAction is the kind of Gitea sync operation.
type OutboxAction string

const (
	ActionCreateIssue OutboxAction = "create_issue"
	ActionComment     OutboxAction = "comment"
	ActionLabels      OutboxAction = "labels"
	ActionCloseIssue  OutboxAction = "close_issue"
)

// IssueTitle renders the issue title.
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
