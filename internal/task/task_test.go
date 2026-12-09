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

// newStore はテスト用の Store を作ります。
func newStore(t *testing.T) *task.Store {
	t.Helper()
	s, _ := newStoreWithDB(t)
	return s
}

// newStoreWithDB はテスト用の Store と *sql.DB を返します。
func newStoreWithDB(t *testing.T) (*task.Store, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := database.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("DB を開けません: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	fs, err := storage.New(storage.Options{Root: filepath.Join(dir, "exchange"), MaxFileBytes: 1 << 20, MaxUploadBytes: 1 << 20, MaxTotalBytes: 10 << 20})
	if err != nil {
		t.Fatalf("storage を初期化できません: %v", err)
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
		Description: "テスト依頼", Priority: model.PriorityNormal, Requester: "ado-agent",
		IdempotencyKey: idem,
		Source:         model.Source{System: "azure-devops", WorkItemID: "12345", WorkItemType: "Bug"},
	})
	if err != nil {
		t.Fatalf("タスクを作成できません: %v", err)
	}
	return tk
}

func TestCreateAndGetTask(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "RTSP録画が停止する", "")
	if tk.TaskID != "TASK-000001" {
		t.Fatalf("タスクIDが想定外です: %s", tk.TaskID)
	}
	if tk.Status != model.StatusQueued {
		t.Fatalf("初期状態が queued ではありません: %s", tk.Status)
	}
	got, err := s.GetTask(ctx, tk.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "RTSP録画が停止する" || got.Source.WorkItemID != "12345" {
		t.Fatalf("取得内容が一致しません: %+v", got)
	}
}

func TestDuplicateTaskByIdempotencyKey(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	first := createTask(t, s, "重複テスト", "idem-1")
	second, created, err := s.CreateTask(ctx, task.CreateTaskParams{
		Project: "sample-product", TaskType: "bug-reproduction", Title: "重複テスト(2回目)",
		Priority: model.PriorityNormal, Requester: "ado-agent", IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("2回目の登録がエラーになりました: %v", err)
	}
	if created {
		t.Fatal("2回目は新規作成ではなく既存を返すべきです")
	}
	if second.TaskID != first.TaskID {
		t.Fatalf("既存タスクを返していません: %s != %s", second.TaskID, first.TaskID)
	}
	tasks, total, err := s.ListTasks(ctx, task.ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(tasks) != 1 {
		t.Fatalf("重複登録されています: total=%d", total)
	}
}

func TestConcurrentClaimOnlyOneSucceeds(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "同時確保テスト", "")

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
		t.Fatalf("同時確保の成功数が %d でした(1 であるべき)", success)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusClaimed {
		t.Fatalf("状態が claimed ではありません: %s", got.Status)
	}
}

func TestStateTransitionValidation(t *testing.T) {
	if model.CanTransition(model.StatusQueued, model.StatusCompleted) {
		t.Fatal("queued→completed は禁止されているべきです")
	}
	if !model.CanTransition(model.StatusQueued, model.StatusClaimed) {
		t.Fatal("queued→claimed は許可されているべきです")
	}
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "遷移テスト", "")
	if _, err := s.CompleteTask(ctx, tk.TaskID, "", "ado-agent"); err == nil {
		t.Fatal("queued から complete_task できてはいけません")
	}
}

func TestLeaseExpiryRejectsOldLease(t *testing.T) {
	s, db := newStoreWithDB(t)
	ctx := context.Background()
	tk := createTask(t, s, "リース期限テスト", "")
	claim, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, claim.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	// リースを過去に強制して回収する
	if _, err := db.ExecContext(ctx, `UPDATE tasks SET lease_expires_at = ? WHERE task_id = ?`,
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano), tk.TaskID); err != nil {
		t.Fatal(err)
	}
	reaped, err := s.ReapExpiredLeases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(reaped) != 1 {
		t.Fatalf("回収されたタスク数が想定外です: %v", reaped)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusQueued {
		t.Fatalf("回収後の状態が queued ではありません: %s", got.Status)
	}
	// 古いリースでの結果提出は拒否される
	if _, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: claim.LeaseID, AgentID: "worker1", Summary: "遅延提出",
	}); err == nil {
		t.Fatal("古いリースでの結果提出が拒否されていません")
	}
}

func TestOldLeaseCannotOverwriteResult(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "古いリースの上書き防止", "")
	c1, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c1.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	// 別エージェントは確保できない
	if _, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker2"}); err == nil {
		t.Fatal("確保済みタスクを別エージェントが確保できてはいけません")
	}
	// 誤ったリースIDでは進捗更新・結果提出が拒否される
	if _, err := s.UpdateProgress(ctx, tk.TaskID, "bogus-lease", "worker1", 50, "x", 100); err == nil {
		t.Fatal("不正なリースIDでの更新が拒否されていません")
	}
	if _, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: "bogus-lease", AgentID: "worker1", Summary: "x",
	}); err == nil {
		t.Fatal("不正なリースIDでの結果提出が拒否されていません")
	}
}

