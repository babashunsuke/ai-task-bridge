// Package model はタスク・結果・成果物などのドメイン型を定義します。
package model

import "time"

// SchemaVersion はデータ形式のバージョンです。
const SchemaVersion = 1

// Status はタスクの処理状態です。
type Status string

const (
	StatusQueued             Status = "queued"
	StatusClaimed            Status = "claimed"
	StatusRunning            Status = "running"
	StatusWaitingInformation Status = "waiting-information"
	StatusBlocked            Status = "blocked"
	StatusResultReady        Status = "result-ready"
	StatusReviewing          Status = "reviewing"
	StatusPublished          Status = "published"
	StatusCompleted          Status = "completed"
	StatusFailed             Status = "failed"
	StatusCancelled          Status = "cancelled"
)

// AllStatuses は有効な状態の一覧です。
var AllStatuses = []Status{
	StatusQueued, StatusClaimed, StatusRunning, StatusWaitingInformation,
	StatusBlocked, StatusResultReady, StatusReviewing, StatusPublished,
	StatusCompleted, StatusFailed, StatusCancelled,
}

// IsValid は状態文字列が有効かを返します。
func (s Status) IsValid() bool {
	for _, v := range AllStatuses {
		if v == s {
			return true
		}
	}
	return false
}

// IsTerminal は終端状態かを返します。
func (s Status) IsTerminal() bool {
	return s == StatusCompleted || s == StatusCancelled
}

// allowedTransitions は状態遷移グラフです。サーバ側で必ず検証します。
var allowedTransitions = map[Status][]Status{
	StatusQueued:             {StatusClaimed, StatusCancelled, StatusFailed},
	StatusClaimed:            {StatusRunning, StatusQueued, StatusCancelled, StatusWaitingInformation, StatusFailed},
	StatusRunning:            {StatusResultReady, StatusWaitingInformation, StatusBlocked, StatusFailed, StatusQueued, StatusCancelled},
	StatusWaitingInformation: {StatusClaimed, StatusRunning, StatusBlocked, StatusFailed, StatusCancelled},
	StatusBlocked:            {StatusQueued, StatusRunning, StatusCancelled, StatusFailed},
	StatusResultReady:        {StatusReviewing, StatusRunning, StatusFailed, StatusCancelled, StatusCompleted},
	StatusReviewing:          {StatusPublished, StatusRunning, StatusCompleted, StatusFailed, StatusCancelled},
	StatusPublished:          {StatusCompleted, StatusFailed, StatusCancelled},
	StatusFailed:             {StatusQueued},
	StatusCompleted:          {},
	StatusCancelled:          {},
}

