// Package auth handles client authentication and authorization.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
)

// Role is the client role.
type Role string

const (
	RoleRequester Role = "requester"
	RoleWorker    Role = "worker"
	RoleObserver  Role = "observer"
	RoleAdmin     Role = "admin"
)

// IsValid reports whether the role is valid.
func (r Role) IsValid() bool {
	switch r {
	case RoleRequester, RoleWorker, RoleObserver, RoleAdmin:
		return true
	}
	return false
}

// Principal is an authenticated client. The server derives agent_id; clients cannot set it.
type Principal struct {
	AgentID            string   `json:"agent_id"`
	AgentName          string   `json:"agent_name"`
	Hostname           string   `json:"hostname"`
	Role               Role     `json:"role"`
	Capabilities       []string `json:"capabilities"`
	SupportedProjects  []string `json:"supported_projects"`
	SupportedTaskTypes []string `json:"supported_task_types"`
	TokenSHA256        string   `json:"-"`
}

// HasProject reports whether the principal may access the project. An empty list means all.
func (p *Principal) HasProject(project string) bool {
	if len(p.SupportedProjects) == 0 || p.Role == RoleAdmin {
		return true
	}
	for _, v := range p.SupportedProjects {
		if v == project || v == "*" {
			return true
		}
	}
	return false
}

// HasTaskType reports whether the principal supports the task type.
func (p *Principal) HasTaskType(taskType string) bool {
	if len(p.SupportedTaskTypes) == 0 || p.Role == RoleAdmin {
		return true
	}
	for _, v := range p.SupportedTaskTypes {
		if v == taskType || v == "*" {
			return true
		}
	}
	return false
}

// Authenticator resolves a Principal from a token.
type Authenticator struct {
	db *sql.DB
}

// New creates an Authenticator.
func New(db *sql.DB) *Authenticator {
	return &Authenticator{db: db}
}

// HashToken returns the SHA-256 (hex) of a token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ErrUnauthenticated indicates failed authentication.
var ErrUnauthenticated = bridgeerr.New(bridgeerr.CodeUnauthenticated, false,
	"missing or invalid credentials").
	WithDetails("hint", "send Authorization: Bearer <token> or X-API-Key")

// Authenticate verifies a token and returns the Principal.
func (a *Authenticator) Authenticate(ctx context.Context, token string) (*Principal, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrUnauthenticated
	}
	sum := HashToken(token)
	var p Principal
	var role string
	var enabled int
	var caps, projects, types string
	err := a.db.QueryRowContext(ctx, `SELECT agent_id, agent_name, hostname, role,
		capabilities_json, supported_projects_json, supported_task_types_json,
		token_sha256, enabled FROM agents WHERE token_sha256 = ?`, sum).
		Scan(&p.AgentID, &p.AgentName, &p.Hostname, &role, &caps, &projects, &types, &p.TokenSHA256, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	// The database lookup matched; still compare in constant time as a safeguard.
	if subtle.ConstantTimeCompare([]byte(p.TokenSHA256), []byte(sum)) != 1 {
		return nil, ErrUnauthenticated
	}
	if enabled == 0 {
		return nil, bridgeerr.New(bridgeerr.CodeForbidden, false, "this client is disabled")
	}
	p.Role = Role(role)
	if !p.Role.IsValid() {
		return nil, bridgeerr.New(bridgeerr.CodeForbidden, false, "invalid role: %s", role)
	}
	p.Capabilities = decodeList(caps)
	p.SupportedProjects = decodeList(projects)
	p.SupportedTaskTypes = decodeList(types)
	return &p, nil
}

func decodeList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" || raw == "null" {
		return nil
	}
	raw = strings.TrimPrefix(raw, "[")
	raw = strings.TrimSuffix(raw, "]")
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		v := strings.Trim(strings.TrimSpace(p), `"`)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// AgentRecord is the data used to register an agent.
type AgentRecord struct {
	AgentID            string
	AgentName          string
	Hostname           string
	Role               Role
	Capabilities       []string
	SupportedProjects  []string
	SupportedTaskTypes []string
	Token              string // plaintext; hashed before storage
	Enabled            bool
}

// UpsertAgent registers or updates an agent. An empty token keeps the existing one.
func (a *Authenticator) UpsertAgent(ctx context.Context, r AgentRecord) error {
	if r.AgentID == "" {
		return bridgeerr.Invalid("agent_id is required")
	}
	if !r.Role.IsValid() {
		return bridgeerr.Invalid("invalid role: %s", r.Role)
	}
	if r.Token == "" {
		return bridgeerr.Invalid("token is required")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	_, err := a.db.ExecContext(ctx, `INSERT INTO agents
		(agent_id, agent_name, hostname, role, capabilities_json, supported_projects_json,
		 supported_task_types_json, token_sha256, enabled, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(agent_id) DO UPDATE SET agent_name=excluded.agent_name,
		 hostname=excluded.hostname, role=excluded.role,
		 capabilities_json=excluded.capabilities_json,
		 supported_projects_json=excluded.supported_projects_json,
		 supported_task_types_json=excluded.supported_task_types_json,
		 token_sha256=excluded.token_sha256, enabled=excluded.enabled,
		 updated_at=excluded.updated_at`,
		r.AgentID, r.AgentName, r.Hostname, string(r.Role),
		toJSONList(r.Capabilities), toJSONList(r.SupportedProjects), toJSONList(r.SupportedTaskTypes),
		HashToken(r.Token), enabled, now, now)
	return err
}

func toJSONList(v []string) string {
	if len(v) == 0 {
		return "[]"
	}
	var b strings.Builder
	b.WriteString("[")
	for i, s := range v {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"` + strings.ReplaceAll(s, `"`, "") + `"`)
	}
	b.WriteString("]")
	return b.String()
}

// ListAgents returns registered agents without tokens.
func (a *Authenticator) ListAgents(ctx context.Context) ([]*Principal, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT agent_id, agent_name, hostname, role,
		capabilities_json, supported_projects_json, supported_task_types_json, enabled
		FROM agents ORDER BY agent_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Principal
	for rows.Next() {
		var p Principal
		var role, caps, projects, types string
		var enabled int
		if err := rows.Scan(&p.AgentID, &p.AgentName, &p.Hostname, &role,
			&caps, &projects, &types, &enabled); err != nil {
			return nil, err
		}
		p.Role = Role(role)
		p.Capabilities = decodeList(caps)
		p.SupportedProjects = decodeList(projects)
		p.SupportedTaskTypes = decodeList(types)
		out = append(out, &p)
	}
	return out, rows.Err()
}

// DisableAgent disables an agent.
func (a *Authenticator) DisableAgent(ctx context.Context, agentID string) error {
	res, err := a.db.ExecContext(ctx, `UPDATE agents SET enabled = 0, updated_at = ? WHERE agent_id = ?`,
		time.Now().UTC().Format(time.RFC3339), agentID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return bridgeerr.NotFound("agent not found: %s", agentID)
	}
	return nil
}
