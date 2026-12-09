// Package config loads and validates the YAML configuration file.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the full server configuration. It never holds secrets, only
// credential names.
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Database  DatabaseConfig  `yaml:"database"`
	Storage   StorageConfig   `yaml:"storage"`
	Gitea     GiteaConfig     `yaml:"gitea"`
	Projects  []ProjectConfig `yaml:"projects"`
	Lease     LeaseConfig     `yaml:"lease"`
	Retry     RetryConfig     `yaml:"retry"`
	Log       LogConfig       `yaml:"log"`
	Retention RetentionConfig `yaml:"retention"`
	Limits    LimitsConfig    `yaml:"limits"`
}

type ServerConfig struct {
	Listen          string `yaml:"listen"`
	MCPPath         string `yaml:"mcp_path"`
	HealthPath      string `yaml:"health_path"`
	ReadTimeoutSec  int    `yaml:"read_timeout_seconds"`
	WriteTimeoutSec int    `yaml:"write_timeout_seconds"`
	MaxBodyBytes    int64  `yaml:"max_request_body_bytes"`
}

type DatabaseConfig struct {
	Path string `yaml:"path"`
}

type StorageConfig struct {
	Root           string `yaml:"root"`
	MaxFileBytes   int64  `yaml:"max_file_bytes"`
	MaxUploadBytes int64  `yaml:"max_upload_bytes"`
	MaxTotalBytes  int64  `yaml:"max_total_bytes"`
}

type GiteaConfig struct {
	Enabled             bool   `yaml:"enabled"`
	URL                 string `yaml:"url"`
	TokenCredential     string `yaml:"token_credential"`
	SyncIntervalSeconds int    `yaml:"sync_interval_seconds"`
	MaxAttempts         int    `yaml:"max_attempts"`
	TimeoutSeconds      int    `yaml:"timeout_seconds"`
}

// ProjectConfig is a logical product. A project can span multiple
// repositories (Gitea issue targets).
type ProjectConfig struct {
	Key          string             `yaml:"key"`
	Name         string             `yaml:"name"`
	Description  string             `yaml:"description"`
	Repositories []RepositoryConfig `yaml:"repositories"`
}

// RepositoryConfig describes one Gitea repository.
type RepositoryConfig struct {
	// Owner and Repo identify the Gitea repository (e.g. example-org / sample-product).
	Owner string `yaml:"owner"`
	Repo  string `yaml:"repo"`
	// Primary marks the default issue target. Exactly one per project.
	Primary bool `yaml:"primary"`
	// TaskTypes routes tasks of these types to this repository.
	// Repositories without TaskTypes are only used when marked primary.
	TaskTypes []string `yaml:"task_types"`
}

// FullName returns the "owner/repo" form.
func (r RepositoryConfig) FullName() string {
	if r.Owner == "" || r.Repo == "" {
		return ""
	}
	return r.Owner + "/" + r.Repo
}

// RepositoryForTaskType returns the repository for a task type.
// If nothing matches, the primary repository is returned.
func (p ProjectConfig) RepositoryForTaskType(taskType string) (RepositoryConfig, bool) {
	for _, r := range p.Repositories {
		for _, tt := range r.TaskTypes {
			if tt == taskType {
				return r, true
			}
		}
	}
	for _, r := range p.Repositories {
		if r.Primary {
			return r, true
		}
	}
	return RepositoryConfig{}, false
}

type LeaseConfig struct {
	DurationSeconds       int `yaml:"duration_seconds"`
	HeartbeatSeconds      int `yaml:"heartbeat_interval_seconds"`
	ReapIntervalSeconds   int `yaml:"reap_interval_seconds"`
	MaxRetriesPerTask     int `yaml:"max_retries"`
	MaxConcurrentPerAgent int `yaml:"max_concurrent_per_agent"`
}

type RetryConfig struct {
	GiteaInitialBackoffSeconds int `yaml:"gitea_initial_backoff_seconds"`
	GiteaMaxBackoffSeconds     int `yaml:"gitea_max_backoff_seconds"`
}