// CanTransition は from→to の遷移可否を返します。
func CanTransition(from, to Status) bool {
	for _, s := range allowedTransitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Priority は優先度です。
type Priority string

const (
	PriorityLow    Priority = "low"
	PriorityNormal Priority = "normal"
	PriorityHigh   Priority = "high"
	PriorityUrgent Priority = "urgent"
)

// IsValid は優先度が有効かを返します。
func (p Priority) IsValid() bool {
	switch p {
	case PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent:
		return true
	}
	return false
}

// Source は元情報の識別情報です。
type Source struct {
	System       string `json:"system,omitempty"`
	Organization string `json:"organization,omitempty"`
	Project      string `json:"project,omitempty"`
	WorkItemID   string `json:"work_item_id,omitempty"`
	WorkItemType string `json:"work_item_type,omitempty"`
	Revision     string `json:"revision,omitempty"`
	SourceURL    string `json:"source_url,omitempty"`
}

// RelatedItem は関連ワークアイテムです。
type RelatedItem struct {
	ID       string   `json:"id"`
	Relation string   `json:"relation,omitempty"`
	Title    string   `json:"title,omitempty"`
	Body     string   `json:"body,omitempty"`
	Comments []string `json:"comments,omitempty"`
}

// Constraints は作業上の制約です。ワーカー側の実行環境でも強制される必要があります。
type Constraints struct {
	AllowSourceChanges    bool     `json:"allow_source_changes"`
	AllowProductionAccess bool     `json:"allow_production_access"`
	AllowNetworkTest      bool     `json:"allow_network_test"`
	AllowedHosts          []string `json:"allowed_hosts,omitempty"`
	TimeLimitMinutes      int      `json:"time_limit_minutes,omitempty"`
	Notes                 string   `json:"notes,omitempty"`
}

// Task はタスク本体です。
type Task struct {
	SchemaVersion      int           `json:"schema_version"`
	TaskID             string        `json:"task_id"`
	IdempotencyKey     string        `json:"idempotency_key,omitempty"`
	Project            string        `json:"project"`
	TaskType           string        `json:"task_type"`
	Title              string        `json:"title"`
	Description        string        `json:"description"`
	Priority           Priority      `json:"priority"`
	Status             Status        `json:"status"`
	Requester          string        `json:"requester"`
	AssignedAgent      string        `json:"assigned_agent,omitempty"`
	Source             Source        `json:"source"`
	RelatedItems       []RelatedItem `json:"related_items,omitempty"`
	Repository         string        `json:"repository,omitempty"`
	GitRef             string        `json:"git_ref,omitempty"`
	GitCommit          string        `json:"git_commit,omitempty"`
	RequestedActions   []string      `json:"requested_actions,omitempty"`
	Constraints        Constraints   `json:"constraints"`
	AcceptanceCriteria []string      `json:"acceptance_criteria,omitempty"`
	Attempt            int           `json:"attempt"`
	LeaseID            string        `json:"lease_id,omitempty"`
	LeaseExpiresAt     *time.Time    `json:"lease_expires_at,omitempty"`
	Progress           int           `json:"progress"`
	ProgressNote       string        `json:"progress_note,omitempty"`
	BlockReason        string        `json:"block_reason,omitempty"`
	FailReason         string        `json:"fail_reason,omitempty"`
	GiteaOwner         string        `json:"gitea_owner,omitempty"`
	GiteaRepo          string        `json:"gitea_repo,omitempty"`
	GiteaIssueNumber   *int          `json:"gitea_issue_number,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
	CompletedAt        *time.Time    `json:"completed_at,omitempty"`

	// 集計値(詳細取得時のみ)
	CommentCount  int `json:"comment_count,omitempty"`
	ArtifactCount int `json:"artifact_count,omitempty"`
}

// CommentKind はコメント種別です。
type CommentKind string

const (
	CommentKindComment      CommentKind = "comment"
	CommentKindInfoRequest  CommentKind = "information-request"
	CommentKindInfoProvided CommentKind = "information-provided"
	CommentKindProgress     CommentKind = "progress"
	CommentKindSystem       CommentKind = "system"
)

// Comment はタスクのコメント・情報要求です。
type Comment struct {
	ID                int64       `json:"id"`
	TaskID            string      `json:"task_id"`
	Author            string      `json:"author"`
	AuthorName        string      `json:"author_name,omitempty"`
	Kind              CommentKind `json:"kind"`
	Body              string      `json:"body"`
	RelatedWorkItemID string      `json:"related_work_item_id,omitempty"`
	Reason            string      `json:"reason,omitempty"`
	Answered          bool        `json:"answered"`
	CreatedAt         time.Time   `json:"created_at"`
}

// ReproStatus は BUG 再現結果です。タスク処理の成否とは独立に管理します。
type ReproStatus string

const (
	ReproReproduced    ReproStatus = "reproduced"
	ReproNotReproduced ReproStatus = "not-reproduced"
	ReproInconclusive  ReproStatus = "inconclusive"
	ReproNotTested     ReproStatus = "not-tested"
)

// IsValid は再現結果が有効かを返します。
func (r ReproStatus) IsValid() bool {
	switch r {
	case ReproReproduced, ReproNotReproduced, ReproInconclusive, ReproNotTested:
		return true
	}
	return false
}

// ReviewStatus は結果のレビュー状態です。
type ReviewStatus string

const (
	ReviewPending           ReviewStatus = "pending"
	ReviewApproved          ReviewStatus = "approved"
	ReviewRevisionRequested ReviewStatus = "revision-requested"
)

// TestCase は実施したテストの記録です。実施していないテストは Executed=false で保持します。
type TestCase struct {
	Name     string `json:"name"`
	Executed bool   `json:"executed"`
	Result   string `json:"result,omitempty"` // passed / failed / skipped / blocked
	Detail   string `json:"detail,omitempty"`
}

// ReproductionDetail は BUG 再現テストの詳細です(設計書 §12)。
type ReproductionDetail struct {
	Steps           []string   `json:"steps,omitempty"`
	Expected        string     `json:"expected,omitempty"`
	Actual          string     `json:"actual,omitempty"`
	ReproCount      int        `json:"reproduction_count,omitempty"`
	TestCases       []TestCase `json:"test_cases,omitempty"`
	Passed          int        `json:"passed,omitempty"`
	Failed          int        `json:"failed,omitempty"`
	CauseCandidates []string   `json:"cause_candidates,omitempty"`
	RelatedCode     []string   `json:"related_source_code,omitempty"`
	ProposedFix     string     `json:"proposed_fix,omitempty"`
	RemainingIssues []string   `json:"remaining_issues,omitempty"`
	NotExecuted     []string   `json:"not_executed_tests,omitempty"`
}

// Environment はテスト環境情報です。
type Environment struct {
	OS        string `json:"os,omitempty"`
	Software  string `json:"software_versions,omitempty"`
	GitCommit string `json:"git_commit,omitempty"`
	Host      string `json:"host,omitempty"`
	Notes     string `json:"notes,omitempty"`
}

// Fact は「AI の推測」か「テストで確認した事実」かを区別して記録します。
type Fact struct {
	Statement string `json:"statement"`
	Verified  bool   `json:"verified"`
	Evidence  string `json:"evidence,omitempty"`
}

// ResultPayload は構造化された作業結果です。
type ResultPayload struct {
	Summary        string              `json:"summary"`
	Environment    Environment         `json:"environment,omitempty"`
	TestsPerformed []TestCase          `json:"tests_performed,omitempty"`
	Reproduction   *ReproductionDetail `json:"reproduction,omitempty"`
	Facts          []Fact              `json:"facts,omitempty"`
	Assumptions    []Fact              `json:"assumptions,omitempty"`
	Artifacts      []string            `json:"artifacts,omitempty"`
	Extra          map[string]any      `json:"extra,omitempty"`
}

// Result はタスク結果です。
type Result struct {
	ID            int64         `json:"id"`
	TaskID        string        `json:"task_id"`
	Run           int           `json:"run"`
	SubmittedBy   string        `json:"submitted_by"`
	Summary       string        `json:"summary"`
	ReproStatus   ReproStatus   `json:"reproduction_status"`
	Payload       ResultPayload `json:"payload"`
	Markdown      string        `json:"markdown"`
	ReviewStatus  ReviewStatus  `json:"review_status"`
	ReviewComment string        `json:"review_comment,omitempty"`
	ReviewedBy    string        `json:"reviewed_by,omitempty"`
	ReviewedAt    *time.Time    `json:"reviewed_at,omitempty"`
	CreatedAt     time.Time     `json:"created_at"`
}

// Artifact は成果物メタデータです。
type Artifact struct {
	ID           string    `json:"artifact_id"`
	TaskID       string    `json:"task_id"`
	Run          int       `json:"run"`
	Category     string    `json:"category"`
	Filename     string    `json:"filename"`
	RelativePath string    `json:"relative_path"`
	SizeBytes    int64     `json:"size_bytes"`
	ContentType  string    `json:"content_type"`
	SHA256       string    `json:"sha256"`
	RegisteredBy string    `json:"registered_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// TaskRun は実行単位の履歴です。
type TaskRun struct {
	TaskID      string     `json:"task_id"`
	Run         int        `json:"run"`
	AgentID     string     `json:"agent_id"`
	LeaseID     string     `json:"lease_id"`
	StoragePath string     `json:"storage_path"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	Outcome     string     `json:"outcome,omitempty"`
}
