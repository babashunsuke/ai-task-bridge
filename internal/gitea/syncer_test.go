package gitea_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/database"
	"github.com/babashunsuke/ai-task-bridge/internal/gitea"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
)

// mockGitea は Gitea API の最小モックです。
type mockGitea struct {
	mu           sync.Mutex
	issues       map[int]*mockIssue
	comments     map[int][]string
	labels       map[int][]string
	nextNum      int
	failNext     int  // 次の N 回の POST を失敗させる
	failAll      bool // 全リクエスト失敗
	issueCreates int
	byRepo       map[string][]int // repo 名 -> 作成された Issue 番号
}

type mockIssue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
}

func newMock() *mockGitea {
	return &mockGitea{issues: map[int]*mockIssue{}, comments: map[int][]string{}, labels: map[int][]string{}, byRepo: map[string][]int{}, nextNum: 1}
}

func (m *mockGitea) handler() http.Handler {
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/v1/user", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"login": "bot"})
	})
	// Issue 検索
	mux.HandleFunc("/api/v1/repos/", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.failAll {
			writeJSON(w, 500, map[string]string{"message": "boom"})
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/repos/")
		parts := strings.Split(path, "/")
		if len(parts) < 3 {
			writeJSON(w, 404, map[string]string{"message": "not found"})
			return
		}
		repo := parts[0] + "/" + parts[1]
		switch {
		case len(parts) == 3 && parts[2] == "issues" && r.Method == http.MethodGet:
			var out []mockIssue
			for _, is := range m.issues {
				if r.URL.Query().Get("q") != "" && !strings.Contains(is.Title, r.URL.Query().Get("q")) &&
					!strings.Contains(is.Body, r.URL.Query().Get("q")) {
					continue
				}
				out = append(out, *is)
			}
			writeJSON(w, 200, out)
		case len(parts) == 3 && parts[2] == "issues" && r.Method == http.MethodPost:
			if m.failNext > 0 {
				m.failNext--
				writeJSON(w, 500, map[string]string{"message": "transient"})
				return
			}
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			is := &mockIssue{Number: m.nextNum, State: "open"}
			if v, ok := req["title"].(string); ok {
				is.Title = v
			}
			if v, ok := req["body"].(string); ok {
				is.Body = v
			}
			m.issues[is.Number] = is
			m.nextNum++
			m.issueCreates++
			m.byRepo[parts[1]] = append(m.byRepo[parts[1]], is.Number)
			writeJSON(w, 201, is)
		case len(parts) == 4 && parts[2] == "issues" && r.Method == http.MethodGet:
			n := atoi(parts[3])
			is, ok := m.issues[n]
			if !ok {
				writeJSON(w, 404, map[string]string{"message": "not found"})
				return
			}
			writeJSON(w, 200, is)
		case len(parts) == 4 && parts[2] == "issues" && r.Method == http.MethodPatch:
			n := atoi(parts[3])
			is, ok := m.issues[n]
			if !ok {
				writeJSON(w, 404, map[string]string{"message": "not found"})
				return
			}
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if v, ok := req["state"].(string); ok {
				is.State = v
			}
			writeJSON(w, 200, is)
		case len(parts) == 5 && parts[2] == "issues" && parts[4] == "comments" && r.Method == http.MethodGet:
			writeJSON(w, 200, []map[string]string{})
		case len(parts) == 5 && parts[2] == "issues" && parts[4] == "comments" && r.Method == http.MethodPost:
			n := atoi(parts[3])
			var req map[string]string
			json.NewDecoder(r.Body).Decode(&req)
			m.comments[n] = append(m.comments[n], req["body"])
			writeJSON(w, 201, map[string]any{"id": len(m.comments[n])})
		case len(parts) == 5 && parts[2] == "issues" && parts[4] == "labels" && r.Method == http.MethodPut:
			n := atoi(parts[3])
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if arr, ok := req["labels"].([]any); ok {
				var names []string
				for _, v := range arr {
					names = append(names, fmt.Sprint(v))
				}
				m.labels[n] = names
			}
			writeJSON(w, 200, m.labels[n])
		case len(parts) == 3 && parts[2] == "labels" && r.Method == http.MethodGet:
			writeJSON(w, 404, map[string]string{"message": "not found"})
		case len(parts) == 3 && parts[2] == "labels" && r.Method == http.MethodPost:
			writeJSON(w, 201, map[string]any{"id": 1})
		default:
			writeJSON(w, 404, map[string]string{"message": "not found", "path": r.URL.Path})
		}
		_ = repo
	})
	return mux
}

