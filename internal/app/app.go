// Package app wires the services from configuration (shared by server and CLI).
package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/config"
	"github.com/babashunsuke/ai-task-bridge/internal/database"
	"github.com/babashunsuke/ai-task-bridge/internal/gitea"
	"github.com/babashunsuke/ai-task-bridge/internal/scheduler"
	"github.com/babashunsuke/ai-task-bridge/internal/storage"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// TaskTypes lists the supported task types.
var TaskTypes = []string{
	"bug-reproduction", "test-plan", "regression-test", "integration-test",
	"unit-test", "code-analysis", "code-review", "root-cause-analysis",
	"security-test", "performance-test", "documentation", "technical-research", "custom",
}

// App holds the wired services.
type App struct {
	Config *config.Config
	DB     *database.DB
	Store  *task.Store
	Auth   *auth.Authenticator
	Syncer *gitea.Syncer
	FS     *storage.Store
	Logger *slog.Logger
	// Gitea client (only when enabled)
	GiteaClient *gitea.Client
}

// NewLogger creates a slog.Logger.
func NewLogger(level, format string, w *os.File) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	opt := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if format == "text" {
		h = slog.NewTextHandler(w, opt)
	} else {
		h = slog.NewJSONHandler(w, opt)
	}
	return slog.New(h)
}

// ResolveCredential reads a secret from systemd credentials ($CREDENTIALS_DIRECTORY)
// or from an environment variable (AI_TASK_BRIDGE_<NAME>).
// This keeps secrets out of the configuration file.
func ResolveCredential(name string) (string, error) {
	// 1. $CREDENTIALS_DIRECTORY/<name>
	if dir := os.Getenv("CREDENTIALS_DIRECTORY"); dir != "" {
		p := dir + "/" + name
		if b, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(b)), nil
		}
	}
	// 2. environment variable (AI_TASK_BRIDGE_<NAME>) -- development only, without systemd
	envKey := "AI_TASK_BRIDGE_" + strings.ToUpper(name)
	if v := os.Getenv(envKey); v != "" {
		return strings.TrimSpace(v), nil
	}
	return "", fmt.Errorf(
		"Credential %q was not found. "+
			"Under systemd, register it as an encrypted credential and reference it with "+
			"ImportCredential=%s (or LoadCredentialEncrypted=%s:<path>). "+
			"Outside systemd, set the %s environment variable (development only).",
		name, name, name, envKey)
}

// Options controls which optional subsystems Build wires up.
//
// The admin CLI must not require the Gitea token: commands such as
// `agent list`, `db migrate` and `backup` work on the database only, and the
// CLI runs outside systemd, so $CREDENTIALS_DIRECTORY is never set for it.
// Requiring the token there makes first-time setup impossible.
type Options struct {
	// SkipGitea leaves the Gitea client and syncer disabled even when
	// cfg.Gitea.Enabled is true. Outbox rows are still recorded; they stay
	// pending until a real server instance processes them.
	SkipGitea bool
}

// Build constructs the app from configuration. It works with Gitea disabled.
func Build(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*App, error) {
	return BuildWithOptions(ctx, cfg, logger, Options{})
}

// BuildWithOptions constructs the app with explicit subsystem selection.
func BuildWithOptions(ctx context.Context, cfg *config.Config, logger *slog.Logger, opts Options) (*App, error) {
	db, err := database.Open(ctx, cfg.Database.Path)
	if err != nil {
		return nil, err
	}
	fs, err := storage.New(storage.Options{
		Root:           cfg.Storage.Root,
		MaxFileBytes:   cfg.Storage.MaxFileBytes,
		MaxUploadBytes: cfg.Storage.MaxUploadBytes,
		MaxTotalBytes:  cfg.Storage.MaxTotalBytes,
	})
	if err != nil {
		db.Close()
		return nil, err
	}

	typeSet := map[string]bool{}
	for _, t := range TaskTypes {
		typeSet[t] = true
	}
	var giteaClient *gitea.Client
	var svc gitea.TicketService
	if cfg.Gitea.Enabled && !opts.SkipGitea {
		token, err := ResolveCredential(cfg.Gitea.TokenCredential)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("cannot obtain the Gitea token: %w", err)
		}
		giteaClient = gitea.NewClient(cfg.Gitea.URL, token,
			time.Duration(cfg.Gitea.TimeoutSeconds)*time.Second)
		svc = giteaClient
	}
	resolver := projectResolver{cfg: cfg}
	syncer := gitea.NewSyncer(db.SQL(), svc, resolver, gitea.SyncerOptions{
		MaxAttempts:    cfg.Gitea.MaxAttempts,
		InitialBackoff: time.Duration(cfg.Retry.GiteaInitialBackoffSeconds) * time.Second,
		MaxBackoff:     time.Duration(cfg.Retry.GiteaMaxBackoffSeconds) * time.Second,
		Logger:         logger,
	})

	store := task.New(db.SQL(), task.Options{
		LeaseDuration:         cfg.LeaseDuration(),
		HeartbeatInterval:     cfg.HeartbeatInterval(),
		MaxRetries:            cfg.Lease.MaxRetriesPerTask,
		MaxConcurrentPerAgent: cfg.Lease.MaxConcurrentPerAgent,
		MaxTitleLen:           cfg.Limits.MaxTitleLen,
		MaxDescriptionLen:     cfg.Limits.MaxDescriptionLen,
		MaxCommentLen:         cfg.Limits.MaxCommentLen,
		TasksPerProjectCheck: func(p string) bool {
			_, ok := cfg.Project(p)
			return ok
		},
		TaskTypeCheck: func(t string) bool { return typeSet[t] },
		Notifier:      syncer,
		ObjectStore:   fs,
		Artifacts:     fs,
		StorageRoot:   fs.Root(),
		Audit:         &auditSink{db: db, logger: logger},
	})

	return &App{
		Config: cfg, DB: db, Store: store, Auth: auth.New(db.SQL()),
		Syncer: syncer, FS: fs, Logger: logger, GiteaClient: giteaClient,
	}, nil
}

