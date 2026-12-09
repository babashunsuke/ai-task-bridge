package auth

import "github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"

// Permission is a per-tool permission.
type Permission string

// Permissions required by tools. Each role has its own allow set.
const (
	PermSubmitTask       Permission = "submit_task"
	PermReadTask         Permission = "read_task"
	PermCancelTask       Permission = "cancel_task"
	PermRetryTask        Permission = "retry_task"
	PermWorkTask         Permission = "work_task" // claim/start/heartbeat/progress/block/fail/release
	PermComment          Permission = "comment"
	PermRequestInfo      Permission = "request_information"
	PermProvideInfo      Permission = "provide_information"
	PermSubmitResult     Permission = "submit_result"
	PermRegisterArtifact Permission = "register_artifact"
	PermReadArtifact     Permission = "read_artifact"
	PermReviewResult     Permission = "review_result"
	PermAcknowledge      Permission = "acknowledge_result"
	PermAdmin            Permission = "admin"
)

// rolePermissions maps roles to allowed permissions.
var rolePermissions = map[Role]map[Permission]bool{
	RoleRequester: {
		PermSubmitTask: true, PermReadTask: true, PermCancelTask: true, PermRetryTask: true,
		PermComment: true, PermProvideInfo: true, PermRegisterArtifact: true,
		PermReadArtifact: true, PermReviewResult: true, PermAcknowledge: true,
	},
	RoleWorker: {
		PermReadTask: true, PermWorkTask: true, PermComment: true, PermRequestInfo: true,
		PermSubmitResult: true, PermRegisterArtifact: true, PermReadArtifact: true,
	},
	RoleObserver: {
		PermReadTask: true, PermReadArtifact: true,
	},
	RoleAdmin: {
		PermSubmitTask: true, PermReadTask: true, PermCancelTask: true, PermRetryTask: true,
		PermWorkTask: true, PermComment: true, PermRequestInfo: true, PermProvideInfo: true,
		PermSubmitResult: true, PermRegisterArtifact: true, PermReadArtifact: true,
		PermReviewResult: true, PermAcknowledge: true, PermAdmin: true,
	},
}

// Can reports whether a role has a permission.
func Can(r Role, p Permission) bool {
	m, ok := rolePermissions[r]
	if !ok {
		return false
	}
	return m[p]
}

// Check returns a FORBIDDEN error when the permission is missing.
func Check(r Role, p Permission, toolName string) error {
	if Can(r, p) {
		return nil
	}
	return bridgeerr.New(bridgeerr.CodeForbidden, false,
		"role %s cannot perform %s", r, toolName).
		WithDetails("role", r, "tool", toolName, "required", string(p))
}

// CheckProject verifies project access.
func CheckProject(p *Principal, project string) error {
	if p.HasProject(project) {
		return nil
	}
	return bridgeerr.New(bridgeerr.CodeProjectNotAllowed, false,
		"no access to project %s", project).
		WithDetails("project", project, "allowed", p.SupportedProjects)
}
