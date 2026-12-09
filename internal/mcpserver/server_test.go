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
		t.Fatalf("cannot connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// callTool invokes a tool and returns its JSON text as a map.
func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s failed: %v", name, err)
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
			t.Fatalf("cannot parse the output of %s: %v\n%s", name, err, text)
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
		t.Fatal("connected without authentication")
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
			t.Fatalf("tool %s has no description", tool.Name)
		}
		if tool.InputSchema == nil {
			t.Fatalf("tool %s has no input schema", tool.Name)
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
			t.Fatalf("tool %s is not registered (registered: %v)", w, names)
		}
	}
}

// TestFullScenario runs the end-to-end scenario over MCP.
func TestFullScenario(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	worker := connect(t, e, "token-sample-worker")

	// 1-3. the ADO agent submits a work request
	out, isErr := callTool(t, ado, "submit_task", map[string]any{
		"project":         "sample-product",
		"task_type":       "bug-reproduction",
		"title":           "RTSP recording stops midway",
		"description":     "Reproduce RTSP recording stopping after about 5 minutes",
		"priority":        "high",
		"idempotency_key": "ado-12345-rev7",
		"source": map[string]any{
			"system": "azure-devops", "organization": "example-org",
			"project": "SampleProject", "work_item_id": "12345",
			"work_item_type": "Bug", "revision": "7",
		},
		"related_items": []any{map[string]any{
			"id": "12340", "relation": "parent", "title": "recording stability",
		}},
		"repository":          "example-org/sample-product",
		"git_ref":             "develop",
		"requested_actions":   []any{"reproduction test", "collect logs"},
		"acceptance_criteria": []any{"reproduction outcome is determined"},
		"constraints":         map[string]any{"allow_source_changes": false},
	})
	if isErr {
		t.Fatalf("submit_task failed: %v", out)
	}
	taskID, _ := out["task_id"].(string)
	if taskID == "" {
		t.Fatalf("task_id was not returned: %v", out)
	}
	if out["status"] != "queued" {
		t.Fatalf("initial status is not queued: %v", out["status"])
	}

	// idempotency: resending the same key returns the same task
	out2, _ := callTool(t, ado, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "resend",
		"description": "resend", "idempotency_key": "ado-12345-rev7",
	})
	if out2["task_id"] != taskID {
		t.Fatalf("idempotency is broken: %v", out2["task_id"])
	}

	// 4. the Linux AI picks up the task (claim_next_task)
	claim, isErr := callTool(t, worker, "claim_next_task", map[string]any{})
	if isErr {
		t.Fatalf("claim_next_task failed: %v", claim)
	}
	taskObj, ok := claim["task"].(map[string]any)
	if !ok {
		t.Fatalf("no task could be claimed: %v", claim)
	}
	leaseID, _ := taskObj["lease_id"].(string)
	if leaseID == "" {
		t.Fatal("lease_id was not returned")
	}

	// 5. start working
	start, isErr := callTool(t, worker, "start_task", map[string]any{
		"task_id": taskID, "lease_id": leaseID,
	})
	if isErr {
		t.Fatalf("start_task failed: %v", start)
	}
	if start["status"] != "running" {
		t.Fatalf("status is not running: %v", start["status"])
	}
	storagePath, _ := start["storage_path"].(string)
	if !strings.Contains(storagePath, "sample-product/TASK-") {
		t.Fatalf("unexpected storage path: %s", storagePath)
	}

	// 6. heartbeat
	if _, isErr := callTool(t, worker, "heartbeat", map[string]any{
		"task_id": taskID, "lease_id": leaseID,
	}); isErr {
		t.Fatal("heartbeat failed")
	}

	// 7. request missing information
	req, isErr := callTool(t, worker, "request_information", map[string]any{
		"task_id":              taskID,
		"lease_id":             leaseID,
		"needed_information":   "camera model and firmware version used",
		"reason":               "to match the reproduction environment",
		"related_work_item_id": "12345",
		"questions":            []any{"which camera model?", "which firmware version?"},
	})
	if isErr {
		t.Fatalf("request_information failed: %v", req)
	}

	// 8. the ADO agent answers the open information request
	pending, _ := callTool(t, ado, "list_information_requests", map[string]any{})
	items, _ := pending["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected exactly one open information request: %v", pending)
	}
	commentID := int64(items[0].(map[string]any)["comment_id"].(float64))
	prov, isErr := callTool(t, ado, "provide_information", map[string]any{
		"comment_id": commentID, "body": "AC-1000, firmware v1.2",
	})
	if isErr {
		t.Fatalf("provide_information failed: %v", prov)
	}

	// 9-11. claim again, do the work, register artifacts
	claim2, _ := callTool(t, worker, "claim_task", map[string]any{"task_id": taskID})
	lease2, _ := claim2["lease_id"].(string)
	if _, isErr := callTool(t, worker, "start_task", map[string]any{
		"task_id": taskID, "lease_id": lease2,
	}); isErr {
		t.Fatal("second start_task failed")
	}
	art, isErr := callTool(t, worker, "upload_artifact", map[string]any{
		"task_id":        taskID,
		"filename":       "recorder.log",
		"content_base64": "dGVzdCBsb2c=", // "test log"
		"category":       "logs",
		"content_type":   "text/plain",
	})
	if isErr {
		t.Fatalf("upload_artifact failed: %v", art)
	}
	if art["sha256"] == "" {
		t.Fatal("SHA-256 was not returned")
	}

	// 12. submit the result
	res, isErr := callTool(t, worker, "submit_result", map[string]any{
		"task_id":      taskID,
		"lease_id":     lease2,
		"summary":      "Reproduced recording stopping after 5 minutes",
		"repro_status": "reproduced",
		"environment": map[string]any{
			"os": "Ubuntu 24.04", "software_versions": "sample-product 2.3.0",
			"git_commit": "abc1234",
		},
		"tests_performed": []any{
			map[string]any{"name": "10-minute continuous recording", "executed": true, "result": "failed"},
			map[string]any{"name": "24-hour continuous recording", "executed": false},
		},
		"reproduction": map[string]any{
			"steps":    []any{"connect camera", "start recording", "wait 5 minutes"},
			"expected": "recording continues", "actual": "stops after 5 minutes",
			"reproduction_count": 3, "passed": 1, "failed": 1,
			"cause_candidates": []any{"missing RTSP keepalive"},
		},
		"facts":       []any{map[string]any{"statement": "stops after 5 minutes", "verified": true}},
		"assumptions": []any{map[string]any{"statement": "may be a NIC issue"}},
	})
	if isErr {
		t.Fatalf("submit_result failed: %v", res)
	}
	resultID := int64(res["result_id"].(float64))
	if res["reproduction_status"] != "reproduced" {
		t.Fatalf("reproduction status was not preserved: %v", res)
	}
	md, _ := res["markdown"].(string)
	if !strings.Contains(md, "Reproduction steps") || !strings.Contains(md, "Candidate causes") {
		t.Fatalf("unexpected markdown:\n%s", md)
	}

	// 13-14. the ADO agent fetches and reviews the result
	if _, isErr := callTool(t, ado, "get_result", map[string]any{"task_id": taskID}); isErr {
		t.Fatal("get_result failed")
	}
	rev, isErr := callTool(t, ado, "review_result", map[string]any{
		"result_id": resultID, "decision": "approved", "comment": "reproduction confirmed",
	})
	if isErr {
		t.Fatalf("review_result failed: %v", rev)
	}
	if rev["review_status"] != "approved" {
		t.Fatalf("result was not approved: %v", rev["review_status"])
	}

	// 15-16. acknowledge after publishing to ADO
	ack, isErr := callTool(t, ado, "acknowledge_result", map[string]any{
		"result_id": resultID, "note": "comment added to ADO #12345",
	})
	if isErr {
		t.Fatalf("acknowledge_result failed: %v", ack)
	}
	// 17. complete
	done, isErr := callTool(t, ado, "complete_task", map[string]any{
		"task_id": taskID, "note": "done",
	})
	if isErr {
		t.Fatalf("complete_task failed: %v", done)
	}
	if done["status"] != "completed" {
		t.Fatalf("status is not completed: %v", done["status"])
	}

	// final state check
	final, _ := callTool(t, ado, "get_task", map[string]any{"task_id": taskID})
	tk, _ := final["task"].(map[string]any)
	if tk["status"] != "completed" {
		t.Fatalf("final status is not completed: %v", tk["status"])
	}
}

