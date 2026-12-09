package auth

import "github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"

// Permission はツール単位の権限です。
type Permission string

// ツールが要求する権限。ロールごとに許可集合を定義します。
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

// rolePermissions はロールごとの許可権限です。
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

// Can はロールが権限を持つかを返します。
func Can(r Role, p Permission) bool {
	m, ok := rolePermissions[r]
	if !ok {
		return false
	}
	return m[p]
}

// Check は権限がなければ FORBIDDEN エラーを返します。
func Check(r Role, p Permission, toolName string) error {
	if Can(r, p) {
		return nil
	}
	return bridgeerr.New(bridgeerr.CodeForbidden, false,
		"ロール %s は %s を実行できません", r, toolName).
		WithDetails("role", r, "tool", toolName, "required", string(p))
}

// CheckProject はプロジェクト権限を検証します。
func CheckProject(p *Principal, project string) error {
	if p.HasProject(project) {
		return nil
	}
	return bridgeerr.New(bridgeerr.CodeProjectNotAllowed, false,
		"プロジェクト %s へのアクセス権限がありません", project).
		WithDetails("project", project, "allowed", p.SupportedProjects)
}
