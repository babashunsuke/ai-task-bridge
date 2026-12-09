package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// SubmitResultParams is the input of submit_result.
type SubmitResultParams struct {
	TaskID      string
	LeaseID     string
	AgentID     string
	Summary     string
	Markdown    string
	ReproStatus model.ReproStatus
	Payload     model.ResultPayload
	Artifacts   []string
}

// SubmitResult records a result and moves the task to result-ready.
func (s *Store) SubmitResult(ctx context.Context, p SubmitResultParams) (*model.Result, error) {
	if strings.TrimSpace(p.Summary) == "" {
		return nil, bridgeerr.Invalid("summary is required")
	}
	if p.ReproStatus == "" {
		p.ReproStatus = model.ReproNotTested
	}
	if !p.ReproStatus.IsValid() {
		return nil, bridgeerr.Invalid("invalid reproduction_status: %s", p.ReproStatus)
	}
	if p.Payload.Summary == "" {
		p.Payload.Summary = p.Summary
	}
	if len(p.Artifacts) > 0 {
		p.Payload.Artifacts = p.Artifacts
	}
	markdown := p.Markdown
	if strings.TrimSpace(markdown) == "" {
		markdown = RenderResultMarkdown(p.Summary, p.ReproStatus, p.Payload)
	}

	var resultID int64
	var run int
	var task *model.Task
	err := s.withTx(ctx, func(tx *sqlTx) error {
		var err error
		task, err = s.getTaskTx(ctx, tx, p.TaskID)
		if err != nil {
			return err
		}
		if task.AssignedAgent != p.AgentID {
			return bridgeerr.Forbidden("you do not hold this task: %s", p.TaskID)
		}
		if be := s.requireLease(task, p.LeaseID); be != nil {
			return be
		}
		if task.Status != model.StatusRunning && task.Status != model.StatusClaimed {
			return bridgeerr.New(bridgeerr.CodeInvalidStateTransition, false,
				"only running tasks can submit results (current: %s)", task.Status).
				WithDetails("task_id", task.TaskID, "status", task.Status)
		}
		run = task.Attempt
		if run <= 0 {
			run = 1
		}
		// Reject double submission for the same run so earlier runs are never overwritten.
		res, err := tx.ExecContext(ctx, `INSERT INTO task_results
			(task_id, run, submitted_by, summary, repro_status, payload_json, markdown,
			 review_status, created_at) VALUES (?,?,?,?,?,?,?, 'pending', ?)`,
			task.TaskID, run, p.AgentID, p.Summary, string(p.ReproStatus),
			mustJSON(p.Payload), markdown, fmtTime(s.now()))
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return bridgeerr.New(bridgeerr.CodeConflict, false,
					"a result for run %d has already been submitted; use retry_task to start a new run", run)
			}
			return err
		}
		if resultID, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := s.setStatus(ctx, tx, task.TaskID, task.Status, model.StatusResultReady,
			"lease_expires_at = NULL"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task_runs SET ended_at = ?, outcome = 'result-ready'
			WHERE task_id = ? AND run = ?`, fmtTime(s.now()), task.TaskID, run); err != nil {
			return err
		}
		// Align artifact runs with the current run.
		if _, err := tx.ExecContext(ctx, `UPDATE task_artifacts SET run = ?
			WHERE task_id = ? AND run = 0`, run, task.TaskID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	r, err := s.GetResultByID(ctx, resultID)
	if err != nil {
		return nil, err
	}
	if t, err := s.GetTask(ctx, p.TaskID); err == nil {
		body := fmt.Sprintf("Submitted result (run %d, reproduction status: %s)\n\n%s",
			run, p.ReproStatus, markdown)
		if c, err := s.addSystemComment(ctx, t.TaskID, p.AgentID, body); err == nil {
			_ = s.opt.Notifier.EnqueueComment(ctx, t, c)
		}
		_ = s.opt.Notifier.EnqueueStatus(ctx, t, "work result submitted")
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: p.AgentID, Action: "submit_result",
		TaskID: p.TaskID, Result: "ok", Detail: string(p.ReproStatus)})
	return r, nil
}

func (s *Store) addSystemComment(ctx context.Context, taskID, author, body string) (*model.Comment, error) {
	c := &model.Comment{TaskID: taskID, Author: author, Kind: model.CommentKindSystem, Body: body}
	err := s.withTx(ctx, func(tx *sqlTx) error {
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
	return c, nil
}

// GetResultByID returns a result by ID.
func (s *Store) GetResultByID(ctx context.Context, id int64) (*model.Result, error) {
	r, err := scanResult(s.db.QueryRowContext(ctx, resultSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bridgeerr.NotFound("result not found: %d", id)
	}
	return r, err
}

const resultSelect = `SELECT id, task_id, run, submitted_by, summary, repro_status,
	payload_json, markdown, review_status, review_comment, reviewed_by, reviewed_at, created_at
	FROM task_results`

func scanResult(row rowScanner) (*model.Result, error) {
	var r model.Result
	var repro, review, payload, created string
	var reviewedBy, reviewedAt sql.NullString
	if err := row.Scan(&r.ID, &r.TaskID, &r.Run, &r.SubmittedBy, &r.Summary, &repro,
		&payload, &r.Markdown, &review, &r.ReviewComment, &reviewedBy, &reviewedAt, &created); err != nil {
		return nil, err
	}
	r.ReproStatus = model.ReproStatus(repro)
	r.ReviewStatus = model.ReviewStatus(review)
	r.ReviewedBy = reviewedBy.String
	if err := decodeJSON(payload, &r.Payload); err != nil {
		return nil, err
	}
	var err error
	if r.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if reviewedAt.Valid && reviewedAt.String != "" {
		if t, err := parseTime(reviewedAt.String); err == nil {
			r.ReviewedAt = &t
		}
	}
	return &r, nil
}

// GetResult returns a task result; run=0 means the latest.
func (s *Store) GetResult(ctx context.Context, taskID string, run int) (*model.Result, error) {
	var r *model.Result
	var err error
	if run > 0 {
		r, err = scanResult(s.db.QueryRowContext(ctx, resultSelect+` WHERE task_id = ? AND run = ?`, taskID, run))
	} else {
		r, err = scanResult(s.db.QueryRowContext(ctx, resultSelect+` WHERE task_id = ? ORDER BY run DESC LIMIT 1`, taskID))
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bridgeerr.NotFound("result not found: %s (run=%d)", taskID, run)
	}
	return r, err
}

// ResultFilter filters the result list.
type ResultFilter struct {
	TaskID       string
	Project      string
	ReproStatus  model.ReproStatus
	ReviewStatus model.ReviewStatus
	Limit        int
	Offset       int
}

// ListResults returns results.
func (s *Store) ListResults(ctx context.Context, f ResultFilter) ([]*model.Result, int, error) {
	var conds []string
	var args []any
	if f.TaskID != "" {
		conds = append(conds, "r.task_id = ?")
		args = append(args, f.TaskID)
	}
	if f.Project != "" {
		conds = append(conds, "t.project = ?")
		args = append(args, f.Project)
	}
	if f.ReproStatus != "" {
		conds = append(conds, "r.repro_status = ?")
		args = append(args, string(f.ReproStatus))
	}
	if f.ReviewStatus != "" {
		conds = append(conds, "r.review_status = ?")
		args = append(args, string(f.ReviewStatus))
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM task_results r JOIN tasks t ON t.task_id = r.task_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.task_id, r.run, r.submitted_by, r.summary,
		r.repro_status, r.payload_json, r.markdown, r.review_status, r.review_comment,
		r.reviewed_by, r.reviewed_at, r.created_at
		FROM task_results r JOIN tasks t ON t.task_id = r.task_id`+where+
		` ORDER BY r.created_at DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Result
	for rows.Next() {
		r, err := scanResult(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// ReviewDecision is a review outcome.
type ReviewDecision string

const (
	ReviewApprove  ReviewDecision = "approved"
	ReviewRevision ReviewDecision = "revision-requested"
)

// ReviewResult records a review.
func (s *Store) ReviewResult(ctx context.Context, resultID int64, decision ReviewDecision, comment, reviewer string) (*model.Result, error) {
	switch decision {
	case ReviewApprove, ReviewRevision:
	default:
		return nil, bridgeerr.Invalid("decision must be approved or revision-requested")
	}
	if decision == ReviewRevision && strings.TrimSpace(comment) == "" {
		return nil, bridgeerr.Invalid("comment is required when requesting a revision")
	}
	var taskID string
	var r *model.Result
	err := s.withTx(ctx, func(tx *sqlTx) error {
		var err error
		r, err = scanResult(tx.QueryRowContext(ctx, resultSelect+` WHERE id = ?`, resultID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return bridgeerr.NotFound("result not found: %d", resultID)
			}
			return err
		}
		taskID = r.TaskID
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		now := fmtTime(s.now())
		if _, err := tx.ExecContext(ctx, `UPDATE task_results SET review_status = ?,
			review_comment = ?, reviewed_by = ?, reviewed_at = ? WHERE id = ?`,
			string(decision), comment, reviewer, now, resultID); err != nil {
			return err
		}
		if decision == ReviewApprove {
			return s.setStatus(ctx, tx, taskID, t.Status, model.StatusReviewing, "")
		}
		// Revision requested: return to running and issue a fresh lease so work can resume.
		leaseID := newID()
		expires := s.now().Add(s.opt.LeaseDuration)
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'running', lease_id = ?,
			lease_expires_at = ?, updated_at = ? WHERE task_id = ?`,
			leaseID, fmtTime(expires), now, taskID); err != nil {
			return err
		}
		_, err = s.addComment(ctx, tx, &model.Comment{
			TaskID: taskID, Author: reviewer, Kind: model.CommentKindSystem,
			Body: "Requested corrections or further investigation: " + comment,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if t, err := s.GetTask(ctx, taskID); err == nil {
		body := fmt.Sprintf("Result review: %s\n\n%s", decision, comment)
		if c, err := s.addSystemComment(ctx, taskID, reviewer, body); err == nil {
			_ = s.opt.Notifier.EnqueueComment(ctx, t, c)
		}
		_ = s.opt.Notifier.EnqueueStatus(ctx, t, "Result review: "+string(decision))
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: reviewer, Action: "review_result",
		TaskID: taskID, Result: "ok", Detail: string(decision)})
	return s.GetResultByID(ctx, resultID)
}

// AcknowledgeResult records publication to the source system and moves the task to published.
func (s *Store) AcknowledgeResult(ctx context.Context, resultID int64, note, actor string) (*model.Result, error) {
	var taskID string
	err := s.withTx(ctx, func(tx *sqlTx) error {
		r, err := scanResult(tx.QueryRowContext(ctx, resultSelect+` WHERE id = ?`, resultID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return bridgeerr.NotFound("result not found: %d", resultID)
			}
			return err
		}
		taskID = r.TaskID
		if r.ReviewStatus != model.ReviewApproved {
			return bridgeerr.New(bridgeerr.CodeInvalidStateTransition, false,
				"only approved results can be acknowledged (current: %s)", r.ReviewStatus)
		}
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		// Record the publication time. Cleanup only targets tasks that have this value,
		// so evidence that has not been published is never deleted.
		if err := s.setStatus(ctx, tx, taskID, t.Status, model.StatusPublished,
			"acknowledged_at = ?", fmtTime(s.now())); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if t, err := s.GetTask(ctx, taskID); err == nil {
		body := "Confirmed publication to the source system"
		if note != "" {
			body += ": " + note
		}
		if c, err := s.addSystemComment(ctx, taskID, actor, body); err == nil {
			_ = s.opt.Notifier.EnqueueComment(ctx, t, c)
		}
		_ = s.opt.Notifier.EnqueueStatus(ctx, t, "published")
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: actor, Action: "acknowledge_result",
		TaskID: taskID, Result: "ok"})
	return s.GetResultByID(ctx, resultID)
}

// CompleteTask completes a task.
func (s *Store) CompleteTask(ctx context.Context, taskID, note, actor string) (*model.Task, error) {
	err := s.withTx(ctx, func(tx *sqlTx) error {
		t, err := s.getTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if err := s.setStatus(ctx, tx, taskID, t.Status, model.StatusCompleted,
			"completed_at = ?", fmtTime(s.now())); err != nil {
			return err
		}
		if note != "" {
			_, err = s.addComment(ctx, tx, &model.Comment{
				TaskID: taskID, Author: actor, Kind: model.CommentKindSystem,
				Body: "Task completed: " + note,
			})
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	_ = s.opt.Notifier.EnqueueStatus(ctx, t, "completed")
	s.opt.Audit.Record(ctx, AuditEvent{Actor: actor, Action: "complete_task",
		TaskID: taskID, Project: t.Project, Result: "ok"})
	return t, nil
}

// RenderResultMarkdown renders a human-readable Markdown document from a structured result.
func RenderResultMarkdown(summary string, repro model.ReproStatus, p model.ResultPayload) string {
	var b strings.Builder
	b.WriteString("## Result summary\n\n")
	b.WriteString(summary + "\n\n")
	if repro != "" {
		b.WriteString("## Reproduction status\n\n")
		b.WriteString(fmt.Sprintf("`%s`\n\n", repro))
	}
	if e := p.Environment; e.OS != "" || e.Software != "" || e.GitCommit != "" || e.Host != "" {
		b.WriteString("## Test environment\n\n")
		if e.OS != "" {
			b.WriteString("- OS: " + e.OS + "\n")
		}
		if e.Software != "" {
			b.WriteString("- Software: " + e.Software + "\n")
		}
		if e.GitCommit != "" {
			b.WriteString("- Git commit: `" + e.GitCommit + "`\n")
		}
		if e.Host != "" {
			b.WriteString("- Host: " + e.Host + "\n")
		}
		if e.Notes != "" {
			b.WriteString("- Notes: " + e.Notes + "\n")
		}
		b.WriteString("\n")
	}
	if len(p.TestsPerformed) > 0 {
		b.WriteString("## Tests performed\n\n| Test | Executed | Result | Detail |\n|---|---|---|---|\n")
		for _, tc := range p.TestsPerformed {
			exec := "no"
			if tc.Executed {
				exec = "yes"
			}
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n", tc.Name, exec, tc.Result, tc.Detail))
		}
		b.WriteString("\n")
	}
	if r := p.Reproduction; r != nil {
		if len(r.Steps) > 0 {
			b.WriteString("## Reproduction steps\n\n")
			for i, s := range r.Steps {
				b.WriteString(fmt.Sprintf("%d. %s\n", i+1, s))
			}
			b.WriteString("\n")
		}
		if r.Expected != "" {
			b.WriteString("## Expected behavior\n\n" + r.Expected + "\n\n")
		}
		if r.Actual != "" {
			b.WriteString("## Actual behavior\n\n" + r.Actual + "\n\n")
		}
		if r.ReproCount > 0 {
			b.WriteString(fmt.Sprintf("## Reproduction attempts\n\n%d\n\n", r.ReproCount))
		}
		b.WriteString(fmt.Sprintf("## Test outcome\n\n%d passed / %d failed\n\n", r.Passed, r.Failed))
		if len(r.CauseCandidates) > 0 {
			b.WriteString("## Candidate causes\n\n")
			for _, c := range r.CauseCandidates {
				b.WriteString("- " + c + "\n")
			}
			b.WriteString("\n")
		}
		if len(r.RelatedCode) > 0 {
			b.WriteString("## Related source code\n\n")
			for _, c := range r.RelatedCode {
				b.WriteString("- `" + c + "`\n")
			}
			b.WriteString("\n")
		}
		if r.ProposedFix != "" {
			b.WriteString("## Proposed fix\n\n" + r.ProposedFix + "\n\n")
		}
		if len(r.RemainingIssues) > 0 {
			b.WriteString("## Remaining issues\n\n")
			for _, c := range r.RemainingIssues {
				b.WriteString("- " + c + "\n")
			}
			b.WriteString("\n")
		}
		if len(r.NotExecuted) > 0 {
			b.WriteString("## Tests not executed\n\n")
			for _, c := range r.NotExecuted {
				b.WriteString("- " + c + "\n")
			}
			b.WriteString("\n")
		}
	}
	if len(p.Facts) > 0 {
		b.WriteString("## Verified facts\n\n")
		for _, f := range p.Facts {
			b.WriteString("- " + f.Statement)
			if f.Evidence != "" {
				b.WriteString(" (evidence: " + f.Evidence + ")")
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if len(p.Assumptions) > 0 {
		b.WriteString("## Assumptions / unverified\n\n")
		for _, f := range p.Assumptions {
			b.WriteString("- " + f.Statement + "\n")
		}
		b.WriteString("\n")
	}
	if len(p.Artifacts) > 0 {
		b.WriteString("## Artifacts\n\n")
		for _, a := range p.Artifacts {
			b.WriteString("- " + a + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}
