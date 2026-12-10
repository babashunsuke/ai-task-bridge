package app_test

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babashunsuke/ai-task-bridge/internal/app"
	"github.com/babashunsuke/ai-task-bridge/internal/config"
)

// testConfig returns a configuration whose Gitea integration is enabled but
// whose credential is unavailable, as is the case for an admin CLI run
// outside systemd.
func testConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	yaml := `
server: { listen: "127.0.0.1:18195" }
database: { path: "` + filepath.Join(dir, "b.db") + `" }
storage: { root: "` + filepath.Join(dir, "ex") + `" }
gitea: { enabled: true, url: "http://gitea.invalid:3000", token_credential: "nonexistent_token" }
projects:
  - key: p
    repositories:
      - { owner: o, repo: r, primary: true }
log: { level: error, format: text }
`
	p := filepath.Join(dir, "config.yaml")
	if err := writeFileErr(p, yaml); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return cfg
}

// TestBuildRequiresGiteaToken documents the server behaviour: with
// gitea.enabled=true and no credential, Build fails so the unit reports a
// clear error instead of silently running without issue mirroring.
func TestBuildRequiresGiteaToken(t *testing.T) {
	cfg := testConfig(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := app.Build(context.Background(), cfg, logger)
	if err == nil {
		a.Close()
		t.Fatal("Build should fail when the Gitea token cannot be resolved")
	}
	if !strings.Contains(err.Error(), "Gitea token") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestBuildWithSkipGitea verifies that a database-only caller (the admin CLI)
// can start without the Gitea credential.
func TestBuildWithSkipGitea(t *testing.T) {
	cfg := testConfig(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := app.BuildWithOptions(context.Background(), cfg, logger, app.Options{SkipGitea: true})
	if err != nil {
		t.Fatalf("BuildWithOptions(SkipGitea) should succeed: %v", err)
	}
	defer a.Close()
	if a.Syncer == nil {
		t.Fatal("Syncer should exist (disabled) so the outbox stays consistent")
	}
	if a.Syncer.Enabled() {
		t.Fatal("Gitea syncing should be disabled")
	}
	if a.GiteaClient != nil {
		t.Fatal("GiteaClient should be nil when skipped")
	}
}