func TestPermissionDenied(t *testing.T) {
	e := setup(t)
	observer := connect(t, e, "token-observer")
	worker := connect(t, e, "token-sample-worker")

	// an observer cannot submit_task
	out, isErr := callTool(t, observer, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "x", "description": "y",
	})
	if !isErr {
		t.Fatal("an observer was able to submit_task")
	}
	if errObj, ok := out["error"].(map[string]any); !ok || errObj["code"] != "FORBIDDEN" {
		t.Fatalf("error code is not FORBIDDEN: %v", out)
	}

	// a worker cannot submit_task
	if _, isErr := callTool(t, worker, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "x", "description": "y",
	}); !isErr {
		t.Fatal("a worker was able to submit_task")
	}

	// a requester cannot claim
	ado := connect(t, e, "token-ado")
	if out, isErr := callTool(t, ado, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction", "title": "x", "description": "y",
	}); isErr {
		t.Fatalf("submit_task by the requester failed: %v", out)
	}
	tasks, _ := callTool(t, ado, "list_tasks", map[string]any{})
	items, _ := tasks["items"].([]any)
	taskID := items[0].(map[string]any)["task_id"].(string)
	if _, isErr := callTool(t, ado, "claim_task", map[string]any{"task_id": taskID}); !isErr {
		t.Fatal("a requester was able to claim_task")
	}

	// a worker cannot claim tasks from a project it does not support
	other := connect(t, e, "token-other")
	out, isErr = callTool(t, other, "claim_task", map[string]any{"task_id": taskID})
	if !isErr {
		t.Fatal("a task from an unsupported project was claimed")
	}
	if errObj, ok := out["error"].(map[string]any); !ok || errObj["code"] != "PROJECT_NOT_ALLOWED" {
		t.Fatalf("error code is not PROJECT_NOT_ALLOWED: %v", out)
	}
}

