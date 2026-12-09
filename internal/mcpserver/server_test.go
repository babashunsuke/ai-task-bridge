package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/database"
	"github.com/babashunsuke/ai-task-bridge/internal/mcpserver"
	"github.com/babashunsuke/ai-task-bridge/internal/storage"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

type env struct {
	URL  string
	Auth *auth.Authenticator
	HTTP *httptest.Server
}

type bearerTransport struct {
	token string
	base  http.RoundTripper
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func setup(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	db, err := database.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	fs, err := storage.New(storage.Options{Root: filepath.Join(dir, "exchange"), MaxFileBytes: 1 << 20, MaxUploadBytes: 1 << 20, MaxTotalBytes: 10 << 20})
	if err != nil {
		t.Fatal(err)
	}
	store := task.New(db.SQL(), task.Options{
		LeaseDuration: time.Minute, HeartbeatInterval: 10 * time.Second, MaxRetries: 3,
		TasksPerProjectCheck: func(p string) bool { return p == "sample-product" || p == "development-tools" },
		TaskTypeCheck:        func(tt string) bool { return tt != "unknown" },
		ObjectStore:          fs, Artifacts: fs,
	})
	a := auth.New(db.SQL())
	agents := []auth.AgentRecord{
		{AgentID: "ado-agent", AgentName: "AdoAgent", Role: auth.RoleRequester,
			Token: "token-ado", Enabled: true, SupportedProjects: []string{"sample-product"}},
		{AgentID: "sample-worker-agent", AgentName: "SampleWorker", Role: auth.RoleWorker,
			Token: "token-sample-worker", Enabled: true, SupportedProjects: []string{"sample-product"},
			SupportedTaskTypes: []string{"bug-reproduction", "code-analysis"}},
		{AgentID: "observer", AgentName: "Obs", Role: auth.RoleObserver,
			Token: "token-observer", Enabled: true},
		{AgentID: "other-worker", AgentName: "Other", Role: auth.RoleWorker,
			Token: "token-other", Enabled: true, SupportedProjects: []string{"other-project"}},
	}
	for _, ag := range agents {
		if err := a.UpsertAgent(context.Background(), ag); err != nil {
			t.Fatal(err)
		}
	}
	deps := mcpserver.Deps{
		Authenticator: a, Service: store,
		Limits:     mcpserver.Limits{DefaultPageSize: 50, MaxPageSize: 200},
		ServerName: "ai-task-bridge", ServerVersion: "test",
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpserver.AuthMiddleware(a, nil, mcpserver.StreamableHandler(deps)))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{URL: srv.URL + "/mcp", Auth: a, HTTP: srv}
}

func connect(t *testing.T, e *env, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:   e.URL,
		HTTPClient: &http.Client{Transport: bearerTransport{token: token, base: http.DefaultTransport}},
		MaxRetries: 1,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("接続できません: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// callTool はツールを呼び出し、テキストを map で返します。
func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s の呼び出しに失敗しました: %v", name, err)
	}
	var text string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	var out map[string]any
	if text != "" {
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatalf("%s の出力を解析できません: %v\n%s", name, err, text)
		}
	}
	return out, res.IsError
}

func TestUnauthenticatedRejected(t *testing.T) {
	e := setup(t)
	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: e.URL, MaxRetries: 1,
	}, nil)
	if err == nil {
		t.Fatal("認証なしで接続できてしまいました")
	}
}

func TestToolsAreListed(t *testing.T) {
	e := setup(t)
	s := connect(t, e, "token-ado")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var names []string
	for tool, err := range s.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, tool.Name)
		if tool.Description == "" {
			t.Fatalf("ツール %s に説明がありません", tool.Name)
		}
		if tool.InputSchema == nil {
			t.Fatalf("ツール %s に入力スキーマがありません", tool.Name)
		}
	}
	want := []string{
		"submit_task", "list_tasks", "get_task", "find_tasks", "cancel_task", "retry_task",
		"claim_task", "claim_next_task", "start_task", "release_task", "heartbeat",
		"update_progress", "block_task", "fail_task", "add_comment", "list_comments",
		"request_information", "list_information_requests", "provide_information",
		"upload_artifact", "register_artifact", "list_artifacts", "get_artifact",
		"submit_result", "get_result", "list_results", "review_result",
		"request_revision", "acknowledge_result", "complete_task",
	}
	have := map[string]bool{}
	for _, n := range names {
		have[n] = true
	}
	for _, w := range want {
		if !have[w] {
			t.Fatalf("ツール %s が登録されていません(登録: %v)", w, names)
		}
	}
}

