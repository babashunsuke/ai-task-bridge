// Package mcpserver は MCP ツール定義と HTTP ハンドラを提供します。
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
)

// Deps はツール実装が利用する依存です。
type Deps struct {
	Authenticator *auth.Authenticator
	Service       TaskService
	Logger        *slog.Logger
	Limits        Limits
	ServerName    string
	ServerVersion string
}

// Limits はページネーション等の上限です。
type Limits struct {
	DefaultPageSize int
	MaxPageSize     int
	// MaxRequestBodyBytes は MCP のリクエスト本文の上限です(0 なら SDK 既定)。
	MaxRequestBodyBytes int64
}

type principalKey struct{}

// WithPrincipal はコンテキストに Principal を格納します。
func WithPrincipal(ctx context.Context, p *auth.Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom はコンテキストから Principal を取り出します。
func PrincipalFrom(ctx context.Context) (*auth.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*auth.Principal)
	return p, ok
}

// NewServer は MCP サーバを生成し、全ツールを登録します。
func NewServer(deps Deps) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    deps.ServerName,
		Version: deps.ServerVersion,
	}, &mcp.ServerOptions{
		Instructions: "AI Task Bridge: AI エージェント間の作業依頼・情報交換・成果物受け渡しの窓口です。" +
			"タスクIDは TASK-000001 形式です。引数 agent_id は指定できません(トークンからサーバ側で確定します)。",
		Logger: deps.Logger,
	})
	h := &handlers{deps: deps}
	registerTools(srv, h)
	return srv
}

// StreamableHandler は Streamable HTTP の MCP ハンドラを返します(認証なし)。
// 認証は AuthMiddleware で外側にかけます。
func StreamableHandler(deps Deps) http.Handler {
	srv := NewServer(deps)
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{
			Logger:              deps.Logger,
			SessionTimeout:      30 * time.Minute,
			MaxRequestBodyBytes: deps.Limits.MaxRequestBodyBytes,
		})
}

// extractToken は Authorization: Bearer / X-API-Key からトークンを取り出します。
func extractToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		parts := strings.SplitN(h, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
	}
	if k := r.Header.Get("X-API-Key"); k != "" {
		return strings.TrimSpace(k)
	}
	return ""
}

// AuthMiddleware は Bearer / X-API-Key 認証を行い、Principal をコンテキストに載せます。
func AuthMiddleware(a *auth.Authenticator, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := extractToken(r)
		p, err := a.Authenticate(r.Context(), token)
		if err != nil {
			// トークンそのものはログに出さない。
			be := bridgeerr.As(err)
			logger.Warn("認証に失敗しました", "remote_addr", r.RemoteAddr,
				"code", string(be.Code))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(be.HTTPStatus())
			fmt.Fprint(w, be.JSON())
			return
		}
		ctx := WithPrincipal(r.Context(), p)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// currentPrincipal はハンドラ内で Principal を取得します。
func (h *handlers) currentPrincipal(ctx context.Context) (*auth.Principal, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok || p == nil {
		return nil, bridgeerr.New(bridgeerr.CodeUnauthenticated, false, "認証されていません")
	}
	return p, nil
}

// toolError はエラーを MCP のツールエラー結果に変換します。
func toolError(err error) (*mcp.CallToolResult, any, error) {
	be := bridgeerr.As(err)
	return &mcp.CallToolResult{
		IsError:           true,
		Content:           []mcp.Content{&mcp.TextContent{Text: be.JSON()}},
		StructuredContent: map[string]any{"error": be},
	}, nil, nil
}

// toolResult は構造化出力とJSONテキストを返します。
func toolResult(out any) (*mcp.CallToolResult, any, error) {
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return toolError(bridgeerr.As(err))
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}, out, nil
}

// resolvePage は limit/offset を正規化します。
func (h *handlers) resolvePage(limit, offset int) (int, int) {
	d := h.deps.Limits.DefaultPageSize
	if d <= 0 {
		d = 50
	}
	max := h.deps.Limits.MaxPageSize
	if max <= 0 {
		max = 200
	}
	if limit <= 0 {
		limit = d
	}
	if limit > max {
		limit = max
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// nextOffset は次ページのオフセットを返します。
func nextOffset(offset, limit, total int) *int {
	n := offset + limit
	if n >= total {
		return nil
	}
	return &n
}

var errNotImplemented = errors.New("not implemented")
