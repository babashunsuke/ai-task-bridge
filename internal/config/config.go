// Package config は設定ファイル(YAML)の読み込みと検証を担当します。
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

// Config はサーバ全体の設定です。秘密情報は含めず、Credentials 名のみを保持します。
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
	Auth      AuthConfig      `yaml:"auth"`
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
	DefaultOwner        string `yaml:"default_owner"`
	SyncIntervalSeconds int    `yaml:"sync_interval_seconds"`
	MaxAttempts         int    `yaml:"max_attempts"`
	TimeoutSeconds      int    `yaml:"timeout_seconds"`
}

// ProjectConfig は「製品のまとまり」です。1つのプロジェクトは複数の
// リポジトリを持てます(Gitea の Issue 登録先)。
type ProjectConfig struct {
	Key          string             `yaml:"key"`
	Name         string             `yaml:"name"`
	Description  string             `yaml:"description"`
	Repositories []RepositoryConfig `yaml:"repositories"`
}

// RepositoryConfig は Gitea のリポジトリ1つを表します。
type RepositoryConfig struct {
	// Owner/Repo は Gitea のリポジトリを指定します(例: example-org / sample-product)。
	Owner string `yaml:"owner"`
	Repo  string `yaml:"repo"`
	// Primary は Issue の既定の登録先です。各プロジェクトに1つだけ指定します。
	Primary bool `yaml:"primary"`
	// TaskTypes を指定すると、その作業種別のタスクはこのリポジトリに登録されます。
	// 未指定のリポジトリは primary 指定時のみ既定先として使われます。
	TaskTypes []string `yaml:"task_types"`
	// Source は対象ソースの表記(表示用)。
	Source string `yaml:"source"`
}

// FullName は Gitea の "owner/repo" 表記を返します。
func (r RepositoryConfig) FullName() string {
	if r.Owner == "" || r.Repo == "" {
		return ""
	}
	return r.Owner + "/" + r.Repo
}

// RepositoryForTaskType は作業種別に該当するリポジトリを返します。
// 該当が無ければ primary を返します。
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

type RetentionConfig struct {
	TaskDays     int    `yaml:"task_days"`
	AuditDays    int    `yaml:"audit_days"`
	ArtifactDays int    `yaml:"artifact_days"`
	BackupDir    string `yaml:"backup_dir"`
}

type AuthConfig struct {
	// TokenFile はトークン→エージェント対応表(YAML)。DB の agents テーブルが正本。
	TokenFile string `yaml:"token_file"`
	// CredentialPrefix は systemd Credentials 名の接頭辞。
	CredentialPrefix string `yaml:"credential_prefix"`
	// CredentialsDir は systemd の $CREDENTIALS_DIRECTORY 相当。
	CredentialsDir string `yaml:"credentials_directory"`
}

type LimitsConfig struct {
	MaxTitleLen       int `yaml:"max_title_length"`
	MaxDescriptionLen int `yaml:"max_description_length"`
	MaxCommentLen     int `yaml:"max_comment_length"`
	DefaultPageSize   int `yaml:"default_page_size"`
	MaxPageSize       int `yaml:"max_page_size"`
}

// LeaseDuration はリース有効期間を返します。
func (c *Config) LeaseDuration() time.Duration {
	return time.Duration(c.Lease.DurationSeconds) * time.Second
}

// HeartbeatInterval は推奨ハートビート間隔を返します。
func (c *Config) HeartbeatInterval() time.Duration {
	return time.Duration(c.Lease.HeartbeatSeconds) * time.Second
}

// Project はキーからプロジェクト設定を引きます。
func (c *Config) Project(key string) (ProjectConfig, bool) {
	for _, p := range c.Projects {
		if p.Key == key {
			return p, true
		}
	}
	return ProjectConfig{}, false
}

// ProjectKeys は設定済みプロジェクトキー一覧を返します。
func (c *Config) ProjectKeys() []string {
	keys := make([]string, 0, len(c.Projects))
	for _, p := range c.Projects {
		keys = append(keys, p.Key)
	}
	return keys
}

// Load はファイルから設定を読み込み、既定値を補完し、検証します。
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("設定ファイルを読み込めません: %w", err)
	}
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("設定ファイルを解析できません: %w", err)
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
		c.Storage.MaxUploadBytes = 1 << 20 // 1MiB (MCP経由)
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
	if c.Retention.TaskDays == 0 {
		c.Retention.TaskDays = 365
	}
	if c.Retention.AuditDays == 0 {
		c.Retention.AuditDays = 365
	}
	if c.Retention.ArtifactDays == 0 {
		c.Retention.ArtifactDays = 180
	}
	if c.Retention.BackupDir == "" {
		c.Retention.BackupDir = "/var/backups/ai-task-bridge"
	}
	if c.Auth.CredentialPrefix == "" {
		c.Auth.CredentialPrefix = "ai-task-bridge-"
	}
	if c.Auth.CredentialsDir == "" {
		if d := os.Getenv("CREDENTIALS_DIRECTORY"); d != "" {
			c.Auth.CredentialsDir = d
		} else {
			c.Auth.CredentialsDir = "/etc/credstore"
		}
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

// Validate は設定の整合性を検証します。
func (c *Config) Validate() error {
	var errs []error
	if c.Server.Listen == "" {
		errs = append(errs, errors.New("server.listen は必須です"))
	}
	if !strings.HasPrefix(c.Server.MCPPath, "/") {
		errs = append(errs, errors.New("server.mcp_path は / で始まる必要があります"))
	}
	if c.Database.Path == "" {
		errs = append(errs, errors.New("database.path は必須です"))
	}
	if !filepath.IsAbs(c.Storage.Root) {
		errs = append(errs, errors.New("storage.root は絶対パスである必要があります"))
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("log.level が不正です: %q", c.Log.Level))
	}
	switch c.Log.Format {
	case "json", "text":
	default:
		errs = append(errs, fmt.Errorf("log.format が不正です: %q", c.Log.Format))
	}
	if c.Gitea.Enabled && c.Gitea.URL == "" {
		errs = append(errs, errors.New("gitea.enabled=true の場合 gitea.url は必須です"))
	}
	seen := map[string]bool{}
	for _, p := range c.Projects {
		if p.Key == "" {
			errs = append(errs, errors.New("projects[].key は必須です"))
			continue
		}
		if seen[p.Key] {
			errs = append(errs, fmt.Errorf("projects のキーが重複しています: %s", p.Key))
		}
		seen[p.Key] = true
		if len(p.Repositories) == 0 && c.Gitea.Enabled {
			errs = append(errs, fmt.Errorf("project %s: repositories を1件以上指定してください", p.Key))
		}
		primaries := 0
		repoSeen := map[string]bool{}
		for i, r := range p.Repositories {
			if r.Owner == "" || r.Repo == "" {
				errs = append(errs, fmt.Errorf("project %s: repositories[%d] に owner と repo が必要です", p.Key, i))
				continue
			}
			if repoSeen[r.FullName()] {
				errs = append(errs, fmt.Errorf("project %s: repositories が重複しています: %s", p.Key, r.FullName()))
			}
			repoSeen[r.FullName()] = true
			if r.Primary {
				primaries++
			}
		}
		if len(p.Repositories) > 0 && primaries != 1 {
			errs = append(errs, fmt.Errorf(
				"project %s: repositories のうち primary: true をちょうど1つ指定してください(現在 %d 個)", p.Key, primaries))
		}
	}
	return errors.Join(errs...)
}
