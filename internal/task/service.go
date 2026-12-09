// Package task implements task business logic: state transitions, leases, and results.
package task

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// GiteaNotifier requests Gitea synchronisation (implemented in internal/gitea).
type GiteaNotifier interface {
	EnqueueTaskCreated(ctx context.Context, t *model.Task) error
	EnqueueComment(ctx context.Context, t *model.Task, c *model.Comment) error
	EnqueueStatus(ctx context.Context, t *model.Task, note string) error
}

// NopNotifier is used when Gitea is disabled.
type NopNotifier struct{}

func (NopNotifier) EnqueueTaskCreated(context.Context, *model.Task) error             { return nil }
func (NopNotifier) EnqueueComment(context.Context, *model.Task, *model.Comment) error { return nil }
func (NopNotifier) EnqueueStatus(context.Context, *model.Task, string) error          { return nil }

// ObjectStore prepares run directories (implemented in internal/storage).
type ObjectStore interface {
	EnsureRunDirs(project, taskID string, run int) (string, error)
}

// AuditSink records audit events.
type AuditSink interface {
	Record(ctx context.Context, ev AuditEvent)
}

// AuditEvent is an audit event.
type AuditEvent struct {
	Actor   string
	Role    string
	Action  string
	TaskID  string
	Project string
	Result  string
	Detail  string
}

// NopAudit discards audit events.
type NopAudit struct{}

func (NopAudit) Record(context.Context, AuditEvent) {}

// Options configures a Store.
type Options struct {
	LeaseDuration         time.Duration
	HeartbeatInterval     time.Duration
	MaxRetries            int
	MaxConcurrentPerAgent int
	MaxTitleLen           int
	MaxDescriptionLen     int
	MaxCommentLen         int
	TasksPerProjectCheck  func(project string) bool
	TaskTypeCheck         func(taskType string) bool
	Notifier              GiteaNotifier
	ObjectStore           ObjectStore
	Audit                 AuditSink
	Artifacts             ArtifactSink
	// StorageRoot is the absolute path of the artifact storage (used by cleanup).
	StorageRoot string
	Now         func() time.Time
}

// Store implements the task business logic.
type Store struct {
	db      *sql.DB
	opt     Options
	known   map[string]bool // configured projects
	taskTyp map[string]bool // configured task types
}

// New creates a Store.
func New(db *sql.DB, opt Options) *Store {
	if opt.Now == nil {
		opt.Now = func() time.Time { return time.Now().UTC() }
	}
	if opt.Notifier == nil {
		opt.Notifier = NopNotifier{}
	}
	if opt.Audit == nil {
		opt.Audit = NopAudit{}
	}
	if opt.LeaseDuration == 0 {
		opt.LeaseDuration = 15 * time.Minute
	}
	if opt.HeartbeatInterval == 0 {
		opt.HeartbeatInterval = time.Minute
	}
	if opt.MaxTitleLen == 0 {
		opt.MaxTitleLen = 300
	}
	if opt.MaxDescriptionLen == 0 {
		opt.MaxDescriptionLen = 100000
	}
	if opt.MaxCommentLen == 0 {
		opt.MaxCommentLen = 50000
	}
	return &Store{db: db, opt: opt}
}

func (s *Store) now() time.Time { return s.opt.Now() }

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Fall back to a time-based ID if the CSPRNG fails (not expected in practice).
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// withTx runs a write transaction using BEGIN IMMEDIATE (SQLite).
func (s *Store) withTx(ctx context.Context, fn func(tx *sqlTx) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	tx := &sqlTx{conn: conn}
	defer tx.rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.commit()
}

// sqlTx is a thin wrapper that manages BEGIN IMMEDIATE manually.
type sqlTx struct {
	conn *sql.Conn
	done bool
}

func (t *sqlTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return t.conn.ExecContext(ctx, q, args...)
}
func (t *sqlTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return t.conn.QueryContext(ctx, q, args...)
}
func (t *sqlTx) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return t.conn.QueryRowContext(ctx, q, args...)
}
func (t *sqlTx) commit() error {
	if t.done {
		return nil
	}
	t.done = true
	_, err := t.conn.ExecContext(context.Background(), "COMMIT")
	return err
}
func (t *sqlTx) rollback() error {
	if t.done {
		return nil
	}
	t.done = true
	_, err := t.conn.ExecContext(context.Background(), "ROLLBACK")
	return err
}

