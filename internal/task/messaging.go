package task

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// AddComment adds a comment and requests Gitea synchronisation.
func (s *Store) AddComment(ctx context.Context, taskID, author, authorName, body string) (*model.Comment, error) {
	if strings.TrimSpace(body) == "" {
		return nil, bridgeerr.Invalid("body is required")
	}
	if len(body) > s.opt.MaxCommentLen {
		return nil, bridgeerr.Invalid("body is too long (max %d characters)", s.opt.MaxCommentLen)
	}
	c := &model.Comment{
		TaskID: taskID, Author: author, AuthorName: authorName,
		Kind: model.CommentKindComment, Body: body,
	}
	err := s.withTx(ctx, func(tx *sqlTx) error {
		if _, err := s.getTaskTx(ctx, tx, taskID); err != nil {
			return err
		}
		id, err := s.addComment(ctx, tx, c)
		if err != nil {
			return err
		}
		c.ID = id
		return nil
	})
	if err != nil {
		return nil, err
	}
	if t, err := s.GetTask(ctx, taskID); err == nil {
		_ = s.opt.Notifier.EnqueueComment(ctx, t, c)
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: author, Action: "add_comment",
		TaskID: taskID, Result: "ok"})
	return c, nil
}

// RequestInformationParams is the input of request_information.
type RequestInformationParams struct {
	TaskID            string
	LeaseID           string
	AgentID           string
	NeededInformation string
	Reason            string
	RelatedWorkItemID string
	Questions         []string
}

// RequestInformation asks for missing information and moves the task to waiting-information.
func (s *Store) RequestInformation(ctx context.Context, p RequestInformationParams) (*model.Comment, error) {
	if strings.TrimSpace(p.NeededInformation) == "" {
		return nil, bridgeerr.Invalid("needed_information is required")
	}
	if len(p.NeededInformation) > s.opt.MaxCommentLen {
		return nil, bridgeerr.Invalid("needed_information is too long")
	}
	var body strings.Builder
	body.WriteString(p.NeededInformation)
	if len(p.Questions) > 0 {
		body.WriteString("\n\n### Questions\n")
		for i, q := range p.Questions {
			fmt.Fprintf(&body, "%d. %s\n", i+1, q)
		}
	}
	c := &model.Comment{
		TaskID: p.TaskID, Author: p.AgentID, Kind: model.CommentKindInfoRequest,
		Body: body.String(), Reason: p.Reason, RelatedWorkItemID: p.RelatedWorkItemID,
	}
	var newStatus model.Status
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, p.TaskID)
		if err != nil {
			return err
		}
		if t.AssignedAgent != p.AgentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", p.TaskID)
		}
		if p.LeaseID != "" {
			if be := s.requireLease(t, p.LeaseID); be != nil {
				return be
			}
		}
		if t.Status == model.StatusWaitingInformation {
			// Additional requests are allowed and do not change the state.
			c.Kind = model.CommentKindInfoRequest
		} else {
			if err := s.setStatus(ctx, tx, p.TaskID, t.Status, model.StatusWaitingInformation,
				"lease_expires_at = NULL, lease_id = NULL"); err != nil {
				return err
			}
			newStatus = model.StatusWaitingInformation
		}
		id, err := s.addComment(ctx, tx, c)
		if err != nil {
			return err
		}
		c.ID = id
		return nil
	})
	if err != nil {
		return nil, err
	}
	if t, err := s.GetTask(ctx, p.TaskID); err == nil {
		_ = s.opt.Notifier.EnqueueComment(ctx, t, c)
		_ = s.opt.Notifier.EnqueueStatus(ctx, t, "information requested")
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: p.AgentID, Action: "request_information",
		TaskID: p.TaskID, Result: "ok", Detail: string(newStatus)})
	return c, nil
}

// ProvideInformationParams is the input of provide_information.
type ProvideInformationParams struct {
	CommentID int64
	Body      string
	Provider  string
}