// TestFullScenario は設計書 §21 のシナリオを MCP 経由で実行します。
func TestFullScenario(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	worker := connect(t, e, "token-sample-worker")

	// 1-3. ADOã¨ã¼ã¸ã§ã³ã が作業依頼を登録
	out, isErr := callTool(t, ado, "submit_task", map[string]any{
		"project":         "sample-product",
		"task_type":       "bug-reproduction",
		"title":           "RTSP録画が途中で停止する",
		"description":     "カメラからの RTSP 録画が 5 分程度で停止する事象の再現テスト",
		"priority":        "high",
		"idempotency_key": "ado-12345-rev7",
		"source": map[string]any{
			"system": "azure-devops", "organization": "example-org",
			"project": "SampleProject", "work_item_id": "12345",
			"work_item_type": "Bug", "revision": "7",
		},
		"related_items": []any{map[string]any{
			"id": "12340", "relation": "parent", "title": "録画機能の安定性",
		}},
		"repository":          "example-org/sample-product",
		"git_ref":             "develop",
		"requested_actions":   []any{"再現テスト", "ログ取得"},
		"acceptance_criteria": []any{"再現可否が判定されている"},
		"constraints":         map[string]any{"allow_source_changes": false},
	})
	if isErr {
		t.Fatalf("submit_task がエラー: %v", out)
	}
	taskID, _ := out["task_id"].(string)
	if taskID == "" {
		t.Fatalf("task_id が返っていません: %v", out)
	}
	if out["status"] != "queued" {
		t.Fatalf("初期状態が queued ではありません: %v", out["status"])
	}

	// 冪等性: 同じキーで再送しても同じタスク
	out2, _ := callTool(t, ado, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "再送",
		"description": "再送", "idempotency_key": "ado-12345-rev7",
	})
	if out2["task_id"] != taskID {
		t.Fatalf("冪等性が保たれていません: %v", out2["task_id"])
	}

	// 4. Linux AI がタスクを取得(claim_next_task)
	claim, isErr := callTool(t, worker, "claim_next_task", map[string]any{})
	if isErr {
		t.Fatalf("claim_next_task がエラー: %v", claim)
	}
	taskObj, ok := claim["task"].(map[string]any)
	if !ok {
		t.Fatalf("確保できるタスクがありません: %v", claim)
	}
	leaseID, _ := taskObj["lease_id"].(string)
	if leaseID == "" {
		t.Fatal("lease_id が返っていません")
	}

	// 5. 作業開始
	start, isErr := callTool(t, worker, "start_task", map[string]any{
		"task_id": taskID, "lease_id": leaseID,
	})
	if isErr {
		t.Fatalf("start_task がエラー: %v", start)
	}
	if start["status"] != "running" {
		t.Fatalf("running になっていません: %v", start["status"])
	}
	storagePath, _ := start["storage_path"].(string)
	if !strings.Contains(storagePath, "sample-product/TASK-") {
		t.Fatalf("ストレージパスが想定外です: %s", storagePath)
	}

	// 6. heartbeat
	if _, isErr := callTool(t, worker, "heartbeat", map[string]any{
		"task_id": taskID, "lease_id": leaseID,
	}); isErr {
		t.Fatal("heartbeat がエラー")
	}

	// 7. 不足情報を要求
	req, isErr := callTool(t, worker, "request_information", map[string]any{
		"task_id":              taskID,
		"lease_id":             leaseID,
		"needed_information":   "使用したカメラとファームウェアのバージョン",
		"reason":               "再現環境を合わせるため",
		"related_work_item_id": "12345",
		"questions":            []any{"カメラ型式は?", "ファームのバージョンは?"},
	})
	if isErr {
		t.Fatalf("request_information がエラー: %v", req)
	}

	// 8. ADOã¨ã¼ã¸ã§ã³ã が未回答の情報要求を確認して回答
	pending, _ := callTool(t, ado, "list_information_requests", map[string]any{})
	items, _ := pending["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("未回答の情報要求が1件ではありません: %v", pending)
	}
	commentID := int64(items[0].(map[string]any)["comment_id"].(float64))
	prov, isErr := callTool(t, ado, "provide_information", map[string]any{
		"comment_id": commentID, "body": "AC-1000, ファーム v1.2 です",
	})
	if isErr {
		t.Fatalf("provide_information がエラー: %v", prov)
	}

	// 9-11. 再度確保して作業、成果物登録
	claim2, _ := callTool(t, worker, "claim_task", map[string]any{"task_id": taskID})
	lease2, _ := claim2["lease_id"].(string)
	if _, isErr := callTool(t, worker, "start_task", map[string]any{
		"task_id": taskID, "lease_id": lease2,
	}); isErr {
		t.Fatal("2回目の start_task がエラー")
	}
	art, isErr := callTool(t, worker, "upload_artifact", map[string]any{
		"task_id":        taskID,
		"filename":       "recorder.log",
		"content_base64": "dGVzdCBsb2c=", // "test log"
		"category":       "logs",
		"content_type":   "text/plain",
	})
	if isErr {
		t.Fatalf("upload_artifact がエラー: %v", art)
	}
	if art["sha256"] == "" {
		t.Fatal("SHA-256 が返っていません")
	}

	// 12. 結果提出
	res, isErr := callTool(t, worker, "submit_result", map[string]any{
		"task_id":      taskID,
		"lease_id":     lease2,
		"summary":      "5分で録画が停止する事象を再現した",
		"repro_status": "reproduced",
		"environment": map[string]any{
			"os": "Ubuntu 24.04", "software_versions": "sample-product 2.3.0",
			"git_commit": "abc1234",
		},
		"tests_performed": []any{
			map[string]any{"name": "10分連続録画", "executed": true, "result": "failed"},
			map[string]any{"name": "24時間連続録画", "executed": false},
		},
		"reproduction": map[string]any{
			"steps":    []any{"カメラ接続", "録画開始", "5分待機"},
			"expected": "録画が継続する", "actual": "5分で停止",
			"reproduction_count": 3, "passed": 1, "failed": 1,
			"cause_candidates": []any{"RTSP keepalive 欠如"},
		},
		"facts":       []any{map[string]any{"statement": "5分で停止", "verified": true}},
		"assumptions": []any{map[string]any{"statement": "NIC の問題かもしれない"}},
	})
	if isErr {
		t.Fatalf("submit_result がエラー: %v", res)
	}
	resultID := int64(res["result_id"].(float64))
	if res["reproduction_status"] != "reproduced" {
		t.Fatalf("再現結果が保持されていません: %v", res)
	}
	md, _ := res["markdown"].(string)
	if !strings.Contains(md, "再現手順") || !strings.Contains(md, "原因候補") {
		t.Fatalf("Markdown が想定と異なります:\n%s", md)
	}

	// 13-14. ADOã¨ã¼ã¸ã§ã³ã が結果取得・確認
	if _, isErr := callTool(t, ado, "get_result", map[string]any{"task_id": taskID}); isErr {
		t.Fatal("get_result がエラー")
	}
	rev, isErr := callTool(t, ado, "review_result", map[string]any{
		"result_id": resultID, "decision": "approved", "comment": "再現確認 OK",
	})
	if isErr {
		t.Fatalf("review_result がエラー: %v", rev)
	}
	if rev["review_status"] != "approved" {
		t.Fatalf("承認されていません: %v", rev["review_status"])
	}

	// 15-16. ADO 反映後に acknowledge_result
	ack, isErr := callTool(t, ado, "acknowledge_result", map[string]any{
		"result_id": resultID, "note": "ADO #12345 にコメント登録済み",
	})
	if isErr {
		t.Fatalf("acknowledge_result がエラー: %v", ack)
	}
	// 17. 完了
	done, isErr := callTool(t, ado, "complete_task", map[string]any{
		"task_id": taskID, "note": "完了",
	})
	if isErr {
		t.Fatalf("complete_task がエラー: %v", done)
	}
	if done["status"] != "completed" {
		t.Fatalf("completed になっていません: %v", done["status"])
	}

	// 最終状態確認
	final, _ := callTool(t, ado, "get_task", map[string]any{"task_id": taskID})
	tk, _ := final["task"].(map[string]any)
	if tk["status"] != "completed" {
		t.Fatalf("最終状態が completed ではありません: %v", tk["status"])
	}
}

