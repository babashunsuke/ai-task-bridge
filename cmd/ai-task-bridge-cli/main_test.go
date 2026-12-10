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
		err := run([]string{"--config", cfgPath, "gitea-token", sub})
		if err == nil {
			t.Fatalf("gitea-token %s should fail without root", sub)
		}
		if !strings.Contains(err.Error(), "root") {
			t.Fatalf("gitea-token %s: unexpected error: %v", sub, err)
		}
	}
}

// TestGiteaTokenUsage verifies the argument handling of the token subcommand.
func TestGiteaTokenUsage(t *testing.T) {
	cfgPath := writeConfig(t)
	err := run([]string{"--config", cfgPath, "gitea-token"})
	if err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("expected a usage error, got %v", err)
	}
	err = run([]string{"--config", cfgPath, "gitea-token", "bogus"})
	if err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("expected a usage error for an unknown subcommand, got %v", err)
	}
}

// TestCheckUnitCredentials verifies that a leading "-" on
// LoadCredentialEncrypted= is reported, because systemd treats it as part of
// the credential name and refuses to start the unit.
func TestCheckUnitCredentials(t *testing.T) {
	const want = "gitea_token"

	tests := []struct {
		name    string
		content string
		warn    bool
	}{
		{"leading dash is reported", "LoadCredentialEncrypted=-gitea_token:/etc/credstore.encrypted/gitea_token\n", true},
		{"plain LoadCredentialEncrypted is accepted", "LoadCredentialEncrypted=gitea_token:/etc/credstore.encrypted/gitea_token\n", false},
		{"ImportCredential is accepted", "ImportCredential=gitea_token\n", false},
		{"other credentials are ignored", "LoadCredentialEncrypted=-other:/etc/credstore.encrypted/other\n", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "ai-task-bridge.service")
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got := unitCredentialWarning(p, want)
			if got != tc.warn {
				t.Fatalf("warn = %v, want %v", got, tc.warn)
			}
		})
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

// giteaEnabledConfig enables Gitea with a credential name that does not exist,
// which is what the admin CLI sees outside systemd (no CREDENTIALS_DIRECTORY).
func giteaEnabledConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfg := `
server: { listen: "127.0.0.1:18193" }
database: { path: "` + filepath.Join(dir, "b.db") + `" }
storage: { root: "` + filepath.Join(dir, "ex") + `" }
gitea: { enabled: true, url: "http://gitea.invalid:3000", token_credential: "absent_token" }
projects:
  - key: p
    repositories:
      - { owner: o, repo: r, primary: true }
log: { level: error, format: text }
`
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestGiteaStatusDoesNotNeedToken verifies that outbox-only subcommands work
// without the Gitea credential. Earlier versions called app.Build for every
// subcommand, so `gitea status` failed outside systemd.
func TestGiteaStatusDoesNotNeedToken(t *testing.T) {
	cfgPath := giteaEnabledConfig(t)
	if err := run([]string{"--config", cfgPath, "db", "migrate"}); err != nil {
		t.Fatalf("db migrate: %v", err)
	}
	for _, sub := range []string{"status", "resync"} {
		if err := run([]string{"--config", cfgPath, "gitea", sub}); err != nil {
			t.Fatalf("gitea %s must not require the token: %v", sub, err)
		}
	}
}

// TestGiteaPingNeedsToken verifies that the live-connection subcommand still
// requires the credential.
func TestGiteaPingNeedsToken(t *testing.T) {
	cfgPath := giteaEnabledConfig(t)
	err := run([]string{"--config", cfgPath, "db", "migrate"})
	if err != nil {
		t.Fatalf("db migrate: %v", err)
	}
	err = run([]string{"--config", cfgPath, "gitea", "ping"})
	if err == nil || !strings.Contains(err.Error(), "Gitea token") {
		t.Fatalf("gitea ping should require the token, got %v", err)
	}
}

// TestGiteaUnknownSubcommand verifies usage handling for the gitea command.
func TestGiteaUnknownSubcommand(t *testing.T) {
	cfgPath := giteaEnabledConfig(t)
	err := run([]string{"--config", cfgPath, "gitea", "bogus"})
	if err == nil || !strings.Contains(err.Error(), "unknown subcommand") {
		t.Fatalf("expected an unknown-subcommand error, got %v", err)
	}
}
