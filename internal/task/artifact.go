package task

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// ArtifactSink stores artifact files (implemented in internal/storage).
type ArtifactSink interface {
	// WriteArtifact stores bytes in shared storage and returns the relative and absolute paths.
	WriteArtifact(project, taskID string, run int, category, filename string, data []byte) (relPath, absPath string, err error)
	// VerifyRegistered verifies a registered file and returns its size and SHA-256.
	VerifyRegistered(relPath string) (size int64, sha256hex string, err error)
	// ReadArtifact reads a file by relative path.
	ReadArtifact(relPath string) ([]byte, error)
}

// RegisterArtifactParams is shared by upload_artifact and register_artifact.
type RegisterArtifactParams struct {
	TaskID         string
	Category       string
	Filename       string
	ContentType    string
	Data           []byte // used by upload_artifact
	RelPath        string // used by register_artifact
	ExpectedSHA256 string
	AgentID        string
}

// ValidCategories lists the artifact categories.
var ValidCategories = []string{"input", "output", "logs", "attachments", "screenshots", "recordings"}

func validCategory(c string) bool {
	if c == "" {
		return true
	}
	for _, v := range ValidCategories {
		if v == c {
			return true
		}
	}
	return false
}

// SaveArtifact stores and registers an artifact.
func (s *Store) SaveArtifact(ctx context.Context, p RegisterArtifactParams) (*model.Artifact, error) {
	if s.opt.Artifacts == nil {
		return nil, bridgeerr.New(bridgeerr.CodeInternal, false, "artifact storage is not configured")
	}
	if !validCategory(p.Category) {
		return nil, bridgeerr.Invalid("invalid category: %s (valid: %s)",
			p.Category, strings.Join(ValidCategories, ", "))
	}
	if p.Category == "" {
		p.Category = "output"
	}
	t, err := s.GetTask(ctx, p.TaskID)
	if err != nil {
		return nil, err
	}
	run := t.Attempt
	if run <= 0 {
		run = 1
	}

	var relPath, absPath string
	var size int64
	var sum string
	if p.RelPath != "" {
		size, sum, err = s.opt.Artifacts.VerifyRegistered(p.RelPath)
		if err != nil {
			return nil, err
		}
		relPath = p.RelPath
		absPath = p.RelPath
		if p.ExpectedSHA256 != "" && !strings.EqualFold(p.ExpectedSHA256, sum) {
			return nil, bridgeerr.Invalid("SHA-256 mismatch (expected %s, got %s)", p.ExpectedSHA256, sum)
		}
	} else {
		if len(p.Data) == 0 {
			return nil, bridgeerr.Invalid("content_base64 is empty")
		}
		relPath, absPath, err = s.opt.Artifacts.WriteArtifact(t.Project, t.TaskID, run, p.Category, p.Filename, p.Data)
		if err != nil {
			return nil, err
		}
		size = int64(len(p.Data))
		if _, sum, err = s.opt.Artifacts.VerifyRegistered(relPath); err != nil {
			return nil, err
		}
	}
	_ = absPath

	if p.ContentType == "" {
		p.ContentType = guessContentType(p.Filename)
	}
	name := p.Filename
	if name == "" {
		parts := strings.Split(relPath, "/")
		name = parts[len(parts)-1]
	}
	a := &model.Artifact{
		ID: newID(), TaskID: t.TaskID, Run: run, Category: p.Category, Filename: name,
		RelativePath: relPath, SizeBytes: size, ContentType: p.ContentType,
		SHA256: sum, RegisteredBy: p.AgentID, CreatedAt: s.now(),
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO task_artifacts
		(id, task_id, run, category, filename, relative_path, size_bytes, content_type,
		 sha256, registered_by, created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.TaskID, a.Run, a.Category, a.Filename, a.RelativePath, a.SizeBytes,
		a.ContentType, a.SHA256, a.RegisteredBy, fmtTime(a.CreatedAt))
	if err != nil {
		return nil, err
	}
	s.opt.Audit.Record(ctx, AuditEvent{Actor: p.AgentID, Action: "register_artifact",
		TaskID: t.TaskID, Project: t.Project, Result: "ok", Detail: a.Filename})
	if t.GiteaIssueNumber != nil {
		_ = s.opt.Notifier.EnqueueStatus(ctx, t, "artifact added: "+a.Filename)
	}
	return a, nil
}

func guessContentType(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".json"):
		return "application/json"
	case strings.HasSuffix(lower, ".md"):
		return "text/markdown"
	case strings.HasSuffix(lower, ".txt"), strings.HasSuffix(lower, ".log"):
		return "text/plain"
	case strings.HasSuffix(lower, ".pdf"):
		return "application/pdf"
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".mp4"):
		return "video/mp4"
	case strings.HasSuffix(lower, ".pcap"):
		return "application/vnd.tcpdump.pcap"
	case strings.HasSuffix(lower, ".html"):
		return "text/html"
	case strings.HasSuffix(lower, ".diff"), strings.HasSuffix(lower, ".patch"):
		return "text/x-diff"
	default:
		return "application/octet-stream"
	}
}

