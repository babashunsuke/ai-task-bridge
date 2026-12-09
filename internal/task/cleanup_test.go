package task_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

// completeTask drives a task to completed with a result and the given review state.
func completeTask(t *testing.T, s *task.Store, taskID string, review model.ReviewStatus, acknowledge bool) {
	t.Helper()
	ctx := context.Background()
	c, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: taskID, AgentID: "worker-clean"})
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, _, err := s.StartTask(ctx, taskID, c.LeaseID, "worker-clean"); err != nil {
		t.Fatalf("start: %v", err)
	}
	r, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: taskID, LeaseID: c.LeaseID, AgentID: "worker-clean",
		Summary: "result", ReproStatus: model.ReproReproduced,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	switch review {
	case model.ReviewApproved:
		if _, err := s.ReviewResult(ctx, r.ID, task.ReviewApprove, "ok", "ado-agent"); err != nil {
			t.Fatalf("approve: %v", err)
		}
		if acknowledge {
			if _, err := s.AcknowledgeResult(ctx, r.ID, "acknowledged to ADO", "ado-agent"); err != nil {
				t.Fatalf("acknowledge: %v", err)
			}
		}
	case model.ReviewRevisionRequested:
		if _, err := s.ReviewResult(ctx, r.ID, task.ReviewRevision, "investigate further", "ado-agent"); err != nil {
			t.Fatalf("revision: %v", err)
		}
	case model.ReviewPending:
		// do nothing (stays pending)
	}
	if _, err := s.CompleteTask(ctx, taskID, "done", "ado-agent"); err != nil {
		t.Fatalf("complete: %v", err)
	}
}