func TestRetryKeepsPreviousResults(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "再実行で結果を保持", "")
	c, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	r1, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		Summary: "1回目の結果", ReproStatus: model.ReproReproduced,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RetryTask(ctx, tk.TaskID, "ado-agent", "再現性確認のため再実行"); err != nil {
		t.Fatal(err)
	}
	c2, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker2"})
	if err != nil {
		t.Fatal(err)
	}
	if c2.Run != 2 {
		t.Fatalf("2回目の run が 2 ではありません: %d", c2.Run)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c2.LeaseID, "worker2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c2.LeaseID, AgentID: "worker2",
		Summary: "2回目の結果", ReproStatus: model.ReproNotReproduced,
	}); err != nil {
		t.Fatal(err)
	}
	// 1回目の結果が残っている
	old, err := s.GetResult(ctx, tk.TaskID, 1)
	if err != nil {
		t.Fatalf("過去の結果が失われています: %v", err)
	}
	if old.ID != r1.ID || old.ReproStatus != model.ReproReproduced {
		t.Fatalf("過去の結果が上書きされています: %+v", old)
	}
	newest, err := s.GetResult(ctx, tk.TaskID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if newest.Run != 2 {
		t.Fatalf("最新結果の run が想定外です: %d", newest.Run)
	}
}

func TestInformationRequestFlow(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "追加情報要求", "")
	c, err := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	req, err := s.RequestInformation(ctx, task.RequestInformationParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		NeededInformation: "カメラのファームウェアバージョンが必要です",
		Reason:            "再現環境を合わせるため",
		RelatedWorkItemID: "12345",
		Questions:         []string{"使用したカメラ型式は?", "ファームは v1.2 ですか?"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusWaitingInformation {
		t.Fatalf("waiting-information になっていません: %s", got.Status)
	}
	pending, total, err := s.ListInformationRequests(ctx, tk.TaskID, true, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(pending) != 1 || pending[0].ID != req.ID {
		t.Fatalf("未回答の情報要求が取得できません: total=%d", total)
	}
	reply, after, err := s.ProvideInformation(ctx, task.ProvideInformationParams{
		CommentID: req.ID, Body: "カメラは AC-1000, ファーム v1.2 です", Provider: "ado-agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Kind != model.CommentKindInfoProvided {
		t.Fatalf("提供コメントの種別が不正です: %s", reply.Kind)
	}
	if after.Status != model.StatusQueued {
		t.Fatalf("回答後に作業再開可能(queued)になっていません: %s", after.Status)
	}
	pending, total, _ = s.ListInformationRequests(ctx, tk.TaskID, true, 10, 0)
	if total != 0 {
		t.Fatalf("回答済みが未回答として残っています: %d", total)
	}
}

func TestSubmitResultWithoutExecutedTests(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "結果提出", "")
	c, _ := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	r, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		Summary: "未実施のまま提出", ReproStatus: model.ReproNotTested,
		Payload: model.ResultPayload{
			TestsPerformed: []model.TestCase{
				{Name: "長時間録画", Executed: false, Result: ""},
				{Name: "再接続", Executed: true, Result: "passed"},
			},
			Reproduction: &model.ReproductionDetail{
				Steps: []string{"カメラ接続", "10分録画"}, Expected: "継続録画",
				Actual: "5分で停止", ReproCount: 3, Passed: 1, Failed: 1,
				NotExecuted: []string{"24時間連続"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Markdown == "" {
		t.Fatal("Markdown が生成されていません")
	}
	t.Logf("生成された Markdown:\n%s", r.Markdown)
	// 未実施フラグが保持されている
	if len(r.Payload.TestsPerformed) != 2 || r.Payload.TestsPerformed[0].Executed {
		t.Fatalf("未実施テストの情報が保持されていません: %+v", r.Payload.TestsPerformed)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusResultReady {
		t.Fatalf("result-ready になっていません: %s", got.Status)
	}
}

func TestFullLifecycleToCompleted(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	tk := createTask(t, s, "一連の流れ", "")
	c, _ := s.ClaimTask(ctx, task.ClaimParams{TaskID: tk.TaskID, AgentID: "worker1"})
	if _, _, err := s.StartTask(ctx, tk.TaskID, c.LeaseID, "worker1"); err != nil {
		t.Fatal(err)
	}
	r, err := s.SubmitResult(ctx, task.SubmitResultParams{
		TaskID: tk.TaskID, LeaseID: c.LeaseID, AgentID: "worker1",
		Summary: "再現しました", ReproStatus: model.ReproReproduced,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewResult(ctx, r.ID, task.ReviewApprove, "LGTM", "ado-agent"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusReviewing {
		t.Fatalf("reviewing になっていません: %s", got.Status)
	}
	if _, err := s.AcknowledgeResult(ctx, r.ID, "ADO #12345 ã«ç»é²æ¸ã¿", "ado-agent"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetTask(ctx, tk.TaskID)
	if got.Status != model.StatusPublished {
		t.Fatalf("published になっていません: %s", got.Status)
	}
	final, err := s.CompleteTask(ctx, tk.TaskID, "完了", "ado-agent")
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != model.StatusCompleted || final.CompletedAt == nil {
		t.Fatalf("completed になっていません: %s", final.Status)
	}
}

func TestProjectAndTypeRestriction(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if _, _, err := s.CreateTask(ctx, task.CreateTaskParams{
		Project: "unknown-project", TaskType: "bug-reproduction", Title: "x",
	}); err == nil {
		t.Fatal("未設定プロジェクトが登録できてはいけません")
	}
	if _, _, err := s.CreateTask(ctx, task.CreateTaskParams{
		Project: "sample-product", TaskType: "unknown", Title: "x",
	}); err == nil {
		t.Fatal("未対応の作業種別が登録できてはいけません")
	}
}
