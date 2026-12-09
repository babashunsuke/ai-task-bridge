// Package scheduler runs periodic maintenance.
package scheduler

import (
	"context"
	"log/slog"
	"time"
)

// TaskStore provides the operations needed for lease reaping.
type TaskStore interface {
	ReapExpiredLeases(ctx context.Context) ([]string, error)
}

// Syncer provides the operations needed for Gitea sync.
type Syncer interface {
	ProcessPending(ctx context.Context, limit int) (done, failed int, err error)
	Enabled() bool
}

// Cleaner performs retention-based cleanup.
type Cleaner interface {
	ApplyCleanup(ctx context.Context, p CleanupParams) (CleanupPlanInfo, error)
}

// CleanupParams are the cleanup conditions.
type CleanupParams struct {
	OlderThanDays      int
	AuditOlderThanDays int
}

// CleanupPlanInfo is the summary of a cleanup run.
type CleanupPlanInfo struct {
	TaskCount      int
	ArtifactCount  int
	FreedBytes     int64
	DeletedAudit   int64
	FailedArtifact int
}

// Options configures the scheduler.
type Options struct {
	LeaseReapInterval time.Duration
	GiteaSyncInterval time.Duration
	Store             TaskStore
	Syncer            Syncer
	Logger            *slog.Logger
	// When Cleaner and Cleanup are set, cleanup runs daily at RunAt.
	Cleaner Cleaner
	Cleanup *CleanupSchedule
}

// CleanupSchedule configures the daily cleanup.
type CleanupSchedule struct {
	Enabled       bool
	RunAt         string // "HH:MM"
	OlderThanDays int
	AuditDays     int
}

// Scheduler runs the periodic jobs.
type Scheduler struct {
	opt Options
}

// New creates a Scheduler.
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

// Run executes the periodic jobs until ctx is done.
func (s *Scheduler) Run(ctx context.Context) {
	reap := time.NewTicker(s.opt.LeaseReapInterval)
	defer reap.Stop()
	sync := time.NewTicker(s.opt.GiteaSyncInterval)
	defer sync.Stop()

	// Run once right after startup (state recovery after a restart).
	s.reapLeases(ctx)
	s.syncGitea(ctx)

	// Cleanup is daily; poll every minute and run at the configured time.
	cleanupTicker := time.NewTicker(time.Minute)
	defer cleanupTicker.Stop()
	lastCleanup := ""
	if ch := s.opt.Cleanup; ch != nil && ch.Enabled {
		s.logger().Info("automatic cleanup is enabled",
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

// runCleanup performs retention-based deletion.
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
		s.logger().Error("cleanup failed", "error", err)
		return
	}
	s.logger().Info("cleanup completed",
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
		s.opt.Logger.Error("lease reaping failed", "error", err)
		return
	}
	if len(ids) > 0 {
		s.opt.Logger.Warn("reclaimed tasks with expired leases", "tasks", ids)
	}
}

func (s *Scheduler) syncGitea(ctx context.Context) {
	if s.opt.Syncer == nil {
		return
	}
	done, failed, err := s.opt.Syncer.ProcessPending(ctx, 50)
	if err != nil {
		s.opt.Logger.Error("Gitea sync processing failed", "error", err)
		return
	}
	if done > 0 || failed > 0 {
		s.opt.Logger.Info("processed Gitea sync items", "succeeded", done, "failed", failed)
	}
}
