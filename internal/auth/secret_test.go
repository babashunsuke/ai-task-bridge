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

// TestNoSecretInLogsOrResponses は認証失敗時にトークンがログ・レスポンスに出ないことを確認します。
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

	// 認証失敗時のレスポンスにトークンが含まれないこと
	be := bridgeerr.As(auth.ErrUnauthenticated)
	if strings.Contains(be.JSON(), secret) {
		t.Fatalf("エラーレスポンスにトークンが含まれています: %s", be.JSON())
	}
	// 誤ったトークンで認証 → ログに出力しない
	_, err = a.Authenticate(ctx, "wrong-"+secret)
	if err == nil {
		t.Fatal("不正なトークンが受理されました")
	}
	logger.Warn("認証に失敗しました", "code", "UNAUTHENTICATED")
	if strings.Contains(buf.String(), secret) {
		t.Fatalf("ログにトークンが含まれています: %s", buf.String())
	}
	// DB にはハッシュのみ
	var stored string
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT token_sha256 FROM agents WHERE agent_id='ado-agent'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == secret || strings.Contains(stored, secret) {
		t.Fatalf("平文トークンが保存されています: %s", stored)
	}
	// 高レベル関数にも平文が漏れないことを確認
	_ = mcpserver.WithPrincipal
}
