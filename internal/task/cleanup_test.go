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

// completeTask はタスクを completed まで進めます(結果あり・レビュー状態を指定)。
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
		Summary: "結果", ReproStatus: model.ReproReproduced,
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
			if _, err := s.AcknowledgeResult(ctx, r.ID, "ADO 反映済み", "ado-agent"); err != nil {
				t.Fatalf("acknowledge: %v", err)
			}
		}
	case model.ReviewRevisionRequested:
		if _, err := s.ReviewResult(ctx, r.ID, task.ReviewRevision, "再調査", "ado-agent"); err != nil {
			t.Fatalf("revision: %v", err)
		}
	case model.ReviewPending:
		// 何もしない(pending のまま)
	}
	if _, err := s.CompleteTask(ctx, taskID, "完了", "ado-agent"); err != nil {
		t.Fatalf("complete: %v", err)
	}
}

func TestCleanupDeletesOnlyAcknowledgedCompletedTasks(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	// 1. ADO 反映済みの完了タスク(対象になるべき)
	okTask := createTask(t, s, "反映済み", "")
	completeTask(t, s, okTask.TaskID, model.ReviewApproved, true)

	// 2. 完了だが結果が未レビュー(pending)→ 対象外
	pendingTask := createTask(t, s, "未レビュー", "")
	completeTask(t, s, pendingTask.TaskID, model.ReviewPending, false)

	// 3. 完了・承認済みだが ADO 未反映 → 対象外
	unackedTask := createTask(t, s, "未反映", "")
	completeTask(t, s, unackedTask.TaskID, model.ReviewApproved, false)

	// 4. 進行中 → 対象外
	activeTask := createTask(t, s, "進行中", "")
	if _, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: activeTask.TaskID, AgentID: "w"}); err != nil {
		t.Fatal(err)
	}

	plan, err := s.PlanCleanup(ctx, task.CleanupParams{OlderThanDays: 0, Now: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 1 {
		t.Fatalf("対象件数が想定外です: %d (%+v)", plan.TaskCount, plan.Tasks)
	}
	if plan.Tasks[0].TaskID != okTask.TaskID {
		t.Fatalf("対象タスクが想定外です: %s", plan.Tasks[0].TaskID)
	}
	if plan.SkippedPending != 1 {
		t.Fatalf("未レビュー除外件数が想定外です: %d", plan.SkippedPending)
	}
}

// TestCleanupSkipsRevisionRequested は revision-requested の結果を持つタスクが
// 対象外になることを確認します。
//
// 状態遷移上 revision-requested の後は running に戻るため completed にはなれませんが、
// 過去データや手動操作を想定し、DB 上で直接「完了 + revision-requested」を作って検証します。
func TestCleanupSkipsRevisionRequested(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "修正依頼中", "")
	completeTask(t, s, tk.TaskID, model.ReviewApproved, true)

	// 承認済み結果を revision-requested に差し替える(完了状態は維持)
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
		t.Fatalf("revision-requested のタスクが対象になっています: %+v", plan.Tasks)
	}
}

func TestCleanupRespectsAgeCutoff(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "古いタスク", "")
	completeTask(t, s, tk.TaskID, model.ReviewApproved, true)

	// 期限に満たない(now から見て新しい)→ 対象外
	plan, err := s.PlanCleanup(ctx, task.CleanupParams{OlderThanDays: 365, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 0 {
		t.Fatalf("期限内のタスクが対象になっています: %+v", plan.Tasks)
	}
	// 1年後から見れば対象
	plan, err = s.PlanCleanup(ctx, task.CleanupParams{OlderThanDays: 365, Now: time.Now().AddDate(1, 1, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TaskCount != 1 {
		t.Fatalf("期限超過のタスクが対象になっていません: %+v", plan.Tasks)
	}
}

func TestApplyCleanupDeletesFilesButKeepsHistory(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "成果物あり", "")
	c, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker-clean"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker-clean"); err != nil {
		t.Fatal(err)
	}
	// 成果物を2つ登録(logs と input)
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
		Summary: "結果", ReproStatus: model.ReproReproduced,
		Artifacts: []string{logA.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewResult(ctx, r.ID, task.ReviewApprove, "ok", "ado-agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcknowledgeResult(ctx, r.ID, "反映", "ado-agent"); err != nil {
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
		t.Fatalf("削除結果が想定外です: plan=%d deleted=%d", plan.TaskCount, res.DeletedArtifacts)
	}

	// logs の実ファイルは消え、input は残る
	root := s.StorageRootForTest()
	if _, err := os.Stat(filepath.Join(root, logA.RelativePath)); !os.IsNotExist(err) {
		t.Fatalf("logs のファイルが残っています: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, inA.RelativePath)); err != nil {
		t.Fatalf("input のファイルが消えています: %v", err)
	}

	// 履歴は残る(タスク・結果・メタデータ)
	if _, err := s.GetTask(ctx, tk.TaskID); err != nil {
		t.Fatalf("タスク履歴が消えています: %v", err)
	}
	if _, err := s.GetResult(ctx, tk.TaskID, 0); err != nil {
		t.Fatalf("結果が消えています: %v", err)
	}
	if _, err := s.GetArtifact(ctx, logA.ID); err != nil {
		t.Fatalf("成果物メタデータが消えています: %v", err)
	}
}

func TestCleanupRejectsPathTraversal(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "パス検査", "")
	completeTask(t, s, tk.TaskID, model.ReviewApproved, true)

	// 保存領域外を指すパスを直接DBに入れても削除されないこと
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
		t.Fatalf("領域外パスが拒否されていません: %+v", res)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("保存領域外のファイルが削除されました")
	}
}