type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// RetentionConfig controls data retention and automatic cleanup.
//
// Cleanup only targets tasks that are completed and acknowledged to the source
// system. Tasks with unreviewed results, or not yet acknowledged, are excluded.
type RetentionConfig struct {
	// Enabled turns on the daily cleanup (default: false).
	Enabled bool `yaml:"enabled"`
	// RunAt is the daily run time (HH:MM, server local time).
	RunAt string `yaml:"run_at"`
	// CompletedTaskDays is how long to keep artifacts of completed tasks.
	CompletedTaskDays int `yaml:"completed_task_days"`
	// AuditDays is how long to keep audit logs (0 keeps them forever).
	AuditDays int `yaml:"audit_days"`
	// BackupDir is the default output directory for `ai-task-bridge-cli backup`.
	BackupDir string `yaml:"backup_dir"`
}

type LimitsConfig struct {
	MaxTitleLen       int `yaml:"max_title_length"`
	MaxDescriptionLen int `yaml:"max_description_length"`
	MaxCommentLen     int `yaml:"max_comment_length"`
	DefaultPageSize   int `yaml:"default_page_size"`
	MaxPageSize       int `yaml:"max_page_size"`
}

// LeaseDuration returns the lease duration.
func (c *Config) LeaseDuration() time.Duration {
	return time.Duration(c.Lease.DurationSeconds) * time.Second
}

// HeartbeatInterval returns the recommended heartbeat interval.
func (c *Config) HeartbeatInterval() time.Duration {
	return time.Duration(c.Lease.HeartbeatSeconds) * time.Second
}

// Project looks up a project by key.
func (c *Config) Project(key string) (ProjectConfig, bool) {
	for _, p := range c.Projects {
		if p.Key == key {
			return p, true
		}
	}
	return ProjectConfig{}, false
}

// ProjectKeys returns every configured project key.
func (c *Config) ProjectKeys() []string {
	keys := make([]string, 0, len(c.Projects))
	for _, p := range c.Projects {
		keys = append(keys, p.Key)
	}
	return keys
}

// Load reads, defaults, and validates the configuration file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the configuration file: %w", err)
	}
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("cannot parse the configuration file: %w", err)
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Server.Listen == "" {
		c.Server.Listen = "127.0.0.1:8140"
	}
	if c.Server.MCPPath == "" {
		c.Server.MCPPath = "/mcp"
	}
	if c.Server.HealthPath == "" {
		c.Server.HealthPath = "/healthz"
	}
	if c.Server.ReadTimeoutSec == 0 {
		c.Server.ReadTimeoutSec = 30
	}
	if c.Server.WriteTimeoutSec == 0 {
		c.Server.WriteTimeoutSec = 120
	}
	if c.Server.MaxBodyBytes == 0 {
		c.Server.MaxBodyBytes = 8 << 20
	}
	if c.Database.Path == "" {
		c.Database.Path = "/var/lib/ai-task-bridge/bridge.db"
	}
	if c.Storage.Root == "" {
		c.Storage.Root = "/srv/ai-task-exchange"
	}
	if c.Storage.MaxFileBytes == 0 {
		c.Storage.MaxFileBytes = 1 << 30 // 1GiB
	}
	if c.Storage.MaxUploadBytes == 0 {
		c.Storage.MaxUploadBytes = 1 << 20 // 1MiB over MCP
	}
	if c.Gitea.SyncIntervalSeconds == 0 {
		c.Gitea.SyncIntervalSeconds = 30
	}
	if c.Gitea.MaxAttempts == 0 {
		c.Gitea.MaxAttempts = 20
	}
	if c.Gitea.TimeoutSeconds == 0 {
		c.Gitea.TimeoutSeconds = 15
	}
	if c.Gitea.TokenCredential == "" {
		c.Gitea.TokenCredential = "gitea_token"
	}
	if c.Lease.DurationSeconds == 0 {
		c.Lease.DurationSeconds = 900
	}
	if c.Lease.HeartbeatSeconds == 0 {
		c.Lease.HeartbeatSeconds = 60
	}
	if c.Lease.ReapIntervalSeconds == 0 {
		c.Lease.ReapIntervalSeconds = 60
	}
	if c.Lease.MaxRetriesPerTask == 0 {
		c.Lease.MaxRetriesPerTask = 3
	}
	if c.Retry.GiteaInitialBackoffSeconds == 0 {
		c.Retry.GiteaInitialBackoffSeconds = 10
	}
	if c.Retry.GiteaMaxBackoffSeconds == 0 {
		c.Retry.GiteaMaxBackoffSeconds = 1800
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
	if c.Log.Format == "" {
		c.Log.Format = "json"
	}
	if c.Retention.RunAt == "" {
		c.Retention.RunAt = "03:00"
	}
	if c.Retention.CompletedTaskDays == 0 {
		c.Retention.CompletedTaskDays = 365
	}
	if c.Retention.BackupDir == "" {
		c.Retention.BackupDir = "/var/backups/ai-task-bridge"
	}
	if c.Limits.MaxTitleLen == 0 {
		c.Limits.MaxTitleLen = 300
	}
	if c.Limits.MaxDescriptionLen == 0 {
		c.Limits.MaxDescriptionLen = 100000
	}
	if c.Limits.MaxCommentLen == 0 {
		c.Limits.MaxCommentLen = 50000
	}
	if c.Limits.DefaultPageSize == 0 {
		c.Limits.DefaultPageSize = 50
	}
	if c.Limits.MaxPageSize == 0 {
		c.Limits.MaxPageSize = 200
	}
}