// CreateTaskParams is the input of submit_task.
type CreateTaskParams struct {
	Project            string
	TaskType           string
	Title              string
	Description        string
	Priority           model.Priority
	IdempotencyKey     string
	Source             model.Source
	RelatedItems       []model.RelatedItem
	Repository         string
	GitRef             string
	GitCommit          string
	RequestedActions   []string
	Constraints        model.Constraints
	AcceptanceCriteria []string
	Requester          string
	GiteaOwner         string
	GiteaRepo          string
}

// CreateTask registers a task. If the idempotency_key already exists, the existing
// task is returned instead of creating a duplicate.
func (s *Store) CreateTask(ctx context.Context, p CreateTaskParams) (*model.Task, bool, error) {
	if strings.TrimSpace(p.Title) == "" {
		return nil, false, bridgeerr.Invalid("title is required")
	}
	if len(p.Title) > s.opt.MaxTitleLen {
		return nil, false, bridgeerr.Invalid("title is too long (max %d characters)", s.opt.MaxTitleLen)
	}
	if len(p.Description) > s.opt.MaxDescriptionLen {
		return nil, false, bridgeerr.Invalid("description is too long (max %d characters)", s.opt.MaxDescriptionLen)
	}
	if p.Project == "" {
		return nil, false, bridgeerr.Invalid("project is required")
	}
	if s.opt.TasksPerProjectCheck != nil && !s.opt.TasksPerProjectCheck(p.Project) {
		return nil, false, bridgeerr.New(bridgeerr.CodeProjectNotAllowed, false,
			"project is not configured: %s", p.Project)
	}
	if p.TaskType == "" {
		return nil, false, bridgeerr.Invalid("task_type is required")
	}
	if s.opt.TaskTypeCheck != nil && !s.opt.TaskTypeCheck(p.TaskType) {
		return nil, false, bridgeerr.New(bridgeerr.CodeTaskTypeNotAllowed, false,
			"unsupported task_type: %s", p.TaskType)
	}
	if p.Priority == "" {
		p.Priority = model.PriorityNormal
	}
	if !p.Priority.IsValid() {
		return nil, false, bridgeerr.Invalid("invalid priority: %s", p.Priority)
	}

	if p.IdempotencyKey != "" {
		if existing, err := s.FindByIdempotencyKey(ctx, p.IdempotencyKey); err == nil {
			return existing, false, nil
		} else if be := bridgeerr.As(err); be != nil && be.Code != bridgeerr.CodeNotFound {
			return nil, false, err
		}
	}

	t := &model.Task{
		Project: p.Project, TaskType: p.TaskType, Title: p.Title, Description: p.Description,
		Priority: p.Priority, Requester: p.Requester, Source: p.Source,
		RelatedItems: p.RelatedItems, Repository: p.Repository, GitRef: p.GitRef,
		GitCommit: p.GitCommit, RequestedActions: p.RequestedActions,
		Constraints: p.Constraints, AcceptanceCriteria: p.AcceptanceCriteria,
		GiteaOwner: p.GiteaOwner, GiteaRepo: p.GiteaRepo,
	}
	var taskID string
	err := s.withTx(ctx, func(tx *sqlTx) error {
		var err error
		taskID, err = s.insertTask(ctx, tx, InsertParams{Task: t, IdempotencyKey: p.IdempotencyKey})
		return err
	})
	if err != nil {
		return nil, false, err
	}
	created, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, false, err
	}
	// Auditing and Gitea sync happen outside the transaction; a failure never loses the task.
	s.opt.Audit.Record(ctx, AuditEvent{Actor: p.Requester, Action: "submit_task",
		TaskID: created.TaskID, Project: created.Project, Result: "ok", Detail: created.Title})
	if err := s.opt.Notifier.EnqueueTaskCreated(ctx, created); err != nil {
		return created, true, nil // a failed sync request is not a failed submission
	}
	return created, true, nil
}

// leaseRemaining reports whether the lease is still valid.
func leaseRemaining(now time.Time, lease *time.Time) bool {
	return lease != nil && now.Before(*lease)
}

// requireLease validates the lease ID and its expiry.
func (s *Store) requireLease(t *model.Task, leaseID string) *bridgeerr.Error {
	if t.LeaseID == "" {
		return bridgeerr.New(bridgeerr.CodeLeaseMismatch, true,
			"task is not claimed: %s", t.TaskID).WithDetails("task_id", t.TaskID)
	}
	if leaseID != "" && t.LeaseID != leaseID {
		return bridgeerr.New(bridgeerr.CodeLeaseMismatch, true,
			"lease ID does not match (possibly a stale lease)").WithDetails("task_id", t.TaskID)
	}
	if !leaseRemaining(s.now(), t.LeaseExpiresAt) {
		return bridgeerr.New(bridgeerr.CodeLeaseExpired, true,
			"the lease has expired").WithDetails("task_id", t.TaskID)
	}
	return nil
}