func TestCleanupDeletesOnlyAcknowledgedCompletedTasks(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	// 1. completed and acknowledged to ADO (should be a target)
	okTask := createTask(t, s, "acknowledged", "")
	completeTask(t, s, okTask.TaskID, model.ReviewApproved, true)

	// 2. completed but the result is unreviewed (pending) -> excluded
	pendingTask := createTask(t, s, "unreviewed", "")
	completeTask(t, s, pendingTask.TaskID, model.ReviewPending, false)

	// 3. completed and approved but not acknowledged -> excluded
	unackedTask := createTask(t, s, "not acknowledged", "")
	completeTask(t, s, unackedTask.TaskID, model.ReviewApproved, false)

	// 4. in progress -> excluded
	activeTask := createTask(t, s, "in progress", "")
	if _, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: activeTask.TaskID, AgentID: "w"}); err != nil {
		t.Fatal(err)
	}

	plan, err := s.PlanCleanup(ctx, task.CleanupParams{OlderThanDays: 0, Now: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 1 {
		t.Fatalf("unexpected target count: %d (%+v)", plan.TaskCount, plan.Tasks)
	}
	if plan.Tasks[0].TaskID != okTask.TaskID {
		t.Fatalf("unexpected target task: %s", plan.Tasks[0].TaskID)
	}
	if plan.SkippedPending != 1 {
		t.Fatalf("unexpected number of excluded unreviewed tasks: %d", plan.SkippedPending)
	}
}

// TestCleanupSkipsRevisionRequested verifies that tasks whose results are
// are excluded.
//
// Normally a revision request returns the task to running, so it cannot reach completed;
// this test builds "completed + revision-requested" directly to cover legacy data.
func TestCleanupSkipsRevisionRequested(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "revision requested", "")
	completeTask(t, s, tk.TaskID, model.ReviewApproved, true)

	// switch the approved result to revision-requested (state stays completed)
	if _, err := s.DBForCleanupTest().ExecContext(ctx,
		`UPDATE task_results SET review_status = 'revision-requested' WHERE task_id = ?`,
		tk.TaskID); err != nil {
		t.Fatal(err)
	}

	plan, err := s.PlanCleanup(ctx, task.CleanupParams{OlderThanDays: 0, Now: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 0 {
		t.Fatalf("a revision-requested task became a target: %+v", plan.Tasks)
	}
}

func TestCleanupRespectsAgeCutoff(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "old task", "")
	completeTask(t, s, tk.TaskID, model.ReviewApproved, true)

	// within the retention window (recent) -> excluded
	plan, err := s.PlanCleanup(ctx, task.CleanupParams{OlderThanDays: 365, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 0 {
		t.Fatalf("a task within the retention window became a target: %+v", plan.Tasks)
	}
	// a year later it becomes a target
	plan, err = s.PlanCleanup(ctx, task.CleanupParams{OlderThanDays: 365, Now: time.Now().AddDate(1, 1, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 1 {
		t.Fatalf("an expired task was not selected: %+v", plan.Tasks)
	}
}

func TestApplyCleanupDeletesFilesButKeepsHistory(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "with artifacts", "")
	c, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker-clean"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker-clean"); err != nil {
		t.Fatal(err)
	}
	// register two artifacts (logs and input)
	logA, err := s.SaveArtifact(ctx, task.RegisterArtifactParams{
		TaskID: tk.TaskID, Category: "logs", Filename: "a.log",
		Data: []byte("log-a"), AgentID: "worker-clean",
	})
	if err != nil {
		t.Fatal(err)
	}
	inA, err := s.SaveArtifact(ctx, task.RegisterArtifactParams{
		TaskID: tk.TaskID, Category: "input", Filename: "input.bin",
		Data: []byte("must-keep"), AgentID: "worker-clean",
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker-clean",
		Summary: "result", ReproStatus: model.ReproReproduced,
		Artifacts: []string{logA.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewResult(ctx, r.ID, task.ReviewApprove, "ok", "ado-agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcknowledgeResult(ctx, r.ID, "published", "ado-agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteTask(ctx, tk.TaskID, "", "ado-agent"); err != nil {
		t.Fatal(err)
	}

	plan, res, err := s.ApplyCleanup(ctx, task.CleanupParams{OlderThanDays: 0, Now: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 1 || res.DeletedArtifacts != 1 {
		t.Fatalf("unexpected deletion result: plan=%d deleted=%d", plan.TaskCount, res.DeletedArtifacts)
	}

	// the log file is deleted, the input file remains
	root := s.StorageRootForTest()
	if _, err := os.Stat(filepath.Join(root, logA.RelativePath)); !os.IsNotExist(err) {
		t.Fatalf("the log file still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, inA.RelativePath)); err != nil {
		t.Fatalf("the input file was deleted: %v", err)
	}

	// history is kept (task, result, metadata)
	if _, err := s.GetTask(ctx, tk.TaskID); err != nil {
		t.Fatalf("task history was deleted: %v", err)
	}
	if _, err := s.GetResult(ctx, tk.TaskID, 0); err != nil {
		t.Fatalf("the result was deleted: %v", err)
	}
	if _, err := s.GetArtifact(ctx, logA.ID); err != nil {
		t.Fatalf("artifact metadata was deleted: %v", err)
	}
}

func TestCleanupRejectsPathTraversal(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "path check", "")
	completeTask(t, s, tk.TaskID, model.ReviewApproved, true)

	// a path pointing outside the root must not be deleted, even if inserted directly
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DBForCleanupTest().ExecContext(ctx,
		`INSERT INTO task_artifacts (id, task_id, run, category, filename, relative_path,
		 size_bytes, content_type, sha256, registered_by, created_at)
		 VALUES ('evil','`+tk.TaskID+`',1,'logs','outside.txt','../../../outside.txt',1,'text/plain','x','w','2024-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	_, res, err := s.ApplyCleanup(ctx, task.CleanupParams{OlderThanDays: 0, Now: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if res.FailedArtifacts != 1 {
		t.Fatalf("a path outside the root was not rejected: %+v", res)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("a file outside the storage root was deleted")
	}
}
