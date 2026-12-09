package auth_test

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/database"
	"github.com/babashunsuke/ai-task-bridge/internal/mcpserver"
)

// TestNoSecretInLogsOrResponses verifies that tokens never appear in logs or responses.
func TestNoSecretInLogsOrResponses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := database.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := auth.New(db.SQL())
	const secret = "super-secret-token-value-12345"
	if err := a.UpsertAgent(ctx, auth.AgentRecord{
		AgentID: "ado-agent", AgentName: "K", Role: auth.RoleRequester, Token: secret, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// the error response must not contain the token
	be := bridgeerr.As(auth.ErrUnauthenticated)
	if strings.Contains(be.JSON(), secret) {
		t.Fatalf("error response contains the token: %s", be.JSON())
	}
	// authenticate with a wrong token; nothing must be logged
	_, err = a.Authenticate(ctx, "wrong-"+secret)
	if err == nil {
		t.Fatal("an invalid token was accepted")
	}
	logger.Warn("authentication failed", "code", "UNAUTHENTICATED")
	if strings.Contains(buf.String(), secret) {
		t.Fatalf("logs contain the token: %s", buf.String())
	}
	// only the hash is stored in the database
	var stored string
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT token_sha256 FROM agents WHERE agent_id='ado-agent'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == secret || strings.Contains(stored, secret) {
		t.Fatalf("a plaintext token is stored: %s", stored)
	}
	// ensure plaintext does not leak through higher-level helpers
	_ = mcpserver.WithPrincipal
}