// ListArtifacts returns the artifacts of a task.
func (s *Store) ListArtifacts(ctx context.Context, taskID string, categories []string, run int, limit, offset int) ([]*model.Artifact, int, error) {
	var conds []string
	var args []any
	if taskID != "" {
		conds = append(conds, "task_id = ?")
		args = append(args, taskID)
	}
	if len(categories) > 0 {
		conds = append(conds, "category IN ("+ph(len(categories))+")")
		for _, c := range categories {
			args = append(args, c)
		}
	}
	if run > 0 {
		conds = append(conds, "run = ?")
		args = append(args, run)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_artifacts`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, run, category, filename, relative_path,
		size_bytes, content_type, sha256, registered_by, created_at FROM task_artifacts`+where+
		` ORDER BY created_at ASC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Artifact
	for rows.Next() {
		var a model.Artifact
		var created string
		if err := rows.Scan(&a.ID, &a.TaskID, &a.Run, &a.Category, &a.Filename, &a.RelativePath,
			&a.SizeBytes, &a.ContentType, &a.SHA256, &a.RegisteredBy, &created); err != nil {
			return nil, 0, err
		}
		if a.CreatedAt, err = parseTime(created); err != nil {
			return nil, 0, err
		}
		out = append(out, &a)
	}
	return out, total, rows.Err()
}

// GetArtifact returns artifact metadata.
func (s *Store) GetArtifact(ctx context.Context, id string) (*model.Artifact, error) {
	var a model.Artifact
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT id, task_id, run, category, filename, relative_path,
		size_bytes, content_type, sha256, registered_by, created_at FROM task_artifacts WHERE id = ?`, id).
		Scan(&a.ID, &a.TaskID, &a.Run, &a.Category, &a.Filename, &a.RelativePath,
			&a.SizeBytes, &a.ContentType, &a.SHA256, &a.RegisteredBy, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bridgeerr.NotFound("artifact not found: %s", id)
	}
	if err != nil {
		return nil, err
	}
	if a.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	return &a, nil
}

// ReadArtifact reads the artifact contents.
func (s *Store) ReadArtifact(ctx context.Context, id string) (*model.Artifact, []byte, error) {
	a, err := s.GetArtifact(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if s.opt.Artifacts == nil {
		return nil, nil, bridgeerr.New(bridgeerr.CodeInternal, false, "artifact storage is not configured")
	}
	data, err := s.opt.Artifacts.ReadArtifact(a.RelativePath)
	if err != nil {
		return nil, nil, err
	}
	return a, data, nil
}

// artifactCount returns the number of artifacts of a task.
func (s *Store) artifactCount(ctx context.Context, taskID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_artifacts WHERE task_id = ?`, taskID).Scan(&n)
	return n, err
}

// TaskDetail is a task with aggregates.
type TaskDetail struct {
	Task               *model.Task      `json:"task"`
	LatestResult       *model.Result    `json:"latest_result,omitempty"`
	UnansweredRequests int              `json:"unanswered_information_requests"`
	Runs               []*model.TaskRun `json:"runs,omitempty"`
}

// GetTaskDetail returns a task with comment/artifact counts, the latest result, and runs.
func (s *Store) GetTaskDetail(ctx context.Context, taskID string) (*TaskDetail, error) {
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.CommentCount, err = s.commentCount(ctx, taskID); err != nil {
		return nil, err
	}
	if t.ArtifactCount, err = s.artifactCount(ctx, taskID); err != nil {
		return nil, err
	}
	d := &TaskDetail{Task: t}
	if r, err := s.GetResult(ctx, taskID, 0); err == nil {
		d.LatestResult = r
	} else if be := bridgeerr.As(err); be.Code != bridgeerr.CodeNotFound {
		return nil, err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_comments
		WHERE task_id = ? AND kind = 'information-request' AND answered = 0`, taskID).Scan(&n); err != nil {
		return nil, err
	}
	d.UnansweredRequests = n
	runs, _, err := s.ListRuns(ctx, taskID)
	if err != nil {
		return nil, err
	}
	d.Runs = runs
	return d, nil
}

// ListRuns returns the run history of a task.
func (s *Store) ListRuns(ctx context.Context, taskID string) ([]*model.TaskRun, int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, run, agent_id, lease_id, storage_path,
		started_at, ended_at, outcome FROM task_runs WHERE task_id = ? ORDER BY run ASC`, taskID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.TaskRun
	for rows.Next() {
		var r model.TaskRun
		var started string
		var ended sql.NullString
		if err := rows.Scan(&r.TaskID, &r.Run, &r.AgentID, &r.LeaseID, &r.StoragePath,
			&started, &ended, &r.Outcome); err != nil {
			return nil, 0, err
		}
		if r.StartedAt, err = parseTime(started); err != nil {
			return nil, 0, err
		}
		if ended.Valid {
			if e, err := parseTime(ended.String); err == nil {
				r.EndedAt = &e
			}
		}
		out = append(out, &r)
	}
	return out, len(out), rows.Err()
}

// nowUTC returns the current time in UTC.
func nowUTC() time.Time { return time.Now().UTC() }