func TestErrorResponseShape(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	out, isErr := callTool(t, ado, "get_task", map[string]any{"task_id": "TASK-999999"})
	if !isErr {
		t.Fatal("a non-existent task was returned")
	}
	errObj, ok := out["error"].(map[string]any)
	if !ok {
		t.Fatalf("invalid error structure: %v", out)
	}
	for _, k := range []string{"code", "message", "retryable"} {
		if _, ok := errObj[k]; !ok {
			t.Fatalf("error is missing %s: %v", k, errObj)
		}
	}
	if errObj["code"] != "NOT_FOUND" {
		t.Fatalf("code is not NOT_FOUND: %v", errObj["code"])
	}
}

func TestAgentIDCannotBeSpoofed(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	// agent_id is not part of the schema, so schema validation rejects it (no spoofing).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := ado.CallTool(ctx, &mcp.CallToolParams{Name: "submit_task", Arguments: map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction",
		"title": "spoofing test", "description": "x",
		"agent_id": "admin", "requester": "someone-else",
	}})
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if !res.IsError {
		t.Fatal("an out-of-schema agent_id was accepted")
	}
	out, isErr := callTool(t, ado, "submit_task", map[string]any{
		"project": "sample-product", "task_type": "bug-reproduction",
		"title": "spoofing test", "description": "x",
	})
	if isErr {
		t.Fatalf("submit_task failed: %v", out)
	}
	detail, _ := callTool(t, ado, "get_task", map[string]any{"task_id": out["task_id"]})
	tk, _ := detail["task"].(map[string]any)
	if tk["requester"] != "ado-agent" {
		t.Fatalf("the requester was spoofed: %v", tk["requester"])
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
		t.Fatal("submit_task failed")
	}
	// path traversal through register_artifact
	_, isErr = callTool(t, ado, "register_artifact", map[string]any{
		"task_id": taskID, "relative_path": "../../../etc/passwd",
	})
	if !isErr {
		t.Fatal("path traversal was not rejected")
	}
	// file name traversal through upload_artifact
	_, isErr = callTool(t, ado, "upload_artifact", map[string]any{
		"task_id": taskID, "filename": "../evil.sh", "content_base64": "eA==",
	})
	if !isErr {
		t.Fatal("file name traversal was not rejected")
	}
}

func TestPagination(t *testing.T) {
	e := setup(t)
	ado := connect(t, e, "token-ado")
	for i := 0; i < 5; i++ {
		if _, isErr := callTool(t, ado, "submit_task", map[string]any{
			"project": "sample-product", "task_type": "documentation",
			"title": "pagination test", "description": "x",
		}); isErr {
			t.Fatal("submit_task failed")
		}
	}
	page1, _ := callTool(t, ado, "list_tasks", map[string]any{"limit": 2})
	items1, _ := page1["items"].([]any)
	if len(items1) != 2 {
		t.Fatalf("the first page does not have 2 items: %d", len(items1))
	}
	if page1["total"].(float64) != 5 {
		t.Fatalf("invalid total: %v", page1["total"])
	}
	next, ok := page1["next_offset"].(float64)
	if !ok {
		t.Fatalf("next_offset is missing: %v", page1)
	}
	page2, _ := callTool(t, ado, "list_tasks", map[string]any{"limit": 2, "offset": int(next)})
	items2, _ := page2["items"].([]any)
	if len(items2) != 2 {
		t.Fatalf("the second page does not have 2 items: %d", len(items2))
	}
	if items1[0].(map[string]any)["task_id"] == items2[0].(map[string]any)["task_id"] {
		t.Fatal("pages overlap")
	}
}