// ClaimParams is the input of claim_task.
type ClaimParams struct {
	TaskID        string
	AgentID       string
	AllowsProject func(string) bool
	AllowsType    func(string) bool
}

// ClaimResult is the outcome of a claim.
type ClaimResult struct {
	Task               *model.Task `json:"task"`
	LeaseID            string      `json:"lease_id"`
	LeaseExpiresAt     time.Time   `json:"lease_expires_at"`
	HeartbeatIntervalS int         `json:"heartbeat_interval_seconds"`
	Run                int         `json:"run"`
}

// ClaimTask claims a task exclusively.
func (s *Store) ClaimTask(ctx context.Context, p ClaimParams) (*ClaimResult, error) {
	if p.TaskID == "" {
		return nil, bridgeerr.Invalid("task_id is required")
	}
	var result *ClaimResult
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, p.TaskID)
		if err != nil {
			return err
		}
		if p.AllowsProject != nil && !p.AllowsProject(t.Project) {
			return bridgeerr.New(bridgeerr.CodeProjectNotAllowed, false,
				"you cannot work on tasks in this project: %s", t.Project)
		}
		if p.AllowsType != nil && !p.AllowsType(t.TaskType) {
			return bridgeerr.New(bridgeerr.CodeTaskTypeNotAllowed, false,
				"you cannot work on this task type: %s", t.TaskType)
		}
		// If this agent still holds the task, only extend the lease.
		if t.Status == model.StatusClaimed || t.Status == model.StatusRunning ||
			t.Status == model.StatusWaitingInformation {
			if t.AssignedAgent == p.AgentID && leaseRemaining(s.now(), t.LeaseExpiresAt) {
				return s.renewLease(ctx, tx, t, &result)
			}
			return bridgeerr.New(bridgeerr.CodeConflict, true,
				"another agent already holds this task").
				WithDetails("task_id", t.TaskID, "status", t.Status, "assigned_agent", t.AssignedAgent)
		}
		if t.Status != model.StatusQueued {
			return bridgeerr.New(bridgeerr.CodeInvalidStateTransition, false,
				"only queued tasks can be claimed (current: %s)", t.Status).
				WithDetails("task_id", t.TaskID, "status", t.Status)
		}
		if s.opt.MaxConcurrentPerAgent > 0 {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks
				WHERE assigned_agent = ? AND status IN ('claimed','running','waiting-information')`,
				p.AgentID).Scan(&n); err != nil {
				return err
			}
			if n >= s.opt.MaxConcurrentPerAgent {
				return bridgeerr.New(bridgeerr.CodeConflict, true,
					"concurrent task limit reached (%d)", s.opt.MaxConcurrentPerAgent)
			}
		}
		return s.assignLease(ctx, tx, t, p.AgentID, &result)
	})
	if err != nil {
		return nil, err
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: p.AgentID, Action: "claim_task",
		TaskID: result.Task.TaskID, Project: result.Task.Project, Result: "ok"})
	return result, nil
}

func (s *Store) assignLease(ctx context.Context, tx *sqlTx, t *model.Task, agentID string, out **ClaimResult) error {
	now := s.now()
	leaseID := newID()
	expires := now.Add(s.opt.LeaseDuration)
	attempt := t.Attempt + 1
	res, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'claimed', assigned_agent = ?,
		lease_id = ?, lease_expires_at = ?, attempt = ?, updated_at = ?
		WHERE task_id = ? AND status = 'queued'`,
		agentID, leaseID, fmtTime(expires), attempt, fmtTime(now), t.TaskID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		// CAS failure: another agent claimed it first.
		return bridgeerr.New(bridgeerr.CodeConflict, true,
			"another agent claimed the task first").WithDetails("task_id", t.TaskID)
	}
	t.Status = model.StatusClaimed
	t.AssignedAgent = agentID
	t.LeaseID = leaseID
	t.LeaseExpiresAt = &expires
	t.Attempt = attempt
	*out = &ClaimResult{Task: t, LeaseID: leaseID, LeaseExpiresAt: expires,
		HeartbeatIntervalS: int(s.opt.HeartbeatInterval.Seconds()), Run: attempt}
	return nil
}

