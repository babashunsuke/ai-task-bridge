package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testConfig = `
server: { listen: "127.0.0.1:18191" }
database: { path: "%DB%" }
storage: { root: "%EX%" }
gitea: { enabled: false, url: "http://gitea.example.internal:3000", token_credential: "gitea_token" }
projects:
  - key: p
    repositories:
      - { owner: o, repo: r, primary: true }
log: { level: error, format: text }
`

// writeConfig renders the test config into a temporary file.
func writeConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfg := strings.NewReplacer("%DB%", filepath.Join(dir, "b.db"), "%EX%", filepath.Join(dir, "ex")).
		Replace(testConfig)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestGiteaTokenRequiresRoot verifies that token management refuses to run unprivileged.
func TestGiteaTokenRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; the non-root path cannot be exercised")
	}
	cfgPath := writeConfig(t)
	for _, sub := range []string{"set", "check", "remove"} {
		err := run([]string{"--config", cfgPath, "gitea", "token", sub})
		if err == nil {
			t.Fatalf("gitea token %s should fail without root", sub)
		}
		if !strings.Contains(err.Error(), "root") {
			t.Fatalf("gitea token %s: unexpected error: %v", sub, err)
		}
	}
}

// TestGiteaTokenUsage verifies the argument handling of the token subcommand.
func TestGiteaTokenUsage(t *testing.T) {
	cfgPath := writeConfig(t)
	err := run([]string{"--config", cfgPath, "gitea", "token"})
	if err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("expected a usage error, got %v", err)
	}
	err = run([]string{"--config", cfgPath, "gitea", "token", "bogus"})
	if err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("expected a usage error for an unknown subcommand, got %v", err)
	}
}

// TestUnknownCommand verifies that an unknown command reports the usage text.
func TestUnknownCommand(t *testing.T) {
	err := run([]string{"nosuchcommand"})
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("expected an unknown-command error, got %v", err)
	}
}

// TestReorderFlags verifies that flags may appear after positional arguments.
func TestReorderFlags(t *testing.T) {
	got := reorderFlags([]string{"TASK-000001", "--reason", "why", "--dry-run"})
	want := []string{"--reason", "why", "--dry-run", "TASK-000001"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("reorderFlags = %v, want %v", got, want)
	}
}

// TestReorderFlagsEqualsForm verifies the --flag=value form is preserved.
func TestReorderFlagsEqualsForm(t *testing.T) {
	got := reorderFlags([]string{"arg", "--days=30"})
	want := []string{"--days=30", "arg"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("reorderFlags = %v, want %v", got, want)
	}
}
