package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

const (
	storeTime      = time.RFC3339Nano
	maxTaskIDRetry = 50
)

// rowScanner is the common part of *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

type taskFields struct {
	model.Task
	sourceJSON       string
	relatedJSON      string
	actionsJSON      string
	constraintsJSON  string
	acceptanceJSON   string
	createdAt        string
	updatedAt        string
	completedAt      sql.NullString
	leaseExpiresAt   sql.NullString
	giteaIssueNumber sql.NullInt64
}

func scanTask(s rowScanner) (*model.Task, error) {
	var f taskFields
	var priority, status string
	var leaseID, assignedAgent sql.NullString
	err := s.Scan(
		&f.SchemaVersion, &f.TaskID, &f.IdempotencyKey, &f.Project, &f.TaskType, &f.Title,
		&f.Description, &priority, &status, &f.Requester, &assignedAgent,
		&f.sourceJSON, &f.relatedJSON, &f.Repository, &f.GitRef, &f.GitCommit,
		&f.actionsJSON, &f.constraintsJSON, &f.acceptanceJSON,
		&f.Attempt, &leaseID, &f.leaseExpiresAt, &f.Progress, &f.ProgressNote,
		&f.BlockReason, &f.FailReason, &f.GiteaOwner, &f.GiteaRepo, &f.giteaIssueNumber,
		&f.createdAt, &f.updatedAt, &f.completedAt,
	)
	if err != nil {
		return nil, err
	}
	t := &f.Task
	t.Priority = model.Priority(priority)
	t.Status = model.Status(status)
	t.AssignedAgent = assignedAgent.String
	t.LeaseID = leaseID.String
	if err := decodeJSON(f.sourceJSON, &t.Source); err != nil {
		return nil, fmt.Errorf("cannot decode source_json: %w", err)
	}
	if err := decodeJSON(f.relatedJSON, &t.RelatedItems); err != nil {
		return nil, fmt.Errorf("cannot decode related_items_json: %w", err)
	}
	if err := decodeJSON(f.actionsJSON, &t.RequestedActions); err != nil {
		return nil, fmt.Errorf("cannot decode requested_actions_json: %w", err)
	}
	if err := decodeJSON(f.constraintsJSON, &t.Constraints); err != nil {
		return nil, fmt.Errorf("cannot decode constraints_json: %w", err)
	}
	if err := decodeJSON(f.acceptanceJSON, &t.AcceptanceCriteria); err != nil {
		return nil, fmt.Errorf("cannot decode acceptance_criteria_json: %w", err)
	}
	if t.CreatedAt, err = parseTime(f.createdAt); err != nil {
		return nil, err
	}
	if t.UpdatedAt, err = parseTime(f.updatedAt); err != nil {
		return nil, err
	}
	if f.completedAt.Valid {
		ct, err := parseTime(f.completedAt.String)
		if err != nil {
			return nil, err
		}
		t.CompletedAt = &ct
	}
	if f.leaseExpiresAt.Valid {
		lt, err := parseTime(f.leaseExpiresAt.String)
		if err != nil {
			return nil, err
		}
		t.LeaseExpiresAt = &lt
	}
	if f.giteaIssueNumber.Valid {
		n := int(f.giteaIssueNumber.Int64)
		t.GiteaIssueNumber = &n
	}
	return t, nil
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(storeTime, s)
	if err != nil {
		t2, err2 := time.Parse(time.RFC3339, s)
		if err2 != nil {
			return time.Time{}, err
		}
		return t2, nil
	}
	return t, nil
}

func decodeJSON(raw string, dest any) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return json.Unmarshal([]byte(raw), dest)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

func fmtTime(t time.Time) string { return t.UTC().Format(storeTime) }

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return fmtTime(t)
}

// InsertParams is the input for inserting a task.
type InsertParams struct {
	Task           *model.Task
	IdempotencyKey string
}