func (s *Store) renewLease(ctx context.Context, tx *sqlTx, t *model.Task, out **ClaimResult) error {
	expires := s.now().Add(s.opt.LeaseDuration)
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET lease_expires_at = ?, updated_at = ?
		WHERE task_id = ?`, fmtTime(expires), fmtTime(s.now()), t.TaskID); err != nil {
		return err
	}
	t.LeaseExpiresAt = &expires
	*out = &ClaimResult{Task: t, LeaseID: t.LeaseID, LeaseExpiresAt: expires,
		HeartbeatIntervalS: int(s.opt.HeartbeatInterval.Seconds()), Run: t.Attempt}
	return nil
}

// ClaimNextParams is the input of claim_next_task.
type ClaimNextParams struct {
	AgentID     string
	Projects    []string
	TaskTypes   []string
	PriorityMin model.Priority
}

// ClaimNextTask claims the next matching task. Returns (nil, nil) when none is available.
func (s *Store) ClaimNextTask(ctx context.Context, p ClaimNextParams) (*ClaimResult, error) {
	f := ListFilter{Statuses: []model.Status{model.StatusQueued}, Limit: 50}
	f.Projects = p.Projects
	f.TaskTypes = p.TaskTypes
	var lastErr error
	for i := 0; i < 5; i++ { // rescan candidates after a conflict
		tasks, _, err := s.ListTasks(ctx, f)
		if err != nil {
			return nil, err
		}
		if len(tasks) == 0 {
			return nil, nil
		}
		for _, t := range tasks {
			if !priorityAtLeast(t.Priority, p.PriorityMin) {
				continue
			}
			res, err := s.ClaimTask(ctx, ClaimParams{TaskID: t.TaskID, AgentID: p.AgentID})
			if err == nil {
				return res, nil
			}
			be := bridgeerr.As(err)
			if be.Code != bridgeerr.CodeConflict {
				return nil, err
			}
			lastErr = err
		}
		if lastErr == nil {
			return nil, nil
		}
	}
	return nil, lastErr
}

func priorityAtLeast(p, min model.Priority) bool {
	if min == "" {
		return true
	}
	rank := map[model.Priority]int{
		model.PriorityUrgent: 0, model.PriorityHigh: 1,
		model.PriorityNormal: 2, model.PriorityLow: 3,
	}
	return rank[p] <= rank[min]
}

// StartTask moves claimed -> running and prepares the run directory.
func (s *Store) StartTask(ctx context.Context, taskID, leaseID, agentID string) (*model.Task, string, error) {
	var storagePath string
	var t *model.Task
	err := s.withTx(ctx, func(tx *sqlTx) error {
		var err error
		t, err = s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.AssignedAgent != agentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", taskID)
		}
		if be := s.requireLease(t, leaseID); be != nil {
			return be
		}
		run := t.Attempt
		if run <= 0 {
			run = 1
		}
		if s.opt.ObjectStore != nil {
			if storagePath, err = s.opt.ObjectStore.EnsureRunDirs(t.Project, t.TaskID, run); err != nil {
				return bridgeerr.New(bridgeerr.CodeInternal, true, "cannot create the run directory: %v", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_runs
			(task_id, run, agent_id, lease_id, storage_path, started_at, outcome)
			VALUES (?,?,?,?,?,?, 'running')
			ON CONFLICT(task_id, run) DO UPDATE SET agent_id=excluded.agent_id,
			lease_id=excluded.lease_id, storage_path=excluded.storage_path,
			started_at=excluded.started_at, outcome='running'`,
			t.TaskID, run, agentID, t.LeaseID, storagePath, fmtTime(s.now())); err != nil {
			return err
		}
		if t.Status == model.StatusRunning {
			return nil // idempotent
		}
		return s.setStatus(ctx, tx, t.TaskID, t.Status, model.StatusRunning, "")
	})
	if err != nil {
		return nil, "", err
	}
	updated, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, "", err
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: agentID, Action: "start_task",
		TaskID: taskID, Project: updated.Project, Result: "ok"})
	_ = s.opt.Notifier.EnqueueStatus(ctx, updated, "work started")
	return updated, storagePath, nil
}