func atoi(s string) int {
	var n int
	fmt.Sscanf(s, "%d", &n)
	return n
}

type testResolver struct{ owner, repo string }

func (r testResolver) GiteaTarget(project, taskType string) (string, string, bool) {
	return r.owner, r.repo, true
}

func setup(t *testing.T) (*database.DB, *gitea.Syncer, *gitea.Client, *mockGitea) {
	t.Helper()
	dir := t.TempDir()
	db, err := database.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := newMock()
	srv := httptest.NewServer(m.handler())
	t.Cleanup(srv.Close)
	client := gitea.NewClient(srv.URL, "dummy-token", 5*time.Second)
	syncer := gitea.NewSyncer(db.SQL(), client, testResolver{"example-org", "sample-product"}, gitea.SyncerOptions{
		MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
	})
	return db, syncer, client, m
}

func makeTask(db *database.DB, id string) *model.Task {
	tk := buildTask(id)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.SQL().Exec(`INSERT INTO tasks (schema_version, task_id, project, task_type,
		title, description, priority, status, requester, source_json, related_items_json,
		repository, git_ref, git_commit, requested_actions_json, constraints_json,
		acceptance_criteria_json, attempt, progress, progress_note, block_reason, fail_reason,
		gitea_owner, gitea_repo, created_at, updated_at)
		VALUES (1,?,'sample-product','bug-reproduction',?,'再現テストを実施してください','high','queued','ado-agent',
		?, '[]','','','','[]','{}','[]',0,0,'','','','example-org','sample-product',?,?)`,
		id, tk.Title, `{"system":"azure-devops","work_item_id":"12345","work_item_type":"Bug","revision":"7"}`,
		now, now); err != nil && !strings.Contains(err.Error(), "UNIQUE") {
		panic(err)
	}
	return tk
}

