// Package mcpserver defines the MCP tools and the HTTP handler.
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

// Deps are the dependencies used by the tool implementations.
type Deps struct {
	Authenticator *auth.Authenticator
	Service       TaskService
	Logger        *slog.Logger
	Limits        Limits
	ServerName    string
	ServerVersion string
}

// Limits bounds pagination and request size.
type Limits struct {
	DefaultPageSize int
	MaxPageSize     int
	// MaxRequestBodyBytes caps the MCP request body (0 uses the SDK default).
	MaxRequestBodyBytes int64
}

type principalKey struct{}

// WithPrincipal stores a Principal in the context.
func WithPrincipal(ctx context.Context, p *auth.Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom extracts the Principal from the context.
func PrincipalFrom(ctx context.Context) (*auth.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*auth.Principal)
	return p, ok
}

// NewServer creates the MCP server and registers every tool.
func NewServer(deps Deps) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    deps.ServerName,
		Version: deps.ServerVersion,
	}, &mcp.ServerOptions{
		Instructions: "AI Task Bridge: a broker for work requests, information exchange, and artifact hand-off between AI agents. " +
			"Task IDs look like TASK-000001. Do not pass agent_id as an argument; the server derives it from your token.",
		Logger: deps.Logger,
	})
	h := &handlers{deps: deps}
	registerTools(srv, h)
	return srv
}

// StreamableHandler returns the Streamable HTTP MCP handler (unauthenticated).
// Authentication is applied by wrapping it with AuthMiddleware.
func StreamableHandler(deps Deps) http.Handler {
	srv := NewServer(deps)
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{
			Logger:              deps.Logger,
			SessionTimeout:      30 * time.Minute,
			MaxRequestBodyBytes: deps.Limits.MaxRequestBodyBytes,
		})
}

// extractToken extracts the token from Authorization: Bearer or X-API-Key.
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

// AuthMiddleware authenticates the request and puts the Principal in the context.
func AuthMiddleware(a *auth.Authenticator, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := extractToken(r)
		p, err := a.Authenticate(r.Context(), token)
		if err != nil {
			// Never log the token itself.
			be := bridgeerr.As(err)
			logger.Warn("authentication failed", "remote_addr", r.RemoteAddr,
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

// currentPrincipal returns the authenticated Principal.
func (h *handlers) currentPrincipal(ctx context.Context) (*auth.Principal, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok || p == nil {
		return nil, bridgeerr.New(bridgeerr.CodeUnauthenticated, false, "not authenticated")
	}
	return p, nil
}

// toolError converts an error into an MCP tool error result.
func toolError(err error) (*mcp.CallToolResult, any, error) {
	be := bridgeerr.As(err)
	return &mcp.CallToolResult{
		IsError:           true,
		Content:           []mcp.Content{&mcp.TextContent{Text: be.JSON()}},
		StructuredContent: map[string]any{"error": be},
	}, nil, nil
}

// toolResult returns structured output and a JSON text block.
func toolResult(out any) (*mcp.CallToolResult, any, error) {
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return toolError(bridgeerr.As(err))
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}, out, nil
}

// resolvePage normalises limit and offset.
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

// nextOffset returns the offset of the next page.
func nextOffset(offset, limit, total int) *int {
	n := offset + limit
	if n >= total {
		return nil
	}
	return &n
}

var errNotImplemented = errors.New("not implemented")