// Validate checks the configuration for consistency.
func (c *Config) Validate() error {
	var errs []error
	if c.Server.Listen == "" {
		errs = append(errs, errors.New("server.listen is required"))
	}
	if !strings.HasPrefix(c.Server.MCPPath, "/") {
		errs = append(errs, errors.New("server.mcp_path must start with /"))
	}
	if c.Database.Path == "" {
		errs = append(errs, errors.New("database.path is required"))
	}
	if !filepath.IsAbs(c.Storage.Root) {
		errs = append(errs, errors.New("storage.root must be an absolute path"))
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("invalid log.level: %q", c.Log.Level))
	}
	switch c.Log.Format {
	case "json", "text":
	default:
		errs = append(errs, fmt.Errorf("invalid log.format: %q", c.Log.Format))
	}
	if c.Retention.Enabled {
		if _, err := time.Parse("15:04", c.Retention.RunAt); err != nil {
			errs = append(errs, fmt.Errorf("retention.run_at must be in HH:MM form: %q", c.Retention.RunAt))
		}
		if c.Retention.CompletedTaskDays < 0 {
			errs = append(errs, errors.New("retention.completed_task_days must be 0 or greater"))
		}
	}
	if c.Gitea.Enabled && c.Gitea.URL == "" {
		errs = append(errs, errors.New("gitea.url is required when gitea.enabled=true"))
	}
	seen := map[string]bool{}
	for _, p := range c.Projects {
		if p.Key == "" {
			errs = append(errs, errors.New("projects[].key is required"))
			continue
		}
		if seen[p.Key] {
			errs = append(errs, fmt.Errorf("duplicate project key: %s", p.Key))
		}
		seen[p.Key] = true
		if len(p.Repositories) == 0 && c.Gitea.Enabled {
			errs = append(errs, fmt.Errorf("project %s: at least one repositories entry is required", p.Key))
		}
		primaries := 0
		repoSeen := map[string]bool{}
		for i, r := range p.Repositories {
			if r.Owner == "" || r.Repo == "" {
				errs = append(errs, fmt.Errorf("project %s: repositories[%d] needs owner and repo", p.Key, i))
				continue
			}
			if repoSeen[r.FullName()] {
				errs = append(errs, fmt.Errorf("project %s: duplicate repository: %s", p.Key, r.FullName()))
			}
			repoSeen[r.FullName()] = true
			if r.Primary {
				primaries++
			}
		}
		if len(p.Repositories) > 0 && primaries != 1 {
			errs = append(errs, fmt.Errorf(
				"project %s: exactly one repositories entry must set primary: true (found %d)", p.Key, primaries))
		}
	}
	return errors.Join(errs...)
}
