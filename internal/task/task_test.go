package task_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/database"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/storage"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// newStore creates a Store for tests.
func newStore(t *testing.T) *task.Store {
	t.Helper()
	s, _ := newStoreWithDB(t)
	return s
}

// newStoreWithDB returns a Store and the underlying *sql.DB for tests.
func newStoreWithDB(t *testing.T) (*task.Store, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := database.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("cannot open the database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	fs, err := storage.New(storage.Options{Root: filepath.Join(dir, "exchange"), MaxFileBytes: 1 << 20, MaxUploadBytes: 1 << 20, MaxTotalBytes: 10 << 20})
	if err != nil {
		t.Fatalf("cannot initialise storage: %v", err)
	}
	st := task.New(db.SQL(), task.Options{
		LeaseDuration:     time.Minute,
		HeartbeatInterval: 10 * time.Second,
		MaxRetries:        3,
		MaxTitleLen:       300,
		TasksPerProjectCheck: func(p string) bool {
			return p == "sample-product" || p == "development-tools"
		},
		TaskTypeCheck: func(tt string) bool { return tt != "unknown" },
		ObjectStore:   fs,
		Artifacts:     fs,
		StorageRoot:   fs.Root(),
	})
	return st, db.SQL()
}

func createTask(t *testing.T, s *task.Store, title, idem string) *model.Task {
	t.Helper()
	tk, _, err := s.CreateTask(context.Background(), task.CreateTaskParams{
		Project: "sample-product", TaskType: "bug-reproduction", Title: title,
		Description: "test request", Priority: model.PriorityNormal, Requester: "ado-agent",
		IdempotencyKey: idem,
		Source:         model.Source{System: "azure-devops", WorkItemID: "12345", WorkItemType: "Bug"},
	})
	if err != nil {
		t.Fatalf("cannot create the task: %v", err)
	}
	return tk
}

func TestCreateAndGetTask(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "RTSP recording stops", "")
	if tk.TaskID != "TASK-000001" {
		t.Fatalf("unexpected task ID: %s", tk.TaskID)
	}
	if tk.Status != model.StatusQueued {
		t.Fatalf("initial status is not queued: %s", tk.Status)
	}
	got, err := s.GetTask(ctx, tk.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "RTSP recording stops" || got.Source.WorkItemID != "12345" {
		t.Fatalf("returned content does not match: %+v", got)
	}
}

func TestDuplicateTaskByIdempotencyKey(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	first := createTask(t, s, "duplicate test", "idem-1")
	second, created, err := s.CreateTask(ctx, task.CreateTaskParams{
		Project: "sample-product", TaskType: "bug-reproduction", Title: "duplicate test (second attempt)",
		Priority: model.PriorityNormal, Requester: "ado-agent", IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("the second submission returned an error: %v", err)
	}
	if created {
		t.Fatal("the second submission should return the existing task, not create one")
	}
	if second.TaskID != first.TaskID {
		t.Fatalf("did not return the existing task: %s != %s", second.TaskID, first.TaskID)
	}
	tasks, total, err := s.ListTasks(ctx, task.ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(tasks) != 1 {
		t.Fatalf("a duplicate was registered: total=%d", total)
	}
}

func TestConcurrentClaimOnlyOneSucceeds(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "concurrent claim test", "")

	const n = 8
	var wg sync.WaitGroup
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.ClaimTask(ctx, task.ClaimParams{
				TaskID: tk.TaskID, AgentID: "agent-" + string(rune('a'+i)),
			})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("%d concurrent claims succeeded (expected exactly 1)", success)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusClaimed {
		t.Fatalf("status is not claimed: %s", got.Status)
	}
}

func TestStateTransitionValidation(t *testing.T) {
	if model.CanTransition(model.StatusQueued, model.StatusCompleted) {
		t.Fatal("queued -> completed must be forbidden")
	}
	if !model.CanTransition(model.StatusQueued, model.StatusClaimed) {
		t.Fatal("queued -> claimed must be allowed")
	}
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "transition test", "")
	if _, err := s.CompleteTask(ctx, tk.TaskID, "", "ado-agent"); err == nil {
		t.Fatal("complete_task must not work from queued")
	}
}

func TestLeaseExpiryRejectsOldLease(t *testing.T) {
	s, db := newStoreWithDB(t)
	ctx := context.Background()
	tk := createTask(t, s, "lease expiry test", "")
	claim, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, claim.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	// force the lease into the past so it gets reaped
	if _, err := db.ExecContext(ctx, `UPDATE tasks SET lease_expires_at = ? WHERE task_id = ?`,
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano), tk.TaskID); err != nil {
		t.Fatal(err)
	}
	reaped, err := s.ReapExpiredLeases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(reaped) != 1 {
		t.Fatalf("unexpected number of reaped tasks: %v", reaped)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusQueued {
		t.Fatalf("status after reaping is not queued: %s", got.Status)
	}
	// submissions with the stale lease are rejected
	if _, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: claim.LeaseID, AgentID: "worker1", Summary: "late submission",
	}); err == nil {
		t.Fatal("a result submission with a stale lease was not rejected")
	}
}

