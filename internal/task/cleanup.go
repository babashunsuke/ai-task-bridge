package task

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
)

// CleanupParams are the conditions for a cleanup run.
//
// Safety guards (intentionally not configurable):
//   - only status = completed
//   - only tasks already acknowledged to the source system
//   - tasks with pending / revision-requested results are excluded
//   - artifacts with category=input are excluded (inputs needed to reproduce)
type CleanupParams struct {
	// OlderThanDays selects tasks whose updated_at is older than this many days.
	OlderThanDays int
	// AuditOlderThanDays selects audit logs older than this (0 keeps them).
	AuditOlderThanDays int
	// Now is the reference time (for tests; zero means the current time).
	Now time.Time
}

// CleanupTarget is one task selected for cleanup.
type CleanupTarget struct {
	TaskID         string `json:"task_id"`
	Project        string `json:"project"`
	UpdatedAt      string `json:"updated_at"`
	AcknowledgedAt string `json:"acknowledged_at"`
	ArtifactCount  int    `json:"artifact_count"`
	ArtifactBytes  int64  `json:"artifact_bytes"`
}

// CleanupPlan is the summary computed before applying cleanup.
type CleanupPlan struct {
	Tasks          []CleanupTarget `json:"tasks"`
	TaskCount      int             `json:"task_count"`
	ArtifactCount  int             `json:"artifact_count"`
	ArtifactBytes  int64           `json:"artifact_bytes"`
	AuditLogs      int             `json:"audit_logs"`
	Cutoff         string          `json:"cutoff"`
	AuditCutoff    string          `json:"audit_cutoff,omitempty"`
	SkippedPending int             `json:"skipped_unreviewed"`
}

// cleanupCandidateSelect selects cleanup candidates.
//
// Only tasks that are completed, acknowledged, free of unreviewed results, and
// past the retention period are returned.
const cleanupCandidateSelect = `
SELECT t.task_id, t.project, t.updated_at, t.acknowledged_at,
       COUNT(a.id),
       COALESCE(SUM(CASE WHEN a.deleted_at IS NULL THEN a.size_bytes ELSE 0 END), 0)
FROM tasks t
LEFT JOIN task_artifacts a
       ON a.task_id = t.task_id
      AND a.category <> 'input'
      AND a.deleted_at IS NULL
WHERE t.status = 'completed'
  AND t.acknowledged_at IS NOT NULL
  AND t.updated_at < ?
  AND NOT EXISTS (
        SELECT 1 FROM task_results r
        WHERE r.task_id = t.task_id
          AND r.review_status IN ('pending','revision-requested')
      )
GROUP BY t.task_id
ORDER BY t.updated_at ASC`

// PlanCleanup summarises what would be deleted (it deletes nothing).
func (s *Store) PlanCleanup(ctx context.Context, p CleanupParams) (*CleanupPlan, error) {
	if p.OlderThanDays < 0 {
		return nil, bridgeerr.Invalid("older_than_days must be 0 or greater")
	}
	now := p.Now
	if now.IsZero() {
		now = s.now()
	}
	cutoff := now.AddDate(0, 0, -p.OlderThanDays)
	plan := &CleanupPlan{
		Cutoff: cutoff.UTC().Format(time.RFC3339),
		Tasks:  []CleanupTarget{},
	}

	rows, err := s.db.QueryContext(ctx, cleanupCandidateSelect, fmtTime(cutoff))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var t CleanupTarget
		if err := rows.Scan(&t.TaskID, &t.Project, &t.UpdatedAt, &t.AcknowledgedAt,
			&t.ArtifactCount, &t.ArtifactBytes); err != nil {
			rows.Close()
			return nil, err
		}
		plan.Tasks = append(plan.Tasks, t)
		plan.ArtifactCount += t.ArtifactCount
		plan.ArtifactBytes += t.ArtifactBytes
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	plan.TaskCount = len(plan.Tasks)

	// informational: tasks excluded because of unreviewed results
	var skipped int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT t.task_id) FROM tasks t
		JOIN task_results r ON r.task_id = t.task_id
		WHERE t.status = 'completed'
		  AND r.review_status IN ('pending','revision-requested')`).Scan(&skipped); err != nil {
		return nil, err
	}
	plan.SkippedPending = skipped

	// audit logs
	if p.AuditOlderThanDays > 0 {
		auditCutoff := now.AddDate(0, 0, -p.AuditOlderThanDays)
		plan.AuditCutoff = auditCutoff.UTC().Format(time.RFC3339)
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM audit_logs WHERE at < ?`, fmtTime(auditCutoff)).Scan(&plan.AuditLogs); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// CleanupResult is the outcome of applying cleanup.
type CleanupResult struct {
	DeletedArtifacts int   `json:"deleted_artifacts"`
	FreedBytes       int64 `json:"freed_bytes"`
	DeletedAuditLogs int64 `json:"deleted_audit_logs"`
	FailedArtifacts  int   `json:"failed_artifacts"`
}