// Heartbeat extends the lease.
func (s *Store) Heartbeat(ctx context.Context, taskID, leaseID, agentID string) (time.Time, error) {
	var expires time.Time
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.AssignedAgent != agentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", taskID)
		}
		if be := s.requireLease(t, leaseID); be != nil {
			return be
		}
		expires = s.now().Add(s.opt.LeaseDuration)
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET lease_expires_at = ?, updated_at = ?
			WHERE task_id = ?`, fmtTime(expires), fmtTime(s.now()), taskID)
		return err
	})
	return expires, err
}

// UpdateProgress records progress.
func (s *Store) UpdateProgress(ctx context.Context, taskID, leaseID, agentID string, percent int, note string, maxNote int) (*model.Task, error) {
	if percent < 0 || percent > 100 {
		return nil, bridgeerr.Invalid("percent must be between 0 and 100")
	}
	if maxNote > 0 && len(note) > maxNote {
		return nil, bridgeerr.Invalid("note is too long (max %d characters)", maxNote)
	}
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.AssignedAgent != agentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", taskID)
		}
		if be := s.requireLease(t, leaseID); be != nil {
			return be
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET progress = ?, progress_note = ?,
			updated_at = ? WHERE task_id = ?`, percent, note, fmtTime(s.now()), taskID); err != nil {
			return err
		}
		if note != "" {
			if _, err := s.addComment(ctx, tx, &model.Comment{
				TaskID: taskID, Author: agentID, Kind: model.CommentKindProgress,
				Body: fmt.Sprintf("%d%% - %s", percent, note),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	_ = s.opt.Notifier.EnqueueStatus(ctx, t, fmt.Sprintf("progress %d%%: %s", percent, note))
	return t, nil
}

// ReleaseTask releases a task back to the queue.
func (s *Store) ReleaseTask(ctx context.Context, taskID, leaseID, agentID, reason string) (*model.Task, error) {
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.AssignedAgent != agentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", taskID)
		}
		if leaseID != "" && t.LeaseID != leaseID {
			return bridgeerr.New(bridgeerr.CodeLeaseMismatch, true, "lease ID does not match")
		}
		return s.releaseTo(ctx, tx, t, "release_task", reason)
	})
	if err != nil {
		return nil, err
	}
	return s.GetTask(ctx, taskID)
}

