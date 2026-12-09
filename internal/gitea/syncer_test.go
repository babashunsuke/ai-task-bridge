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

// mockGitea is a minimal mock of the Gitea API.
type mockGitea struct {
	mu           sync.Mutex
	issues       map[int]*mockIssue
	comments     map[int][]string
	labels       map[int][]string
	nextNum      int
	failNext     int  // fail the next N POSTs
	failAll      bool // all requests fail
	issueCreates int
	byRepo       map[string][]int // repo name -> created issue numbers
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
	// issue search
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
		VALUES (1,?,'sample-product','bug-reproduction',?,'please run the reproduction test','high','queued','ado-agent',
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
		Title: "RTSP recording stops midway", Description: "please run the reproduction test",
		Priority: model.PriorityHigh, Status: model.StatusQueued, Requester: "ado-agent",
		Source: model.Source{System: "azure-devops", WorkItemID: "12345",
			WorkItemType: "Bug", Revision: "7"},
		AcceptanceCriteria: []string{"the reproduction outcome is determined"},
		RequestedActions:   []string{"reproduction test", "collect logs"},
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
		t.Fatalf("unexpected sync result: done=%d failed=%d", done, failed)
	}
	m.mu.Lock()
	if len(m.issues) != 1 {
		m.mu.Unlock()
		t.Fatalf("no issue was created: %d", len(m.issues))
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
		t.Fatalf("unexpected issue title: %s", title)
	}
	for _, want := range []string{"TASK-000001", "12345", "please run the reproduction test", "Acceptance criteria", "Constraints"} {
		if !strings.Contains(body, want) {
			t.Fatalf("the issue body does not contain %q:\n%s", want, body)
		}
	}
	// the issue number is stored on the task
	var issueNum int
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT gitea_issue_number FROM tasks WHERE task_id = ?`, "TASK-000001").Scan(&issueNum); err != nil {
		t.Fatalf("the issue number was not stored: %v", err)
	}
	if issueNum != num {
		t.Fatalf("issue number mismatch: %d != %d", issueNum, num)
	}

	// add a comment
	tk = makeTask(db, "TASK-000001")
	tk.GiteaIssueNumber = &num
	c := &model.Comment{ID: 1, TaskID: "TASK-000001", Author: "worker1",
		Kind: model.CommentKindProgress, Body: "50% complete"}
	if err := syncer.EnqueueComment(ctx, tk, c); err != nil {
		t.Fatal(err)
	}
	if done, _, err := syncer.ProcessPending(ctx, 10); err != nil || done != 1 {
		t.Fatalf("comment sync failed: done=%d err=%v", done, err)
	}
	m.mu.Lock()
	if len(m.comments[num]) != 1 {
		m.mu.Unlock()
		t.Fatalf("the comment was not added: %v", m.comments[num])
	}
	if !strings.Contains(m.comments[num][0], "50% complete") {
		m.mu.Unlock()
		t.Fatalf("unexpected comment body: %s", m.comments[num][0])
	}
	m.mu.Unlock()
}

func TestNoDuplicateIssueOnRetry(t *testing.T) {
	db, syncer, _, m := setup(t)
	ctx := context.Background()
	tk := makeTask(db, "TASK-000002")
	// enqueueing the same task twice is deduplicated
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
		t.Fatalf("the issue was created more than once: %d", m.issueCreates)
	}
}

func TestSyncFailureThenRecovery(t *testing.T) {
	db, syncer, _, m := setup(t)
	ctx := context.Background()
	tk := makeTask(db, "TASK-000003")
	if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
		t.Fatal(err)
	}
	// make the first two attempts fail
	m.mu.Lock()
	m.failNext = 2
	m.mu.Unlock()

	done, failed, err := syncer.ProcessPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if done != 0 || failed != 1 {
		t.Fatalf("the failure was not recorded: done=%d failed=%d", done, failed)
	}
	// task data is not lost
	var count int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE task_id='TASK-000003'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("task data was lost: count=%d err=%v", count, err)
	}
	pending, failedCount, err := syncer.PendingCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("not left pending: %d (failed=%d)", pending, failedCount)
	}
	// advance time and retry, waiting for the backoff (up to 5 times)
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
		t.Fatalf("did not recover: done=%d failed=%d", done, failed)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.issues) != 1 {
		t.Fatalf("no issue was created: %d", len(m.issues))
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
		t.Fatalf("not marked failed after reaching the limit: %d", failedCount)
	}
	// a manual resync returns it to pending
	n, err := syncer.ResyncTask(ctx, "TASK-000004")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("unexpected resync count: %d", n)
	}
	m.mu.Lock()
	m.failAll = false
	m.mu.Unlock()
	time.Sleep(5 * time.Millisecond)
	if done, _, err := syncer.ProcessPending(ctx, 10); err != nil || done != 1 {
		t.Fatalf("resync failed: done=%d err=%v", done, err)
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
			t.Fatalf("label %q is missing: %v", w, labels)
		}
	}
}

// typeResolver resolves a repository per task type for tests.
type typeResolver struct{}

func (typeResolver) GiteaTarget(project, taskType string) (string, string, bool) {
	switch taskType {
	case "unit-test":
		return "example-org", "sample-driver", true
	default:
		return "example-org", "sample-product", true
	}
}

// TestIssueTargetFollowsTaskType verifies that the issue target repository
// switches according to the task type.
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
		// leave GiteaOwner/Repo empty so the resolver is used
		tk.GiteaOwner, tk.GiteaRepo = "", ""
		if err := syncer.EnqueueTaskCreated(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if done, failed, err := syncer.ProcessPending(ctx, 10); err != nil || done != 2 || failed != 0 {
		t.Fatalf("sync failed: done=%d failed=%d err=%v", done, failed, err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.byRepo["sample-product"]) != 1 {
		t.Fatalf("the bug-reproduction issue was not created in sample-product: %v", m.byRepo)
	}
	if len(m.byRepo["sample-driver"]) != 1 {
		t.Fatalf("the unit-test issue was not created in sample-driver: %v", m.byRepo)
	}
}