// Close releases resources.
func (a *App) Close() error { return a.DB.Close() }

// projectResolver resolves Gitea repositories from configuration.
type projectResolver struct {
	cfg *config.Config
}

// GiteaTarget resolves the Gitea repository for a project and task type.
// A matching repositories[].task_types entry wins;
// otherwise the primary repository is used.
func (r projectResolver) GiteaTarget(project, taskType string) (string, string, bool) {
	p, ok := r.cfg.Project(project)
	if !ok {
		return "", "", false
	}
	repo, ok := p.RepositoryForTaskType(taskType)
	if !ok {
		return "", "", false
	}
	return repo.Owner, repo.Repo, true
}

// auditSink stores audit events in the database.
type auditSink struct {
	db     *database.DB
	logger *slog.Logger
}

// Record stores an audit event. It never contains secrets.
func (s *auditSink) Record(ctx context.Context, ev task.AuditEvent) {
	_, err := s.db.SQL().ExecContext(ctx, `INSERT INTO audit_logs
		(at, actor, actor_role, action, task_id, project, result, detail, remote_addr)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		time.Now().UTC().Format(time.RFC3339Nano), ev.Actor, ev.Role, ev.Action,
		ev.TaskID, ev.Project, ev.Result, ev.Detail, "")
	if err != nil {
		s.logger.Error("failed to store the audit log", "error", err)
	}
	s.logger.Info("audit", "action", ev.Action, "actor", ev.Actor, "task_id", ev.TaskID,
		"result", ev.Result)
}

// CleanupAdapter exposes task.Store cleanup to the scheduler.
type CleanupAdapter struct {
	Store *task.Store
}

// ApplyCleanup implements scheduler.Cleaner.
func (c CleanupAdapter) ApplyCleanup(ctx context.Context, p scheduler.CleanupParams) (scheduler.CleanupPlanInfo, error) {
	plan, res, err := c.Store.ApplyCleanup(ctx, task.CleanupParams{
		OlderThanDays:      p.OlderThanDays,
		AuditOlderThanDays: p.AuditOlderThanDays,
	})
	if err != nil {
		return scheduler.CleanupPlanInfo{}, err
	}
	return scheduler.CleanupPlanInfo{
		TaskCount:      plan.TaskCount,
		ArtifactCount:  res.DeletedArtifacts,
		FreedBytes:     res.FreedBytes,
		DeletedAudit:   res.DeletedAuditLogs,
		FailedArtifact: res.FailedArtifacts,
	}, nil
}

// StatusSummary summarises server state.
func (a *App) StatusSummary(ctx context.Context) (map[string]any, error) {
	var tasks, queued, running int
	sqlDB := a.DB.SQL()
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`).Scan(&tasks); err != nil {
		return nil, err
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status='queued'`).Scan(&queued); err != nil {
		return nil, err
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status IN ('claimed','running')`).Scan(&running); err != nil {
		return nil, err
	}
	ver, err := a.DB.SchemaVersion(ctx)
	if err != nil {
		return nil, err
	}
	pending, failed, err := a.Syncer.PendingCount(ctx)
	if err != nil {
		return nil, err
	}
	used, _ := a.FS.UsedBytes()
	free, _ := a.FS.FreeBytes()
	return map[string]any{
		"schema_version":     ver,
		"tasks_total":        tasks,
		"tasks_queued":       queued,
		"tasks_active":       running,
		"gitea_enabled":      a.Config.Gitea.Enabled,
		"gitea_pending":      pending,
		"gitea_failed":       failed,
		"storage_root":       a.FS.Root(),
		"storage_used_bytes": used,
		"storage_free_bytes": free,
		"projects":           a.Config.ProjectKeys(),
		"task_types":         TaskTypes,
	}, nil
}
