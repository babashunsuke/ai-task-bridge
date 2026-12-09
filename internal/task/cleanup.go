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

// CleanupParams はクリーンアップ対象の条件です。
//
// 安全装置(意図的に設定不可):
//   - status が completed のみ
//   - acknowledged_at が記録済み(元システムへ反映済み)のみ
//   - review_status が pending / revision-requested の結果を持つタスクは除外
//   - category が input の成果物は除外(再現に必要な入力)
type CleanupParams struct {
	// OlderThanDays はこの日数より前の updated_at を持つタスクを対象にします。
	OlderThanDays int
	// AuditOlderThanDays はこの日数より前の監査ログを削除対象にします(0 なら削除しない)。
	AuditOlderThanDays int
	// Now は基準時刻(テスト用。ゼロなら現在時刻)。
	Now time.Time
}

// CleanupTarget は削除対象の1タスクです。
type CleanupTarget struct {
	TaskID         string `json:"task_id"`
	Project        string `json:"project"`
	UpdatedAt      string `json:"updated_at"`
	AcknowledgedAt string `json:"acknowledged_at"`
	ArtifactCount  int    `json:"artifact_count"`
	ArtifactBytes  int64  `json:"artifact_bytes"`
}

// CleanupPlan は実行前の集計結果です。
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

// cleanupCandidateSelect は削除候補を抽出する SQL です。
//
// 「完了」「ADO 反映済み」「未レビュー結果なし」「期限超過」のすべてを満たすものだけを返します。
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

// PlanCleanup は削除対象を集計します(削除は行いません)。
func (s *Store) PlanCleanup(ctx context.Context, p CleanupParams) (*CleanupPlan, error) {
	if p.OlderThanDays < 0 {
		return nil, bridgeerr.Invalid("older_than_days は 0 以上で指定してください")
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

	// 参考情報: 未レビューのため対象外にした件数
	var skipped int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT t.task_id) FROM tasks t
		JOIN task_results r ON r.task_id = t.task_id
		WHERE t.status = 'completed'
		  AND r.review_status IN ('pending','revision-requested')`).Scan(&skipped); err != nil {
		return nil, err
	}
	plan.SkippedPending = skipped

	// 監査ログ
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

// CleanupResult は実行結果です。
type CleanupResult struct {
	DeletedArtifacts int   `json:"deleted_artifacts"`
	FreedBytes       int64 `json:"freed_bytes"`
	DeletedAuditLogs int64 `json:"deleted_audit_logs"`
	FailedArtifacts  int   `json:"failed_artifacts"`
}

// ApplyCleanup は削除を実行します。
//
// 成果物の実ファイルとメタデータを削除します。タスク・結果・コメントは残します
// (履歴として軽く、再取得できない情報を含むため)。
func (s *Store) ApplyCleanup(ctx context.Context, p CleanupParams) (*CleanupPlan, *CleanupResult, error) {
	plan, err := s.PlanCleanup(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	if s.opt.Artifacts == nil {
		return plan, nil, bridgeerr.New(bridgeerr.CodeInternal, false, "成果物ストレージが設定されていません")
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

	// 監査ログの削除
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

// deleteTaskArtifacts は1タスクの成果物(input 以外)を削除します。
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
		// 実ファイルの削除。パス検証はストレージ実装に委ねる。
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

// removeArtifactFile は保存領域内のファイルを削除します。領域外は拒否します。
func (s *Store) removeArtifactFile(relPath string) error {
	if relPath == "" {
		return bridgeerr.Invalid("path が空です")
	}
	if filepath.IsAbs(relPath) {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "絶対パスは削除できません")
	}
	clean := filepath.Clean(relPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "不正なパスです: %s", relPath)
	}
	if s.opt.StorageRoot == "" {
		return bridgeerr.New(bridgeerr.CodeInternal, false, "ストレージルートが未設定です")
	}
	abs := filepath.Join(s.opt.StorageRoot, clean)
	rel, err := filepath.Rel(s.opt.StorageRoot, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "保存領域外です: %s", relPath)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // 既に無い場合は成功扱い
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return bridgeerr.New(bridgeerr.CodePathRejected, false, "通常ファイルではありません: %s", relPath)
	}
	if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
		return err
	}
	// 空になった run ディレクトリを掃除する(失敗は無視)
	removeEmptyParents(filepath.Dir(abs), s.opt.StorageRoot)
	return nil
}

// removeEmptyParents は保存領域内の空ディレクトリを上位へ向かって削除します。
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
