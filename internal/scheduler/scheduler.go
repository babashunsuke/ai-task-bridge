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

// Options はスケジューラ設定です。
type Options struct {
	LeaseReapInterval time.Duration
	GiteaSyncInterval time.Duration
	Store             TaskStore
	Syncer            Syncer
	Logger            *slog.Logger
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

	for {
		select {
		case <-ctx.Done():
			return
		case <-reap.C:
			s.reapLeases(ctx)
		case <-sync.C:
			s.syncGitea(ctx)
		}
	}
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