// releaseTo clears the claim and returns the task to the queue.
func (s *Store) releaseTo(ctx context.Context, tx *sqlTx, t *model.Task, action, reason string) error {
	res, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'queued', assigned_agent = NULL,
		lease_id = NULL, lease_expires_at = NULL, updated_at = ?,
		block_reason = '', progress = 0, progress_note = ''
		WHERE task_id = ? AND status IN ('claimed','running','waiting-information','blocked','failed')`,
		fmtTime(s.now()), t.TaskID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return bridgeerr.New(bridgeerr.CodeInvalidStateTransition, false,
			"cannot release from the current state (%s)", t.Status)
	}
	if reason != "" {
		_, err = s.addComment(ctx, tx, &model.Comment{
			TaskID: t.TaskID, Author: action, Kind: model.CommentKindSystem,
			Body: "released the task: " + reason,
		})
	}
	return err
}

// BlockTask reports that work cannot continue.
func (s *Store) BlockTask(ctx context.Context, taskID, leaseID, agentID, reason string) (*model.Task, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, bridgeerr.Invalid("reason is required")
	}
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.AssignedAgent != agentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", taskID)
		}
		if be := s.requireLease(t, leaseID); be != nil {
			return be
		}
		if err := s.setStatus(ctx, tx, taskID, t.Status, model.StatusBlocked,
			"block_reason = ?, lease_expires_at = NULL", reason); err != nil {
			return err
		}
		_, err = s.addComment(ctx, tx, &model.Comment{
			TaskID: taskID, Author: agentID, Kind: model.CommentKindSystem,
			Body: "work cannot continue: " + reason,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	_ = s.opt.Notifier.EnqueueStatus(ctx, t, "blocked: "+reason)
	return t, nil
}

// FailTask reports a failure. With retry=true the task returns to the queue.
func (s *Store) FailTask(ctx context.Context, taskID, leaseID, agentID, reason string, retry bool) (*model.Task, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, bridgeerr.Invalid("reason is required")
	}
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.AssignedAgent != agentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", taskID)
		}
		if retry {
			if t.Attempt >= s.opt.MaxRetries+1 {
				return bridgeerr.New(bridgeerr.CodeConflict, false,
					"retry limit reached (max %d)", s.opt.MaxRetries)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE task_runs SET ended_at = ?, outcome = 'failed'
				WHERE task_id = ? AND ended_at IS NULL`, fmtTime(s.now()), taskID); err != nil {
				return err
			}
			if err := s.releaseTo(ctx, tx, t, "fail_task", reason); err != nil {
				return err
			}
			_, err = s.addComment(ctx, tx, &model.Comment{
				TaskID: taskID, Author: agentID, Kind: model.CommentKindSystem,
				Body: "work failed (queued for retry): " + reason,
			})
			return err
		}
		if err := s.setStatus(ctx, tx, taskID, t.Status, model.StatusFailed,
			"fail_reason = ?, lease_expires_at = NULL", reason); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task_runs SET ended_at = ?, outcome = 'failed'
			WHERE task_id = ? AND ended_at IS NULL`, fmtTime(s.now()), taskID); err != nil {
			return err
		}
		_, err = s.addComment(ctx, tx, &model.Comment{
			TaskID: taskID, Author: agentID, Kind: model.CommentKindSystem,
			Body: "work failed: " + reason,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	_ = s.opt.Notifier.EnqueueStatus(ctx, t, "failure: "+reason)
	return t, nil
}

// CancelTask cancels a task.
func (s *Store) CancelTask(ctx context.Context, taskID, actor, reason string) (*model.Task, error) {
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.Status == model.StatusCompleted || t.Status == model.StatusCancelled {
			return bridgeerr.New(bridgeerr.CodeInvalidStateTransition, false,
				"completed or cancelled tasks cannot be changed").
				WithDetails("task_id", taskID, "status", t.Status)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'cancelled',
			assigned_agent = NULL, lease_id = NULL, lease_expires_at = NULL, updated_at = ?
			WHERE task_id = ?`, fmtTime(s.now()), taskID); err != nil {
			return err
		}
		_, err = s.addComment(ctx, tx, &model.Comment{
			TaskID: taskID, Author: actor, Kind: model.CommentKindSystem,
			Body: "cancelled: " + reason,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	_ = s.opt.Notifier.EnqueueStatus(ctx, t, "cancelled: "+reason)
	return t, nil
}

// RetryTask returns a task to the queue.
func (s *Store) RetryTask(ctx context.Context, taskID, actor, reason string) (*model.Task, error) {
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		switch t.Status {
		case model.StatusCompleted, model.StatusCancelled, model.StatusPublished:
			return bridgeerr.New(bridgeerr.CodeInvalidStateTransition, false,
				"cannot retry from the current state (%s)", t.Status)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'queued',
			assigned_agent = NULL, lease_id = NULL, lease_expires_at = NULL,
			progress = 0, progress_note = '', block_reason = '', fail_reason = '',
			updated_at = ? WHERE task_id = ?`, fmtTime(s.now()), taskID); err != nil {
			return err
		}
		_, err = s.addComment(ctx, tx, &model.Comment{
			TaskID: taskID, Author: actor, Kind: model.CommentKindSystem,
			Body: "retry requested: " + reason,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	_ = s.opt.Notifier.EnqueueStatus(ctx, t, "retry requested: "+reason)
	return t, nil
}

// ReapExpiredLeases returns tasks with expired leases to the queue.
func (s *Store) ReapExpiredLeases(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id FROM tasks
		WHERE status IN ('claimed','running') AND lease_expires_at IS NOT NULL
		AND lease_expires_at < ?`, fmtTime(s.now()))
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var reaped []string
	for _, id := range ids {
		err := s.withTx(ctx, func(tx *sqlTx) error {
			t, err := s.getTaskTx(ctx, tx, id)
			if err != nil {
				return err
			}
			if t.Status != model.StatusClaimed && t.Status != model.StatusRunning {
				return nil
			}
			if leaseRemaining(s.now(), t.LeaseExpiresAt) {
				return nil
			}
			// Clear lease_id so updates from the expired lease are certainly rejected.
			if _, err := tx.ExecContext(ctx, `UPDATE task_runs SET ended_at = ?, outcome = 'lease-expired'
				WHERE task_id = ? AND ended_at IS NULL`, fmtTime(s.now()), id); err != nil {
				return err
			}
			if err := s.releaseTo(ctx, tx, t, "lease-expired",
				fmt.Sprintf("reclaimed because the lease held by %s expired", t.AssignedAgent)); err != nil {
				return err
			}
			reaped = append(reaped, id)
			return nil
		})
		if err != nil {
			return reaped, err
		}
	}
	return reaped, nil
}

// ErrNoRows wraps sql.ErrNoRows so it does not leak.
var ErrNoRows = errors.New("no rows")