func TestOldLeaseCannotOverwriteResult(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "prevent overwrites from a stale lease", "")
	c1, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c1.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	// another agent cannot claim the task
	if _, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker2"}); err == nil {
		t.Fatal("a claimed task must not be claimable by another agent")
	}
	// progress updates and result submissions with a wrong lease ID are rejected
	if _, err := s.UpdateProgress(ctx, tk.TaskID, "bogus-lease", "worker1", 50, "x", 100); err == nil {
		t.Fatal("an update with a wrong lease ID was not rejected")
	}
	if _, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: "bogus-lease", AgentID: "worker1", Summary: "x",
	}); err == nil {
		t.Fatal("a result submission with a wrong lease ID was not rejected")
	}
}

func TestRetryKeepsPreviousResults(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "keep results across retries", "")
	c, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	r1, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		Summary: "first result", ReproStatus: model.ReproReproduced,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RetryTask(ctx, tk.TaskID, "ado-agent", "retry to confirm reproducibility"); err != nil {
		t.Fatal(err)
	}
	c2, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker2"})
	if err != nil {
		t.Fatal(err)
	}
	if c2.Run != 2 {
		t.Fatalf("run of the second attempt is not 2: %d", c2.Run)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c2.LeaseID, "worker2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c2.LeaseID, AgentID: "worker2",
		Summary: "second result", ReproStatus: model.ReproNotReproduced,
	}); err != nil {
		t.Fatal(err)
	}
	// the first result is still present
	old, err := s.GetResult(ctx, tk.TaskID, 1)
	if err != nil {
		t.Fatalf("a past result was lost: %v", err)
	}
	if old.ID != r1.ID || old.ReproStatus != model.ReproReproduced {
		t.Fatalf("a past result was overwritten: %+v", old)
	}
	newest, err := s.GetResult(ctx, tk.TaskID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if newest.Run != 2 {
		t.Fatalf("unexpected run number for the latest result: %d", newest.Run)
	}
}

func TestInformationRequestFlow(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "information request", "")
	c, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	req, err := s.RequestInformation(ctx, task.RequestInformationParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		NeededInformation: "the camera firmware version is required",
		Reason:            "to match the reproduction environment",
		RelatedWorkItemID: "12345",
		Questions:         []string{"which camera model was used?", "is the firmware v1.2?"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusWaitingInformation {
		t.Fatalf("status is not waiting-information: %s", got.Status)
	}
	pending, total, err := s.ListInformationRequests(ctx, tk.TaskID, true, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(pending) != 1 || pending[0].ID != req.ID {
		t.Fatalf("open information requests could not be retrieved: total=%d", total)
	}
	reply, after, err := s.ProvideInformation(ctx, task.ProvideInformationParams{
		CommentID: req.ID, Body: "camera is AC-1000, firmware v1.2", Provider: "ado-agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Kind != model.CommentKindInfoProvided {
		t.Fatalf("unexpected kind for the provided comment: %s", reply.Kind)
	}
	if after.Status != model.StatusQueued {
		t.Fatalf("the task is not workable (queued) after answering: %s", after.Status)
	}
	pending, total, _ = s.ListInformationRequests(ctx, tk.TaskID, true, 10, 0)
	if total != 0 {
		t.Fatalf("answered requests remain unanswered: %d", total)
	}
}

func TestSubmitResultWithoutExecutedTests(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "result submission", "")
	c, _ := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	r, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		Summary: "submitted without running tests", ReproStatus: model.ReproNotTested,
		Payload: model.ResultPayload{
			TestsPerformed: []model.TestCase{
				{Name: "long recording", Executed: false, Result: ""},
				{Name: "reconnect", Executed: true, Result: "passed"},
			},
			Reproduction: &model.ReproductionDetail{
				Steps: []string{"connect camera", "10-minute recording"}, Expected: "continuous recording",
				Actual: "stops after 5 minutes", ReproCount: 3, Passed: 1, Failed: 1,
				NotExecuted: []string{"24-hour continuous"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Markdown == "" {
		t.Fatal("markdown was not generated")
	}
	t.Logf("generated markdown:\n%s", r.Markdown)
	// the not-executed flag is preserved
	if len(r.Payload.TestsPerformed) != 2 || r.Payload.TestsPerformed[0].Executed {
		t.Fatalf("information about tests that were not run was lost: %+v", r.Payload.TestsPerformed)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusResultReady {
		t.Fatalf("status is not result-ready: %s", got.Status)
	}
}

func TestFullLifecycleToCompleted(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "full lifecycle", "")
	c, _ := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	r, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		Summary: "reproduced", ReproStatus: model.ReproReproduced,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewResult(ctx, r.ID, task.ReviewApprove, "LGTM", "ado-agent"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusReviewing {
		t.Fatalf("status is not reviewing: %s", got.Status)
	}
	if _, err := s.AcknowledgeResult(ctx, r.ID, "ADO #12345 ã«ç»é²æ¸ã¿", "ado-agent"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusPublished {
		t.Fatalf("status is not published: %s", got.Status)
	}
	final, err := s.CompleteTask(ctx, tk.TaskID, "done", "ado-agent")
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != model.StatusCompleted || final.CompletedAt == nil {
		t.Fatalf("status is not completed: %s", final.Status)
	}
}

func TestProjectAndTypeRestriction(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, _, err := s.CreateTask(ctx, task.CreateTaskParams{
		Project: "unknown-project", TaskType: "bug-reproduction", Title: "x",
	}); err == nil {
		t.Fatal("a task for an unconfigured project must not be accepted")
	}
	if _, _, err := s.CreateTask(ctx, task.CreateTaskParams{
		Project: "sample-product", TaskType: "unknown", Title: "x",
	}); err == nil {
		t.Fatal("a task with an unsupported type must not be accepted")
	}
}
