package auth_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/database"
)

func setup(t *testing.T) *auth.Authenticator {
	t.Helper()
	db, err := database.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := auth.New(db.SQL())
	err = a.UpsertAgent(context.Background(), auth.AgentRecord{
		AgentID: "kiro-windows", AgentName: "Kiro", Hostname: "win",
		Role: auth.RoleRequester, Token: "secret-token-1", Enabled: true,
		SupportedProjects: []string{"sample-product"},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = a.UpsertAgent(context.Background(), auth.AgentRecord{
		AgentID: "sample-worker-agent", AgentName: "SampleWorker", Role: auth.RoleWorker,
		Token: "secret-token-2", Enabled: true,
		SupportedProjects:  []string{"sample-product"},
		SupportedTaskTypes: []string{"bug-reproduction"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAuthenticateValidToken(t *testing.T) {
	a := setup(t)
	p, err := a.Authenticate(context.Background(), "secret-token-1")
	if err != nil {
		t.Fatal(err)
	}
	if p.AgentID != "kiro-windows" || p.Role != auth.RoleRequester {
		t.Fatalf("Principal が想定外です: %+v", p)
	}
	if !p.HasProject("sample-product") || p.HasProject("other") {
		t.Fatal("プロジェクト権限が不正です")
	}
}

func TestAuthenticateInvalidToken(t *testing.T) {
	a := setup(t)
	for _, tok := range []string{"", "wrong", "secret-token-1 ", "SECRET-TOKEN-1"} {
		if tok == "secret-token-1 " {
			// 前後空白は TrimSpace されるため有効になる
			if _, err := a.Authenticate(context.Background(), tok); err != nil {
				t.Fatalf("前後空白は許容されるべきです: %v", err)
			}
			continue
		}
		_, err := a.Authenticate(context.Background(), tok)
		if err == nil {
			t.Fatalf("不正なトークン %q が受理されました", tok)
		}
		if be := bridgeerr.As(err); be.Code != bridgeerr.CodeUnauthenticated {
			t.Fatalf("エラーコードが想定外です: %s", be.Code)
		}
	}
}

func TestTokenIsHashed(t *testing.T) {
	a := setup(t)
	// 平文トークンが保存されていないことを確認する(エクスポートはできないため ListAgents で確認)
	agents, err := a.ListAgents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, ag := range agents {
		if ag.TokenSHA256 != "" {
			t.Fatalf("ListAgents にトークンハッシュが含まれています: %s", ag.TokenSHA256)
		}
	}
	if h := auth.HashToken("secret-token-1"); h == "secret-token-1" || len(h) != 64 {
		t.Fatalf("ハッシュが想定外です: %s", h)
	}
}

func TestDisabledAgentRejected(t *testing.T) {
	a := setup(t)
	if err := a.DisableAgent(context.Background(), "sample-worker-agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(context.Background(), "secret-token-2"); err == nil {
		t.Fatal("無効化済みエージェントが受理されました")
	}
}

func TestRolePermissions(t *testing.T) {
	cases := []struct {
		role auth.Role
		perm auth.Permission
		want bool
	}{
		{auth.RoleRequester, auth.PermSubmitTask, true},
		{auth.RoleRequester, auth.PermWorkTask, false},
		{auth.RoleWorker, auth.PermWorkTask, true},
		{auth.RoleWorker, auth.PermSubmitTask, false},
		{auth.RoleWorker, auth.PermReviewResult, false},
		{auth.RoleObserver, auth.PermReadTask, true},
		{auth.RoleObserver, auth.PermSubmitTask, false},
		{auth.RoleObserver, auth.PermComment, false},
		{auth.RoleAdmin, auth.PermWorkTask, true},
		{auth.RoleAdmin, auth.PermAdmin, true},
	}
	for _, c := range cases {
		if got := auth.Can(c.role, c.perm); got != c.want {
			t.Fatalf("%s の %s が %v でした", c.role, c.perm, got)
		}
	}
}

func TestCheckProject(t *testing.T) {
	p := &auth.Principal{AgentID: "w", Role: auth.RoleWorker, SupportedProjects: []string{"a"}}
	if err := auth.CheckProject(p, "b"); err == nil {
		t.Fatal("権限外プロジェクトが許可されました")
	}
	if err := auth.CheckProject(p, "a"); err != nil {
		t.Fatalf("権限内プロジェクトが拒否されました: %v", err)
	}
}
