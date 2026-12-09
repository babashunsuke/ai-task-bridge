package gitea

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// ProjectResolver はプロジェクトキーから Gitea リポジトリを解決します。
type ProjectResolver interface {
	GiteaTarget(project, taskType string) (owner, repo string, ok bool)
}

// Syncer は Gitea 同期アウトボックスを処理します。
// SQLite が正本で、Gitea への書き込みはすべてここを経由するため、
// 同期失敗時もタスク情報は失われない。
type Syncer struct {
	db             *sql.DB
	svc            TicketService
	resolver       ProjectResolver
	logger         *slog.Logger
	maxAttempts    int
	initialBackoff time.Duration
	maxBackoff     time.Duration
	now            func() time.Time
}

// SyncerOptions は Syncer の設定です。
type SyncerOptions struct {
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	Logger         *slog.Logger
	Now            func() time.Time
}

// NewSyncer は Syncer を生成します。svc が nil の場合は何もしません(無効時)。
func NewSyncer(db *sql.DB, svc TicketService, resolver ProjectResolver, opt SyncerOptions) *Syncer {
	if opt.MaxAttempts <= 0 {
		opt.MaxAttempts = 20
	}
	if opt.InitialBackoff <= 0 {
		opt.InitialBackoff = 10 * time.Second
	}
	if opt.MaxBackoff <= 0 {
		opt.MaxBackoff = 30 * time.Minute
	}
	if opt.Now == nil {
		opt.Now = func() time.Time { return time.Now().UTC() }
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	return &Syncer{db: db, svc: svc, resolver: resolver, logger: opt.Logger,
		maxAttempts: opt.MaxAttempts, initialBackoff: opt.InitialBackoff,
		maxBackoff: opt.MaxBackoff, now: opt.Now}
}

// Enabled は同期が有効かを返します。
func (s *Syncer) Enabled() bool { return s.svc != nil }

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// enqueue はアウトボックスに登録します。dedup_key が同じものは二重登録しません。
func (s *Syncer) enqueue(ctx context.Context, taskID string, action OutboxAction, payload any, dedupKey string) error {
	if s.svc == nil {
		return nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := fmtTime(s.now())
	_, err = s.db.ExecContext(ctx, `INSERT INTO gitea_outbox
		(task_id, action, payload_json, dedup_key, status, attempts, last_error, next_attempt_at, created_at, updated_at)
		VALUES (?,?,?,?, 'pending', 0, '', ?, ?, ?)
		ON CONFLICT(dedup_key) DO NOTHING`,
		taskID, string(action), string(b), dedupKey, now, now, now)
	return err
}

// issueDedupKey は Issue 作成の重複防止キーです。
func issueDedupKey(taskID string) string { return "issue:" + taskID }

func (s *Syncer) target(t *model.Task) (owner, repo string, ok bool) {
	if t.GiteaOwner != "" && t.GiteaRepo != "" {
		return t.GiteaOwner, t.GiteaRepo, true
	}
	if s.resolver != nil {
		return s.resolver.GiteaTarget(t.Project, t.TaskType)
	}
	return "", "", false
}

// EnqueueTaskCreated は Issue 作成を予約します。
func (s *Syncer) EnqueueTaskCreated(ctx context.Context, t *model.Task) error {
	owner, repo, ok := s.target(t)
	if !ok {
		return nil
	}
	payload := map[string]any{
		"owner": owner, "repo": repo, "title": IssueTitle(t),
		"body": IssueBody(t), "labels": IssueLabels(t),
	}
	return s.enqueue(ctx, t.TaskID, ActionCreateIssue, payload, issueDedupKey(t.TaskID))
}

// EnqueueComment はコメント同期を予約します。
func (s *Syncer) EnqueueComment(ctx context.Context, t *model.Task, c *model.Comment) error {
	if t.GiteaIssueNumber == nil {
		return nil
	}
	body := RenderComment(c)
	payload := map[string]any{
		"owner": t.GiteaOwner, "repo": t.GiteaRepo, "number": *t.GiteaIssueNumber,
		"body": body, "dedup": fmt.Sprintf("comment:%s:%d", t.TaskID, c.ID),
	}
	return s.enqueue(ctx, t.TaskID, ActionComment, payload,
		fmt.Sprintf("comment:%s:%d", t.TaskID, c.ID))
}

// EnqueueStatus は状態ラベル更新・コメントを予約します。
func (s *Syncer) EnqueueStatus(ctx context.Context, t *model.Task, note string) error {
	if t.GiteaIssueNumber == nil {
		return nil
	}
	labels := IssueLabels(t)
	payload := map[string]any{
		"owner": t.GiteaOwner, "repo": t.GiteaRepo, "number": *t.GiteaIssueNumber,
		"labels": labels, "close": t.Status == model.StatusCompleted,
		"note": note, "status": string(t.Status),
	}
	// 状態が変わるたびに新しいキーを作る(同じ状態の重複は防ぐ)。
	key := fmt.Sprintf("status:%s:%s:%d", t.TaskID, t.Status, t.UpdatedAt.UnixNano())
	return s.enqueue(ctx, t.TaskID, ActionLabels, payload, key)
}

type outboxRow struct {
	ID       int64
	TaskID   string
	Action   string
	Payload  string
	Attempts int
}

// ProcessPending は期限の来たアウトボックス項目を処理します。
func (s *Syncer) ProcessPending(ctx context.Context, limit int) (int, int, error) {
	if s.svc == nil {
		return 0, 0, nil
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, action, payload_json, attempts
		FROM gitea_outbox WHERE status = 'pending' AND next_attempt_at <= ?
		ORDER BY id ASC LIMIT ?`, fmtTime(s.now()), limit)
	if err != nil {
		return 0, 0, err
	}
	var items []outboxRow
	for rows.Next() {
		var it outboxRow
		if err := rows.Scan(&it.ID, &it.TaskID, &it.Action, &it.Payload, &it.Attempts); err != nil {
			rows.Close()
			return 0, 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	var done, failed int
	for _, it := range items {
		if err := s.processOne(ctx, it); err != nil {
			failed++
			s.recordFailure(ctx, it, err)
			continue
		}
		done++
		if _, err := s.db.ExecContext(ctx, `UPDATE gitea_outbox SET status='done', attempts=attempts+1,
			last_error='', updated_at=? WHERE id=?`, fmtTime(s.now()), it.ID); err != nil {
			return done, failed, err
		}
	}
	return done, failed, nil
}

func (s *Syncer) recordFailure(ctx context.Context, it outboxRow, cause error) {
	attempts := it.Attempts + 1
	backoff := s.initialBackoff << uint(min(attempts-1, 16))
	if backoff > s.maxBackoff || backoff <= 0 {
		backoff = s.maxBackoff
	}
	status := "pending"
	if attempts >= s.maxAttempts {
		status = "failed"
	}
	next := fmtTime(s.now().Add(backoff))
	_, err := s.db.ExecContext(ctx, `UPDATE gitea_outbox SET status=?, attempts=?, last_error=?,
		next_attempt_at=?, updated_at=? WHERE id=?`,
		status, attempts, truncate(cause.Error(), 1000), next, fmtTime(s.now()), it.ID)
	if err != nil {
		s.logger.Error("gitea_outbox の更新に失敗しました", "id", it.ID, "error", err)
	}
	s.logger.Warn("Gitea 同期に失敗しました(再試行します)",
		"outbox_id", it.ID, "task_id", it.TaskID, "action", it.Action,
		"attempts", attempts, "status", status, "error", cause.Error())
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (s *Syncer) processOne(ctx context.Context, it outboxRow) error {
	var p struct {
		Owner  string   `json:"owner"`
		Repo   string   `json:"repo"`
		Number int      `json:"number"`
		Title  string   `json:"title"`
		Body   string   `json:"body"`
		Labels []string `json:"labels"`
		Dedup  string   `json:"dedup"`
		Close  bool     `json:"close"`
		Status string   `json:"status"`
		Note   string   `json:"note"`
	}
	if err := json.Unmarshal([]byte(it.Payload), &p); err != nil {
		return fmt.Errorf("payload を解析できません: %w", err)
	}
	switch OutboxAction(it.Action) {
	case ActionCreateIssue:
		ticket, err := s.svc.CreateIssue(ctx, CreateIssueRequest{
			Owner: p.Owner, Repo: p.Repo, Title: p.Title, Body: p.Body,
			Labels: p.Labels, DedupKey: "TASK-ID: " + it.TaskID,
		})
		if err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `UPDATE tasks SET gitea_owner = ?, gitea_repo = ?,
			gitea_issue_number = ?, updated_at = ? WHERE task_id = ?`,
			p.Owner, p.Repo, ticket.Number, fmtTime(s.now()), it.TaskID)
		return err
	case ActionComment:
		return s.svc.AddComment(ctx, p.Owner, p.Repo, p.Number, p.Body, p.Dedup)
	case ActionLabels:
		if err := s.svc.SetLabels(ctx, p.Owner, p.Repo, p.Number, p.Labels); err != nil {
			return err
		}
		if p.Note != "" {
			body := fmt.Sprintf("**状態更新**: `%s`\n\n%s", p.Status, p.Note)
			key := fmt.Sprintf("state-note:%s:%s", it.TaskID, p.Status)
			if err := s.svc.AddComment(ctx, p.Owner, p.Repo, p.Number, body, key); err != nil {
				return err
			}
		}
		if p.Close {
			return s.svc.CloseIssue(ctx, p.Owner, p.Repo, p.Number)
		}
		return nil
	case ActionCloseIssue:
		return s.svc.CloseIssue(ctx, p.Owner, p.Repo, p.Number)
	default:
		return fmt.Errorf("未対応の action です: %s", it.Action)
	}
}

// PendingCount は未処理のアウトボックス件数を返します。
func (s *Syncer) PendingCount(ctx context.Context) (pending, failed int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0)
		FROM gitea_outbox`).Scan(&pending, &failed)
	return
}

// ResyncTask は指定タスクの失敗したアウトボックス項目を pending に戻します。
func (s *Syncer) ResyncTask(ctx context.Context, taskID string) (int64, error) {
	q := `UPDATE gitea_outbox SET status='pending', attempts=0, next_attempt_at=?, updated_at=?`
	args := []any{fmtTime(s.now()), fmtTime(s.now())}
	if taskID != "" {
		q += ` WHERE task_id = ? AND status IN ('failed','pending')`
		args = append(args, taskID)
	} else {
		q += ` WHERE status = 'failed'`
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListErrors は直近の同期エラーを返します。
func (s *Syncer) ListErrors(ctx context.Context, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, action, status, attempts,
		last_error, next_attempt_at FROM gitea_outbox
		WHERE status <> 'done' ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id int64
		var taskID, action, status, lastErr, next string
		var attempts int
		if err := rows.Scan(&id, &taskID, &action, &status, &attempts, &lastErr, &next); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id": id, "task_id": taskID, "action": action, "status": status,
			"attempts": attempts, "last_error": lastErr, "next_attempt_at": next,
		})
	}
	return out, rows.Err()
}

// IssueBody は Issue 本文を生成します(設計書 §10)。
func IssueBody(t *model.Task) string {
	var b strings.Builder
	b.WriteString("<!-- TASK-ID: " + t.TaskID + " -->\n")
	b.WriteString("> この Issue は AI Task Bridge が自動作成しました。\n")
	b.WriteString("> **状態の正本は AI Task Bridge (SQLite) です。本 Issue やラベルの直接変更はタスク状態に反映されません。**\n\n")
	b.WriteString("## タスク情報\n\n")
	b.WriteString("| 項目 | 値 |\n|---|---|\n")
	row := func(k, v string) {
		if v == "" {
			return
		}
		b.WriteString("| " + k + " | " + strings.ReplaceAll(v, "|", "\\|") + " |\n")
	}
	row("内部タスクID", t.TaskID)
	row("プロジェクト", t.Project)
	row("作業種別", t.TaskType)
	row("優先度", string(t.Priority))
	row("依頼元", t.Requester)
	if t.Source.WorkItemID != "" {
		row("元ワークアイテム", fmt.Sprintf("%s#%s (%s)", t.Source.System, t.Source.WorkItemID, t.Source.WorkItemType))
	}
	row("リビジョン", t.Source.Revision)
	row("Organization", t.Source.Organization)
	row("Source Project", t.Source.Project)
	if t.Repository != "" {
		row("対象リポジトリ", t.Repository)
	}
	if t.GitRef != "" {
		row("対象ブランチ/タグ", t.GitRef)
	}
	if t.GitCommit != "" {
		row("対象コミット", t.GitCommit)
	}
	b.WriteString("\n## 作業依頼内容\n\n")
	b.WriteString(t.Description + "\n")
	if len(t.RelatedItems) > 0 {
		b.WriteString("\n## 関連ワークアイテム\n\n")
		for _, r := range t.RelatedItems {
			b.WriteString(fmt.Sprintf("- **%s** (%s) %s\n", r.ID, r.Relation, r.Title))
			if r.Body != "" {
				b.WriteString("  > " + strings.ReplaceAll(r.Body, "\n", "\n  > ") + "\n")
			}
			for _, c := range r.Comments {
				b.WriteString("  - コメント: " + c + "\n")
			}
		}
	}
	if len(t.RequestedActions) > 0 {
		b.WriteString("\n## 要求する作業\n\n")
		for _, a := range t.RequestedActions {
			b.WriteString("- " + a + "\n")
		}
	}
	b.WriteString("\n## 作業条件・制約\n\n")
	b.WriteString(fmt.Sprintf("- ソースコード変更: %s\n", allowText(t.Constraints.AllowSourceChanges)))
	b.WriteString(fmt.Sprintf("- 本番環境アクセス: %s\n", allowText(t.Constraints.AllowProductionAccess)))
	b.WriteString(fmt.Sprintf("- ネットワークテスト: %s\n", allowText(t.Constraints.AllowNetworkTest)))
	if len(t.Constraints.AllowedHosts) > 0 {
		b.WriteString("- 許可ホスト: " + strings.Join(t.Constraints.AllowedHosts, ", ") + "\n")
	}
	if t.Constraints.TimeLimitMinutes > 0 {
		b.WriteString(fmt.Sprintf("- 時間制限: %d 分\n", t.Constraints.TimeLimitMinutes))
	}
	if t.Constraints.Notes != "" {
		b.WriteString("- 備考: " + t.Constraints.Notes + "\n")
	}
	if len(t.AcceptanceCriteria) > 0 {
		b.WriteString("\n## 完了条件\n\n")
		for _, c := range t.AcceptanceCriteria {
			b.WriteString("- [ ] " + c + "\n")
		}
	}
	b.WriteString("\n## 成果物\n\n")
	b.WriteString(fmt.Sprintf("共通ストレージ: `%s/TASK.../run-NNN/` (成果物の登録・一覧は `list_artifacts` / `get_artifact` で確認してください)\n", t.Project))
	return b.String()
}

func allowText(v bool) string {
	if v {
		return "許可"
	}
	return "不許可(デフォルト)"
}

// IssueLabels はタスク状態からラベル集合を作ります。
func IssueLabels(t *model.Task) []string {
	labels := []string{
		"ai-task-bridge",
		"status:" + string(t.Status),
		"type:" + t.TaskType,
		"priority:" + string(t.Priority),
	}
	if t.Source.System != "" {
		labels = append(labels, "source:"+t.Source.System)
	}
	if t.Project != "" {
		labels = append(labels, "project:"+t.Project)
	}
	return labels
}

// RenderComment はコメントを Gitea 向け Markdown にします。
func RenderComment(c *model.Comment) string {
	var header string
	switch c.Kind {
	case model.CommentKindInfoRequest:
		header = "**追加情報の要求**"
	case model.CommentKindInfoProvided:
		header = "**追加情報の提供**"
	case model.CommentKindProgress:
		header = "**進捗報告**"
	case model.CommentKindSystem:
		header = "**システム通知**"
	default:
		header = "**コメント**"
	}
	var b strings.Builder
	b.WriteString(header + " (by `" + c.Author + "`)\n\n")
	b.WriteString(c.Body)
	if c.Reason != "" {
		b.WriteString("\n\n理由: " + c.Reason)
	}
	if c.RelatedWorkItemID != "" {
		b.WriteString("\n\n関連ワークアイテム: " + c.RelatedWorkItemID)
	}
	return b.String()
}