func TestPermissionDenied(t *testing.T) {
	e := setup(t)
	observer := connect(t, e, "token-observer")
	worker := connect(t, e, "token-sample-worker")

	// observer は submit_task 不可
	out, isErr := callTool(t, observer, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "x", "description": "y",
	})
	if !isErr {
		t.Fatal("observer が submit_task できてしまいました")
	}
	if errObj, ok := out["error"].(map[string]any); !ok || errObj["code"] != "FORBIDDEN" {
		t.Fatalf("エラーコードが FORBIDDEN ではありません: %v", out)
	}

	// worker は submit_task 不可
	if _, isErr := callTool(t, worker, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "x", "description": "y",
	}); !isErr {
		t.Fatal("worker が submit_task できてしまいました")
	}

	// requester は claim 不可
	ado := connect(t, e, "token-ado")
	if out, isErr := callTool(t, ado, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "x", "description": "y",
	}); isErr {
		t.Fatalf("requester の submit_task が失敗: %v", out)
	}
	tasks, _ := callTool(t, ado, "list_tasks", map[string]any{})
	items, _ := tasks["items"].([]any)
	taskID := items[0].(map[string]any)["task_id"].(string)
	if _, isErr := callTool(t, ado, "claim_task", map[string]any{"task_id": taskID}); !isErr {
		t.Fatal("requester が claim_task できてしまいました")
	}

	// 権限外プロジェクトの worker は claim 不可
	other := connect(t, e, "token-other")
	out, isErr = callTool(t, other, "claim_task", map[string]any{"task_id": taskID})
	if !isErr {
		t.Fatal("権限外プロジェクトのタスクを確保できてしまいました")
	}
	if errObj, ok := out["error"].(map[string]any); !ok || errObj["code"] != "PROJECT_NOT_ALLOWED" {
		t.Fatalf("エラーコードが PROJECT_NOT_ALLOWED ではありません: %v", out)
	}
}