// ApplyCleanup performs the deletions.
//
// Artifact files and metadata are deleted; tasks, results, and comments are kept
// (they are small and hold information that cannot be re-obtained).
func (s *Store) ApplyCleanup(ctx context.Context, p CleanupParams) (*CleanupPlan, *CleanupResult, error) {
	plan, err := s.PlanCleanup(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	if s.opt.Artifacts == nil {
		return plan, nil, bridgeerr.New(bridgeerr.CodeInternal, false, "artifact storage is not configured")
	}
	res := &CleanupResult{}

	for _, t := range plan.Tasks {
		freed, failed, err := s.deleteTaskArtifacts(ctx, t.TaskID)
		if err != nil {
			return plan, res, err
		}
		res.DeletedArtifacts += freed
		res.FailedArtifacts += failed
		res.FreedBytes += t.ArtifactBytes
	}

	// delete audit logs
	if p.AuditOlderThanDays > 0 && plan.AuditLogs > 0 {
		now := p.Now
		if now.IsZero() {
			now = s.now()
		}
		auditCutoff := now.AddDate(0, 0, -p.AuditOlderThanDays)
		r, err := s.db.ExecContext(ctx, `DELETE FROM audit_logs WHERE at < ?`, fmtTime(auditCutoff))
		if err != nil {
			return plan, res, err
		}
		if n, err := r.RowsAffected(); err == nil {
			res.DeletedAuditLogs = n
		}
	}

	s.opt.Audit.Record(ctx, AuditEvent{
		Actor: "cleanup", Action: "cleanup", Result: "ok",
		Detail: fmt.Sprintf("tasks=%d artifacts=%d freed_bytes=%d audit_logs=%d failed=%d",
			plan.TaskCount, res.DeletedArtifacts, res.FreedBytes, res.DeletedAuditLogs, res.FailedArtifacts),
	})
	return plan, res, nil
}

// deleteTaskArtifacts deletes the artifacts of one task except category=input.
func (s *Store) deleteTaskArtifacts(ctx context.Context, taskID string) (deleted, failed int, err error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, relative_path FROM task_artifacts
		WHERE task_id = ? AND category <> 'input' AND deleted_at IS NULL`, taskID)
	if err != nil {
		return 0, 0, err
	}
	type item struct{ id, rel string }
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.rel); err != nil {
			rows.Close()
			return 0, 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}

	for _, it := range items {
		// Delete the real file. Path validation is left to the storage implementation.
		if err := s.removeArtifactFile(it.rel); err != nil {
			failed++
			continue
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE task_artifacts SET deleted_at = ? WHERE id = ?`, fmtTime(s.now()), it.id); err != nil {
			return deleted, failed, err
		}
		deleted++
	}
	return deleted, failed, nil
}

// removeArtifactFile deletes a file inside the storage root; outside paths are rejected.
func (s *Store) removeArtifactFile(relPath string) error {
	if relPath == "" {
		return bridgeerr.Invalid("path is empty")
	}
	if filepath.IsAbs(relPath) {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "absolute paths cannot be deleted")
	}
	clean := filepath.Clean(relPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "invalid path: %s", relPath)
	}
	if s.opt.StorageRoot == "" {
		return bridgeerr.New(bridgeerr.CodeInternal, false, "storage root is not configured")
	}
	abs := filepath.Join(s.opt.StorageRoot, clean)
	rel, err := filepath.Rel(s.opt.StorageRoot, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "outside the storage root: %s", relPath)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // already gone counts as success
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "not a regular file: %s", relPath)
	}
	if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
		return err
	}
	// remove emptied run directories (failures are ignored)
	removeEmptyParents(filepath.Dir(abs), s.opt.StorageRoot)
	return nil
}

// removeEmptyParents deletes empty directories inside the storage root, walking upwards.
func removeEmptyParents(dir, root string) {
	for {
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