// ProvideInformation answers a request and returns the task to the queue.
func (s *Store) ProvideInformation(ctx context.Context, p ProvideInformationParams) (*model.Comment, *model.Task, error) {
	if strings.TrimSpace(p.Body) == "" {
		return nil, nil, bridgeerr.Invalid("body is required")
	}
	if len(p.Body) > s.opt.MaxCommentLen {
		return nil, nil, bridgeerr.Invalid("body is too long")
	}
	var reply *model.Comment
	var taskID string
	err := s.withTx(ctx, func(tx *sqlTx) error {
		orig, err := s.getCommentTx(ctx, tx, p.CommentID)
		if err != nil {
			return err
		}
		if orig.Kind != model.CommentKindInfoRequest {
			return bridgeerr.Invalid("the given comment is not an information request")
		}
		taskID = orig.TaskID
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task_comments SET answered = 1 WHERE id = ?`,
			orig.ID); err != nil {
			return err
		}
		reply = &model.Comment{
			TaskID: taskID, Author: p.Provider, Kind: model.CommentKindInfoProvided,
			Body: p.Body, RelatedWorkItemID: orig.RelatedWorkItemID,
		}
		id, err := s.addComment(ctx, tx, reply)
		if err != nil {
			return err
		}
		reply.ID = id
		// Make waiting-information tasks workable again after an answer.
		if t.Status == model.StatusWaitingInformation {
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'queued',
				lease_id = NULL, lease_expires_at = NULL, updated_at = ?
				WHERE task_id = ? AND status = 'waiting-information'`,
				fmtTime(s.now()), taskID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, nil, err
	}
	_ = s.opt.Notifier.EnqueueComment(ctx, t, reply)
	_ = s.opt.Notifier.EnqueueStatus(ctx, t, "information provided")
	s.opt.Audit.Record(ctx, AuditEvent{Actor: p.Provider, Action: "provide_information",
		TaskID: taskID, Result: "ok"})
	return reply, t, nil
}

func (s *Store) getCommentTx(ctx context.Context, tx execer, id int64) (*model.Comment, error) {
	var c model.Comment
	var kind, created string
	var answered int
	err := tx.QueryRowContext(ctx, `SELECT id, task_id, author, author_name, kind, body,
		related_work_item_id, reason, answered, created_at FROM task_comments WHERE id = ?`, id).
		Scan(&c.ID, &c.TaskID, &c.Author, &c.AuthorName, &kind, &c.Body,
			&c.RelatedWorkItemID, &c.Reason, &answered, &created)
	if err == sql.ErrNoRows {
		return nil, bridgeerr.NotFound("comment not found: %d", id)
	}
	if err != nil {
		return nil, err
	}
	c.Kind = model.CommentKind(kind)
	c.Answered = answered != 0
	if c.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	return &c, nil
}

// ListInformationRequests returns information requests.
func (s *Store) ListInformationRequests(ctx context.Context, taskID string, unanswered bool, limit, offset int) ([]*model.Comment, int, error) {
	where := " WHERE kind = 'information-request'"
	args := []any{}
	if taskID != "" {
		where += " AND task_id = ?"
		args = append(args, taskID)
	}
	if unanswered {
		where += " AND answered = 0"
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_comments`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, author, author_name, kind, body,
		related_work_item_id, reason, answered, created_at FROM task_comments`+where+
		` ORDER BY id ASC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Comment
	for rows.Next() {
		var c model.Comment
		var kind, created string
		var answered int
		if err := rows.Scan(&c.ID, &c.TaskID, &c.Author, &c.AuthorName, &kind, &c.Body,
			&c.RelatedWorkItemID, &c.Reason, &answered, &created); err != nil {
			return nil, 0, err
		}
		c.Kind = model.CommentKind(kind)
		c.Answered = answered != 0
		if c.CreatedAt, err = parseTime(created); err != nil {
			return nil, 0, err
		}
		out = append(out, &c)
	}
	return out, total, rows.Err()
}

// commentCount returns the number of comments of a task.
func (s *Store) commentCount(ctx context.Context, taskID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_comments WHERE task_id = ?`, taskID).Scan(&n)
	return n, err
}