func TestErrorResponseShape(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	out, isErr := callTool(t, ado, "get_task", map[string]any{"task_id": "TASK-999999"})
	if !isErr {
		t.Fatal("存在しないタスクが取得できました")
	}
	errObj, ok := out["error"].(map[string]any)
	if !ok {
		t.Fatalf("エラー構造が不正です: %v", out)
	}
	for _, k := range []string{"code", "message", "retryable"} {
		if _, ok := errObj[k]; !ok {
			t.Fatalf("エラーに %s がありません: %v", k, errObj)
		}
	}
	if errObj["code"] != "NOT_FOUND" {
		t.Fatalf("コードが NOT_FOUND ではありません: %v", errObj["code"])
	}
}

func TestAgentIDCannotBeSpoofed(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	// agent_id はスキーマに存在しないため、SDK のスキーマ検証で拒否される(なりすまし不可)。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := ado.CallTool(ctx, &mcp.CallToolParams{Name: "submit_task", Arguments: map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction",
		"title": "なりすましテスト", "description": "x",
		"agent_id": "admin", "requester": "someone-else",
	}})
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if !res.IsError {
		t.Fatal("スキーマ外の agent_id が受理されました")
	}
	out, isErr := callTool(t, ado, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction",
		"title": "なりすましテスト", "description": "x",
	})
	if isErr {
		t.Fatalf("submit_task が失敗: %v", out)
	}
	detail, _ := callTool(t, ado, "get_task", map[string]any{"task_id": out["task_id"]})
	tk, _ := detail["task"].(map[string]any)
	if tk["requester"] != "ado-agent" {
		t.Fatalf("requester がなりすまされています: %v", tk["requester"])
	}
}

func TestArtifactPathTraversalRejected(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	out, isErr := callTool(t, ado, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "code-analysis", "title": "x", "description": "y",
	})
	taskID := out["task_id"].(string)
	if isErr {
		t.Fatal("submit_task が失敗")
	}
	// register_artifact でのパス脱出
	_, isErr = callTool(t, ado, "register_artifact", map[string]any{
		"task_id": taskID, "relative_path": "../../../etc/passwd",
	})
	if !isErr {
		t.Fatal("パストラバーサルが拒否されていません")
	}
	// upload_artifact のファイル名脱出
	_, isErr = callTool(t, ado, "upload_artifact", map[string]any{
		"task_id": taskID, "filename": "../evil.sh", "content_base64": "eA==",
	})
	if !isErr {
		t.Fatal("ファイル名トラバーサルが拒否されていません")
	}
}

func TestPagination(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	for i := 0; i < 5; i++ {
		if _, isErr := callTool(t, ado, "submit_task", map[string]any{
			"project": "sample-product", "task_type": "documentation",
			"title": "ページングテスト", "description": "x",
		}); isErr {
			t.Fatal("submit_task が失敗")
		}
	}
	page1, _ := callTool(t, ado, "list_tasks", map[string]any{"limit": 2})
	items1, _ := page1["items"].([]any)
	if len(items1) != 2 {
		t.Fatalf("1ページ目が2件ではありません: %d", len(items1))
	}
	if page1["total"].(float64) != 5 {
		t.Fatalf("total が不正です: %v", page1["total"])
	}
	next, ok := page1["next_offset"].(float64)
	if !ok {
		t.Fatalf("next_offset がありません: %v", page1)
	}
	page2, _ := callTool(t, ado, "list_tasks", map[string]any{"limit": 2, "offset": int(next)})
	items2, _ := page2["items"].([]any)
	if len(items2) != 2 {
		t.Fatalf("2ページ目が2件ではありません: %d", len(items2))
	}
	if items1[0].(map[string]any)["task_id"] == items2[0].(map[string]any)["task_id"] {
		t.Fatal("ページが重複しています")
	}
}