func buildTask(id string) *model.Task {
	tk := &model.Task{
		TaskID: id, Project: "sample-product", TaskType: "bug-reproduction",
		Title: "RTSP録画が途中で停止する", Description: "再現テストを実施してください",
		Priority: model.PriorityHigh, Status: model.StatusQueued, Requester: "ado-agent",
		Source: model.Source{System: "azure-devops", WorkItemID: "12345",
			WorkItemType: "Bug", Revision: "7"},
		AcceptanceCriteria: []string{"再現可否が判定されている"},
		RequestedActions:   []string{"再現テスト", "ログ取得"},
		GiteaOwner:         "example-org", GiteaRepo: "sample-product",
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	return tk
}

func TestPing(t *testing.T) {
	_, _, client, _ := setup(t)
	if err := client.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCreateIssueAndComment(t *testing.T) {
	db, syncer, _, m := setup(t)
	ctx := context.Background()
	tk := makeTask(db, "TASK-000001")
	if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
		t.Fatal(err)
	}
	done, failed, err := syncer.ProcessPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if done != 1 || failed != 0 {
		t.Fatalf("同期結果が想定外です: done=%d failed=%d", done, failed)
	}
	m.mu.Lock()
	if len(m.issues) != 1 {
		m.mu.Unlock()
		t.Fatalf("Issue が作成されていません: %d", len(m.issues))
	}
	var num int
	var body string
	for n, is := range m.issues {
		num = n
		body = is.Body
	}
	title := m.issues[num].Title
	m.mu.Unlock()

	if !strings.Contains(title, "ADO#12345") || !strings.Contains(title, "BUG-REPRODUCTION") {
		t.Fatalf("Issue タイトルが想定と異なります: %s", title)
	}
	for _, want := range []string{"TASK-000001", "12345", "再現テストを実施してください", "完了条件", "作業条件"} {
		if !strings.Contains(body, want) {
			t.Fatalf("Issue 本文に %q が含まれていません:\n%s", want, body)
		}
	}
	// task に issue 番号が保存されている
	var issueNum int
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT gitea_issue_number FROM tasks WHERE task_id = ?`, "TASK-000001").Scan(&issueNum); err != nil {
		t.Fatalf("Issue 番号が保存されていません: %v", err)
	}
	if issueNum != num {
		t.Fatalf("Issue 番号が一致しません: %d != %d", issueNum, num)
	}

	// コメント追加
	tk = makeTask(db, "TASK-000001")
	tk.GiteaIssueNumber = &num
	c := &model.Comment{ID: 1, TaskID: "TASK-000001", Author: "worker1",
		Kind: model.CommentKindProgress, Body: "50% 完了"}
	if err := syncer.EnqueueComment(ctx, tk, c); err != nil {
		t.Fatal(err)
	}
	if done, _, err := syncer.ProcessPending(ctx, 10); err != nil || done != 1 {
		t.Fatalf("コメント同期に失敗しました: done=%d err=%v", done, err)
	}
	m.mu.Lock()
	if len(m.comments[num]) != 1 {
		m.mu.Unlock()
		t.Fatalf("コメントが追加されていません: %v", m.comments[num])
	}
	if !strings.Contains(m.comments[num][0], "50% 完了") {
		m.mu.Unlock()
		t.Fatalf("コメント本文が不正です: %s", m.comments[num][0])
	}
	m.mu.Unlock()
}

func TestNoDuplicateIssueOnRetry(t *testing.T) {
	db, syncer, _, m := setup(t)
	ctx := context.Background()
	tk := makeTask(db, "TASK-000002")
	// 同じタスクを2回エンキューしても dedup される
	if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
		t.Fatal(err)
	}
	syncer.ProcessPending(ctx, 10)
	syncer.ProcessPending(ctx, 10)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.issueCreates != 1 {
		t.Fatalf("Issue が重複作成されています: %d", m.issueCreates)
	}
}

func TestSyncFailureThenRecovery(t *testing.T) {
	db, syncer, _, m := setup(t)
	ctx := context.Background()
	tk := makeTask(db, "TASK-000003")
	if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
		t.Fatal(err)
	}
	// 最初の2回は失敗させる
	m.mu.Lock()
	m.failNext = 2
	m.mu.Unlock()

	done, failed, err := syncer.ProcessPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if done != 0 || failed != 1 {
		t.Fatalf("失敗が記録されていません: done=%d failed=%d", done, failed)
	}
	// タスク情報は失われていない
	var count int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE task_id='TASK-000003'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("タスク情報が失われています: count=%d err=%v", count, err)
	}
	pending, failedCount, err := syncer.PendingCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("pending に残っていません: %d (failed=%d)", pending, failedCount)
	}
	// 時間を進めて再試行(バックオフを待つ。最大5回)
	recovered := false
	for i := 0; i < 5; i++ {
		time.Sleep(10 * time.Millisecond)
		done, failed, err = syncer.ProcessPending(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if done == 1 {
			recovered = true
			break
		}
	}
	if !recovered {
		t.Fatalf("復旧していません: done=%d failed=%d", done, failed)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.issues) != 1 {
		t.Fatalf("Issue が作成されていません: %d", len(m.issues))
	}
}

func TestMaxAttemptsMarksFailed(t *testing.T) {
	db, syncer, _, m := setup(t)
	ctx := context.Background()
	tk := makeTask(db, "TASK-000004")
	if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.failAll = true
	m.mu.Unlock()
	for i := 0; i < 3; i++ {
		syncer.ProcessPending(ctx, 10)
		time.Sleep(5 * time.Millisecond)
	}
	_, failedCount, err := syncer.PendingCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if failedCount != 1 {
		t.Fatalf("上限到達後に failed になっていません: %d", failedCount)
	}
	// 手動再同期で pending に戻る
	n, err := syncer.ResyncTask(ctx, "TASK-000004")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("再同期対象が想定外です: %d", n)
	}
	m.mu.Lock()
	m.failAll = false
	m.mu.Unlock()
	time.Sleep(5 * time.Millisecond)
	if done, _, err := syncer.ProcessPending(ctx, 10); err != nil || done != 1 {
		t.Fatalf("再同期に失敗しました: done=%d err=%v", done, err)
	}
}

func TestIssueLabels(t *testing.T) {
	tk := &model.Task{TaskID: "TASK-000001", TaskType: "bug-reproduction",
		Priority: model.PriorityUrgent, Status: model.StatusRunning, Project: "sample-product",
		Source: model.Source{System: "azure-devops"}}
	labels := gitea.IssueLabels(tk)
	want := []string{"status:running", "type:bug-reproduction", "priority:urgent",
		"source:azure-devops", "project:sample-product"}
	for _, w := range want {
		found := false
		for _, l := range labels {
			if l == w {
				found = true
			}
		}
		if !found {
			t.Fatalf("ラベル %q が含まれていません: %v", w, labels)
		}
	}
}

// typeResolver は作業種別ごとにリポジトリを返すテスト用リゾルバです。
type typeResolver struct{}

func (typeResolver) GiteaTarget(project, taskType string) (string, string, bool) {
	switch taskType {
	case "unit-test":
		return "example-org", "sample-driver", true
	default:
		return "example-org", "sample-product", true
	}
}

// TestIssueTargetFollowsTaskType は作業種別に応じて Issue の登録先リポジトリが
// 切り替わることを確認します。
func TestIssueTargetFollowsTaskType(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := newMock()
	srv := httptest.NewServer(m.handler())
	defer srv.Close()
	client := gitea.NewClient(srv.URL, "dummy", 5*time.Second)
	syncer := gitea.NewSyncer(db.SQL(), client, typeResolver{}, gitea.SyncerOptions{
		MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
	})
	ctx := context.Background()

	for _, tt := range []struct{ id, taskType string }{
		{"TASK-000101", "bug-reproduction"},
		{"TASK-000102", "unit-test"},
	} {
		tk := buildTask(tt.id)
		tk.TaskType = tt.taskType
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := db.SQL().Exec(`INSERT INTO tasks (schema_version, task_id, project, task_type,
			title, description, priority, status, requester, source_json, related_items_json,
			repository, git_ref, git_commit, requested_actions_json, constraints_json,
			acceptance_criteria_json, attempt, progress, progress_note, block_reason, fail_reason,
			gitea_owner, gitea_repo, created_at, updated_at)
			VALUES (1,?,'sample-product',?,?,'d','high','queued','ado-agent','{}','[]','','','','[]','{}','[]',
			0,0,'','','','','',?,?)`, tt.id, tt.taskType, tk.Title, now, now); err != nil {
			t.Fatal(err)
		}
		// GiteaOwner/Repo を空にして resolver 経由で解決させる
		tk.GiteaOwner, tk.GiteaRepo = "", ""
		if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if done, failed, err := syncer.ProcessPending(ctx, 10); err != nil || done != 2 || failed != 0 {
		t.Fatalf("同期に失敗しました: done=%d failed=%d err=%v", done, failed, err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.byRepo["sample-product"]) != 1 {
		t.Fatalf("bug-reproduction の Issue が sample-product に作られていません: %v", m.byRepo)
	}
	if len(m.byRepo["sample-driver"]) != 1 {
		t.Fatalf("unit-test の Issue が sample-driver に作られていません: %v", m.byRepo)
	}
}
