package mcpserver

import (
	"context"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// TaskService is the business logic required by the MCP tools.
type TaskService interface {
	CreateTask(ctx context.Context, p task.CreateTaskParams) (*model.Task, bool, error)
	GetTask(ctx context.Context, taskID string) (*model.Task, error)
	GetTaskDetail(ctx context.Context, taskID string) (*task.TaskDetail, error)
	ListTasks(ctx context.Context, f task.ListFilter) ([]*model.Task, int, error)
	FindTasks(ctx context.Context, f task.SearchFilter) ([]*model.Task, int, error)
	CancelTask(ctx context.Context, taskID, actor, reason string) (*model.Task, error)
	RetryTask(ctx context.Context, taskID, actor, reason string) (*model.Task, error)

	ClaimTask(ctx context.Context, p task.ClaimParams) (*task.ClaimResult, error)
	ClaimNextTask(ctx context.Context, p task.ClaimNextParams) (*task.ClaimResult, error)
	StartTask(ctx context.Context, taskID, leaseID, agentID string) (*model.Task, string, error)
	ReleaseTask(ctx context.Context, taskID, leaseID, agentID, reason string) (*model.Task, error)
	Heartbeat(ctx context.Context, taskID, leaseID, agentID string) (time.Time, error)
	UpdateProgress(ctx context.Context, taskID, leaseID, agentID string, percent int, note string, maxNote int) (*model.Task, error)
	BlockTask(ctx context.Context, taskID, leaseID, agentID, reason string) (*model.Task, error)
	FailTask(ctx context.Context, taskID, leaseID, agentID, reason string, retry bool) (*model.Task, error)

	AddComment(ctx context.Context, taskID, author, authorName, body string) (*model.Comment, error)
	ListComments(ctx context.Context, taskID string, kinds []model.CommentKind, onlyUnanswered bool, limit, offset int) ([]*model.Comment, int, error)
	RequestInformation(ctx context.Context, p task.RequestInformationParams) (*model.Comment, error)
	ListInformationRequests(ctx context.Context, taskID string, unanswered bool, limit, offset int) ([]*model.Comment, int, error)
	ProvideInformation(ctx context.Context, p task.ProvideInformationParams) (*model.Comment, *model.Task, error)

	SaveArtifact(ctx context.Context, p task.RegisterArtifactParams) (*model.Artifact, error)
	ListArtifacts(ctx context.Context, taskID string, categories []string, run, limit, offset int) ([]*model.Artifact, int, error)
	GetArtifact(ctx context.Context, id string) (*model.Artifact, error)

	SubmitResult(ctx context.Context, p task.SubmitResultParams) (*model.Result, error)
	GetResult(ctx context.Context, taskID string, run int) (*model.Result, error)
	ListResults(ctx context.Context, f task.ResultFilter) ([]*model.Result, int, error)
	ReviewResult(ctx context.Context, resultID int64, decision task.ReviewDecision, comment, reviewer string) (*model.Result, error)
	AcknowledgeResult(ctx context.Context, resultID int64, note, actor string) (*model.Result, error)
	CompleteTask(ctx context.Context, taskID, note, actor string) (*model.Task, error)
}