// execer is the common interface of a transaction and the database.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) insertTask(ctx context.Context, tx execer, p InsertParams) (string, error) {
	t := p.Task
	now := time.Now().UTC()
	// Allocate task IDs as MAX(task_id) + 1 inside the transaction.
	var maxID sql.NullString
	if err := tx.QueryRowContext(ctx,
		`SELECT MAX(task_id) FROM tasks`).Scan(&maxID); err != nil {
		return "", err
	}
	seq := 0
	if maxID.Valid && strings.HasPrefix(maxID.String, "TASK-") {
		fmt.Sscanf(maxID.String, "TASK-%d", &seq)
	}
	seq++
	taskID := fmt.Sprintf("TASK-%06d", seq)
	t.SchemaVersion = model.SchemaVersion
	t.TaskID = taskID
	t.Status = model.StatusQueued
	t.CreatedAt = now
	t.UpdatedAt = now
	if t.Priority == "" {
		t.Priority = model.PriorityNormal
	}
	var idem any
	if p.IdempotencyKey != "" {
		idem = p.IdempotencyKey
		t.IdempotencyKey = p.IdempotencyKey
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO tasks (
		schema_version, task_id, idempotency_key, project, task_type, title, description,
		priority, status, requester, assigned_agent, source_json, related_items_json,
		repository, git_ref, git_commit, requested_actions_json, constraints_json,
		acceptance_criteria_json, attempt, lease_id, lease_expires_at, progress, progress_note,
		block_reason, fail_reason, gitea_owner, gitea_repo, gitea_issue_number,
		created_at, updated_at, completed_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.SchemaVersion, t.TaskID, idem, t.Project, t.TaskType, t.Title, t.Description,
		string(t.Priority), string(t.Status), t.Requester, nullString(t.AssignedAgent),
		mustJSON(t.Source), mustJSON(t.RelatedItems), t.Repository, t.GitRef, t.GitCommit,
		mustJSON(t.RequestedActions), mustJSON(t.Constraints), mustJSON(t.AcceptanceCriteria),
		t.Attempt, nil, nil, 0, "", "", "", t.GiteaOwner, t.GiteaRepo, nil,
		fmtTime(t.CreatedAt), fmtTime(t.UpdatedAt), nil,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: tasks.idempotency_key") {
			return "", bridgeerr.New(bridgeerr.CodeConflict, false,
				"a task with the same idempotency_key already exists: %s", p.IdempotencyKey)
		}
		return "", err
	}
	return taskID, nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) getTaskTx(ctx context.Context, tx execer, taskID string) (*model.Task, error) {
	t, err := scanTask(tx.QueryRowContext(ctx, taskSelect+` WHERE task_id = ?`, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bridgeerr.NotFound("task not found: %s", taskID)
	}
	return t, err
}

// GetTask returns a task.
func (s *Store) GetTask(ctx context.Context, taskID string) (*model.Task, error) {
	return s.getTaskTx(ctx, s.db, taskID)
}

const taskSelect = `SELECT schema_version, task_id, COALESCE(idempotency_key,''), project, task_type,
	title, description, priority, status, requester, assigned_agent, source_json,
	related_items_json, repository, git_ref, git_commit, requested_actions_json,
	constraints_json, acceptance_criteria_json, attempt, lease_id, lease_expires_at,
	progress, progress_note, block_reason, fail_reason, gitea_owner, gitea_repo,
	gitea_issue_number, created_at, updated_at, completed_at FROM tasks`

// FindByIdempotencyKey finds a task by idempotency key.
func (s *Store) FindByIdempotencyKey(ctx context.Context, key string) (*model.Task, error) {
	t, err := scanTask(s.db.QueryRowContext(ctx, taskSelect+` WHERE idempotency_key = ?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bridgeerr.NotFound("no task matches that idempotency_key")
	}
	return t, err
}

// ListFilter filters the task list.
type ListFilter struct {
	Statuses      []model.Status
	TaskTypes     []string
	Projects      []string
	AssignedAgent string
	Priorities    []model.Priority
	Limit         int
	Offset        int
}

// buildWhere builds the WHERE clause and arguments.
func (f ListFilter) buildWhere() (string, []any) {
	var conds []string
	var args []any
	if len(f.Statuses) > 0 {
		conds = append(conds, "status IN ("+ph(len(f.Statuses))+")")
		for _, v := range f.Statuses {
			args = append(args, string(v))
		}
	}
	if len(f.TaskTypes) > 0 {
		conds = append(conds, "task_type IN ("+ph(len(f.TaskTypes))+")")
		for _, v := range f.TaskTypes {
			args = append(args, v)
		}
	}
	if len(f.Projects) > 0 {
		conds = append(conds, "project IN ("+ph(len(f.Projects))+")")
		for _, v := range f.Projects {
			args = append(args, v)
		}
	}
	if len(f.Priorities) > 0 {
		conds = append(conds, "priority IN ("+ph(len(f.Priorities))+")")
		for _, v := range f.Priorities {
			args = append(args, string(v))
		}
	}
	if f.AssignedAgent != "" {
		conds = append(conds, "assigned_agent = ?")
		args = append(args, f.AssignedAgent)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func ph(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// ListTasks returns matching tasks and the total count.
func (s *Store) ListTasks(ctx context.Context, f ListFilter) ([]*model.Task, int, error) {
	where, args := f.buildWhere()
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := taskSelect + where + ` ORDER BY CASE priority
		WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END,
		created_at ASC LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, q, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// SearchFilter is the keyword search condition.
type SearchFilter struct {
	Query        string
	WorkItemID   string
	SourceSystem string
	Projects     []string
	Limit        int
	Offset       int
}

// FindTasks searches by keyword or source work item ID.
func (s *Store) FindTasks(ctx context.Context, f SearchFilter) ([]*model.Task, int, error) {
	var conds []string
	var args []any
	if f.Query != "" {
		like := "%" + f.Query + "%"
		conds = append(conds, `(title LIKE ? OR description LIKE ? OR EXISTS (
			SELECT 1 FROM task_comments c WHERE c.task_id = tasks.task_id AND c.body LIKE ?))`)
		args = append(args, like, like, like)
	}
	if f.WorkItemID != "" {
		// work_item_id lives inside source_json, so match it with LIKE.
		conds = append(conds, `source_json LIKE ?`)
		args = append(args, `%"work_item_id":"`+f.WorkItemID+`"%`)
	}
	if f.SourceSystem != "" {
		conds = append(conds, `source_json LIKE ?`)
		args = append(args, `%"system":"`+f.SourceSystem+`"%`)
	}
	if len(f.Projects) > 0 {
		conds = append(conds, "project IN ("+ph(len(f.Projects))+")")
		for _, p := range f.Projects {
			args = append(args, p)
		}
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		taskSelect+where+` ORDER BY updated_at DESC LIMIT ? OFFSET ?`,
		append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// updateStatus changes the status and advances updated_at.
func (s *Store) setStatus(ctx context.Context, tx execer, taskID string, from, to model.Status, extra string, args ...any) error {
	if !model.CanTransition(from, to) {
		return bridgeerr.New(bridgeerr.CodeInvalidStateTransition, false,
			"cannot transition from %s to %s", from, to).
			WithDetails("task_id", taskID, "from", from, "to", to)
	}
	set := "status = ?, updated_at = ?"
	a := []any{string(to), fmtTime(time.Now())}
	if extra != "" {
		set += ", " + extra
		a = append(a, args...)
	}
	a = append(a, taskID, string(from))
	res, err := tx.ExecContext(ctx,
		`UPDATE tasks SET `+set+` WHERE task_id = ? AND status = ?`, a...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return bridgeerr.New(bridgeerr.CodeConflict, true,
			"task state already changed (expected %s)", from).WithDetails("task_id", taskID)
	}
	return nil
}

func (s *Store) addComment(ctx context.Context, tx execer, c *model.Comment) (int64, error) {
	c.CreatedAt = time.Now().UTC()
	res, err := tx.ExecContext(ctx, `INSERT INTO task_comments
		(task_id, author, author_name, kind, body, related_work_item_id, reason, answered, created_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		c.TaskID, c.Author, c.AuthorName, string(c.Kind), c.Body,
		c.RelatedWorkItemID, c.Reason, 0, fmtTime(c.CreatedAt))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListComments returns comments.
func (s *Store) ListComments(ctx context.Context, taskID string, kinds []model.CommentKind, onlyUnanswered bool, limit, offset int) ([]*model.Comment, int, error) {
	where := " WHERE task_id = ?"
	args := []any{taskID}
	if len(kinds) > 0 {
		where += " AND kind IN (" + ph(len(kinds)) + ")"
		for _, k := range kinds {
			args = append(args, string(k))
		}
	}
	if onlyUnanswered {
		where += " AND kind = 'information-request' AND answered = 0"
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

// GetComment returns a single comment.
func (s *Store) GetComment(ctx context.Context, id int64) (*model.Comment, error) {
	var c model.Comment
	var kind, created string
	var answered int
	err := s.db.QueryRowContext(ctx, `SELECT id, task_id, author, author_name, kind, body,
		related_work_item_id, reason, answered, created_at FROM task_comments WHERE id = ?`, id).
		Scan(&c.ID, &c.TaskID, &c.Author, &c.AuthorName, &kind, &c.Body,
			&c.RelatedWorkItemID, &c.Reason, &answered, &created)
	if errors.Is(err, sql.ErrNoRows) {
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
