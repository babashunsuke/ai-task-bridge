// Package scheduler は定期的なメンテナンス処理を実行します。
package scheduler

import (
	"context"
	"log/slog"
	"time"
)

// TaskStore はリース回収に必要な操作です。
type TaskStore interface {
	ReapExpiredLeases(ctx context.Context) ([]string, error)
}

// Syncer は Gitea 同期に必要な操作です。
type Syncer interface {
	ProcessPending(ctx context.Context, limit int) (done, failed int, err error)
	Enabled() bool
}

// Cleaner は保持期間に基づくクリーンアップを行います。
type Cleaner interface {
	ApplyCleanup(ctx context.Context, p CleanupParams) (CleanupPlanInfo, error)
}

// CleanupParams はクリーンアップ条件です。
type CleanupParams struct {
	OlderThanDays      int
	AuditOlderThanDays int
}

// CleanupPlanInfo は実行前の集計です。
type CleanupPlanInfo struct {
	TaskCount      int
	ArtifactCount  int
	FreedBytes     int64
	DeletedAudit   int64
	FailedArtifact int
}

// Options はスケジューラ設定です。
type Options struct {
	LeaseReapInterval time.Duration
	GiteaSyncInterval time.Duration
	Store             TaskStore
	Syncer            Syncer
	Logger            *slog.Logger
	// Cleaner と Cleanup が設定されている場合、毎日 RunAt にクリーンアップを実行します。
	Cleaner Cleaner
	Cleanup *CleanupSchedule
}

// CleanupSchedule は日次クリーンアップの設定です。
type CleanupSchedule struct {
	Enabled       bool
	RunAt         string // "HH:MM"
	OlderThanDays int
	AuditDays     int
}

// Scheduler は定期処理を実行します。
type Scheduler struct {
	opt Options
}

// New は Scheduler を生成します。
func New(opt Options) *Scheduler {
	if opt.LeaseReapInterval <= 0 {
		opt.LeaseReapInterval = time.Minute
	}
	if opt.GiteaSyncInterval <= 0 {
		opt.GiteaSyncInterval = 30 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	return &Scheduler{opt: opt}
}

// Run は ctx が終了するまで定期的に処理を実行します。
func (s *Scheduler) Run(ctx context.Context) {
	reap := time.NewTicker(s.opt.LeaseReapInterval)
	defer reap.Stop()
	sync := time.NewTicker(s.opt.GiteaSyncInterval)
	defer sync.Stop()

	// 起動直後に一度実行する(再起動後の状態復元)。
	s.reapLeases(ctx)
	s.syncGitea(ctx)

	// クリーンアップは日次。1分ごとに時刻を確認して実行する。
	cleanupTicker := time.NewTicker(time.Minute)
	defer cleanupTicker.Stop()
	lastCleanup := ""
	if ch := s.opt.Cleanup; ch != nil && ch.Enabled {
		s.logger().Info("自動クリーンアップが有効です",
			"run_at", ch.RunAt, "completed_task_days", ch.OlderThanDays, "audit_days", ch.AuditDays)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-reap.C:
			s.reapLeases(ctx)
		case <-sync.C:
			s.syncGitea(ctx)
		case now := <-cleanupTicker.C:
			if ch := s.opt.Cleanup; ch != nil && ch.Enabled {
				key := now.Format("2006-01-02") + " " + ch.RunAt
				if now.Format("15:04") == ch.RunAt && lastCleanup != key {
					s.runCleanup(ctx)
					lastCleanup = key
				}
			}
		}
	}
}

func (s *Scheduler) logger() *slog.Logger {
	if s.opt.Logger != nil {
		return s.opt.Logger
	}
	return slog.Default()
}

// runCleanup は保持期間に基づく削除を実行します。
func (s *Scheduler) runCleanup(ctx context.Context) {
	ch := s.opt.Cleanup
	if s.opt.Cleaner == nil || ch == nil {
		return
	}
	plan, err := s.opt.Cleaner.ApplyCleanup(ctx, CleanupParams{
		OlderThanDays:      ch.OlderThanDays,
		AuditOlderThanDays: ch.AuditDays,
	})
	if err != nil {
		s.logger().Error("クリーンアップに失敗しました", "error", err)
		return
	}
	s.logger().Info("クリーンアップを実行しました",
		"tasks", plan.TaskCount, "artifacts", plan.ArtifactCount,
		"freed_bytes", plan.FreedBytes, "audit_logs", plan.DeletedAudit,
		"failed_artifacts", plan.FailedArtifact)
}

func (s *Scheduler) reapLeases(ctx context.Context) {
	if s.opt.Store == nil {
		return
	}
	ids, err := s.opt.Store.ReapExpiredLeases(ctx)
	if err != nil {
		s.opt.Logger.Error("リース回収に失敗しました", "error", err)
		return
	}
	if len(ids) > 0 {
		s.opt.Logger.Warn("リース期限切れのタスクを回収しました", "tasks", ids)
	}
}

func (s *Scheduler) syncGitea(ctx context.Context) {
	if s.opt.Syncer == nil {
		return
	}
	done, failed, err := s.opt.Syncer.ProcessPending(ctx, 50)
	if err != nil {
		s.opt.Logger.Error("Gitea 同期処理に失敗しました", "error", err)
		return
	}
	if done > 0 || failed > 0 {
		s.opt.Logger.Info("Gitea 同期を処理しました", "succeeded", done, "failed", failed)
	}
}
