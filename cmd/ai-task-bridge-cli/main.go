// Command ai-task-bridge-cli は AI Task Bridge の管理用 CLI です。
// MCP を使わずに設定検証・DB 操作・Gitea 同期確認などを行えます。
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/babashunsuke/ai-task-bridge/internal/app"
	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/config"
	"github.com/babashunsuke/ai-task-bridge/internal/database"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const usage = `ai-task-bridge-cli - AI Task Bridge 管理ツール

使い方:
  ai-task-bridge-cli [--config PATH] <コマンド> [引数]

コマンド:
  config validate                     設定ファイルを検証する
  db migrate                          マイグレーションを適用する
  status                              サーバ状態・DB 統計を表示する
  task list [--status S] [--limit N]  タスク一覧
  task show <task_id>                 タスク詳細
  task create --project P --type T --title TITLE [--description D] [--priority P]
                                      タスクを登録する(admin 権限相当)
  task cancel <task_id> [--reason R]  タスクをキャンセル
  task retry <task_id> [--reason R]   タスクを再実行待ちに戻す
  task complete <task_id>             タスクを完了する
  artifact list <task_id>             成果物一覧
  gitea ping                          Gitea 接続確認
  gitea status                        Gitea 同期状態
  gitea resync [--task TASK_ID]       Gitea 再同期(失敗分を pending に戻す)
  agent add --id ID --name N --role R [--projects a,b] [--types t1,t2] [--token T]
                                      エージェントを登録(トークン未指定なら生成)
  agent list                          エージェント一覧
  agent disable <agent_id>            エージェントを無効化
  backup [--out PATH]                 データベースをバックアップ
  cleanup [--dry-run|--apply]         保持期間に基づく成果物の削除
                                      --dry-run は対象の表示のみ(既定)
                                      --apply   実際に削除する
`

func run(args []string) error {
	// グローバルオプション(--config)を先に取り出す。
	fs := flag.NewFlagSet("ai-task-bridge-cli", flag.ContinueOnError)
	cfgPath := fs.String("config", envOr("AI_TASK_BRIDGE_CONFIG", "/etc/ai-task-bridge/config.yaml"), "設定ファイル")
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(usage)
		return nil
	}
	// 先頭がオプションなら --config だけ解析する。
	if strings.HasPrefix(args[0], "-") {
		if err := fs.Parse(args); err != nil {
			return err
		}
		args = fs.Args()
		if len(args) == 0 {
			fmt.Print(usage)
			return nil
		}
	}
	// コマンド引数中の --config も許容する。
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			*cfgPath = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	args = rest

	cmd := args[0]
	switch cmd {
	case "config":
		return cmdConfig(*cfgPath, args[1:])
	case "db":
		return cmdDB(*cfgPath, args[1:])
	case "status":
		return cmdStatus(*cfgPath)
	case "task":
		return cmdTask(*cfgPath, args[1:])
	case "artifact":
		return cmdArtifact(*cfgPath, args[1:])
	case "gitea":
		return cmdGitea(*cfgPath, args[1:])
	case "agent":
		return cmdAgent(*cfgPath, args[1:])
	case "backup":
		return cmdBackup(*cfgPath, args[1:])
	case "cleanup":
		return cmdCleanup(*cfgPath, args[1:])
	default:
		return fmt.Errorf("不明なコマンド: %s\n\n%s", cmd, usage)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func cmdConfig(path string, args []string) error {
	if len(args) == 0 || args[0] != "validate" {
		return fmt.Errorf("使い方: config validate [--config PATH]")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	fmt.Printf("設定ファイルは有効です: %s\n", path)
	fmt.Printf("  listen:      %s (MCP: %s)\n", cfg.Server.Listen, cfg.Server.MCPPath)
	fmt.Printf("  database:    %s\n", cfg.Database.Path)
	fmt.Printf("  storage:     %s\n", cfg.Storage.Root)
	fmt.Printf("  gitea:       enabled=%v url=%s\n", cfg.Gitea.Enabled, cfg.Gitea.URL)
	fmt.Printf("  projects:    %s\n", strings.Join(cfg.ProjectKeys(), ", "))
	fmt.Printf("  lease:       %ds (heartbeat %ds)\n", cfg.Lease.DurationSeconds, cfg.Lease.HeartbeatSeconds)
	return nil
}

func openDB(path string) (*database.DB, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	return database.Open(context.Background(), cfg.Database.Path)
}

func cmdDB(path string, args []string) error {
	if len(args) == 0 || args[0] != "migrate" {
		return fmt.Errorf("使い方: db migrate")
	}
	db, err := openDB(path)
	if err != nil {
		return err
	}
	defer db.Close()
	ver, err := db.SchemaVersion(context.Background())
	if err != nil {
		return err
	}
	fmt.Printf("マイグレーション完了: schema_version=%d\n", ver)
	return nil
}

func cmdStatus(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.Build(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer a.Close()
	sum, err := a.StatusSummary(context.Background())
	if err != nil {
		return err
	}
	printJSON(sum)
	return nil
}

func cmdTask(path string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("使い方: task list|show|create|cancel|retry|complete")
	}
	sub := args[0]
	fs := flag.NewFlagSet("task "+sub, flag.ContinueOnError)
	status := fs.String("status", "", "状態で絞り込み")
	limit := fs.Int("limit", 20, "件数")
	project := fs.String("project", "", "プロジェクト")
	typ := fs.String("type", "", "作業種別")
	title := fs.String("title", "", "タイトル")
	desc := fs.String("description", "", "依頼内容")
	prio := fs.String("priority", "normal", "優先度")
	reason := fs.String("reason", "", "理由")
	// サブコマンド名の後の位置引数も解析する
	// flag.Parse は最初の非フラグで停止するため、フラグを先頭へ並べ替えて解析する。
	if err := fs.Parse(reorderFlags(args[1:])); err != nil {
		return err
	}
	positional := fs.Args()

	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.Build(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer a.Close()
	ctx := context.Background()
	const actor = "cli-admin"

	switch sub {
	case "list":
		var statuses []model.Status
		if *status != "" {
			statuses = append(statuses, model.Status(*status))
		}
		tasks, total, err := a.Store.ListTasks(ctx, task.ListFilter{
			Statuses: statuses, Limit: *limit,
			Projects: nonEmpty(*project), TaskTypes: nonEmpty(*typ),
		})
		if err != nil {
			return err
		}
		fmt.Printf("合計 %d 件(表示 %d 件)\n", total, len(tasks))
		for _, t := range tasks {
			fmt.Printf("%-12s %-20s %-18s %-8s %s\n", t.TaskID, t.Status, t.TaskType,
				string(t.Priority), truncate(t.Title, 50))
		}
		return nil
	case "show":
		if len(positional) < 1 {
			return fmt.Errorf("task_id を指定してください")
		}
		d, err := a.Store.GetTaskDetail(ctx, positional[0])
		if err != nil {
			return err
		}
		printJSON(d)
		return nil
	case "create":
		if *project == "" || *typ == "" || *title == "" {
			return fmt.Errorf("--project --type --title は必須です")
		}
		t, created, err := a.Store.CreateTask(ctx, task.CreateTaskParams{
			Project: *project, TaskType: *typ, Title: *title, Description: *desc,
			Priority: model.Priority(*prio), Requester: actor,
		})
		if err != nil {
			return err
		}
		fmt.Printf("作成しました: %s (新規=%v, 状態=%s)\n", t.TaskID, created, t.Status)
		return nil
	case "cancel":
		if len(positional) < 1 {
			return fmt.Errorf("task_id を指定してください")
		}
		t, err := a.Store.CancelTask(ctx, positional[0], actor, *reason)
		if err != nil {
			return err
		}
		fmt.Printf("キャンセルしました: %s (状態=%s)\n", t.TaskID, t.Status)
		return nil
	case "retry":
		if len(positional) < 1 {
			return fmt.Errorf("task_id を指定してください")
		}
		t, err := a.Store.RetryTask(ctx, positional[0], actor, *reason)
		if err != nil {
			return err
		}
		fmt.Printf("再実行待ちにしました: %s (状態=%s)\n", t.TaskID, t.Status)
		return nil
	case "complete":
		if len(positional) < 1 {
			return fmt.Errorf("task_id を指定してください")
		}
		t, err := a.Store.CompleteTask(ctx, positional[0], *reason, actor)
		if err != nil {
			return err
		}
		fmt.Printf("完了しました: %s (状態=%s)\n", t.TaskID, t.Status)
		return nil
	default:
		return fmt.Errorf("不明なサブコマンド: task %s", sub)
	}
}

// reorderFlags は「-flag value」と「位置引数」を分離し、フラグを先に並べます。
// bool フラグ(-retry など)も扱えるよう、値が必要なフラグは次の引数を消費します。
func reorderFlags(args []string) []string {
	boolFlags := map[string]bool{
		"-h": true, "--help": true, "-retry": true, "--retry": true,
	}
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			// "--flag=value" 形式なら値は含まれている
			if strings.Contains(a, "=") {
				continue
			}
			if boolFlags[a] {
				continue
			}
			// 次の引数を値として取り込む(存在し、かつフラグでない場合)
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	return append(flags, positional...)
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func cmdArtifact(path string, args []string) error {
	if len(args) < 2 || args[0] != "list" {
		return fmt.Errorf("使い方: artifact list <task_id>")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.Build(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer a.Close()
	items, total, err := a.Store.ListArtifacts(context.Background(), args[1], nil, 0, 100, 0)
	if err != nil {
		return err
	}
	fmt.Printf("成果物 %d 件\n", total)
	for _, it := range items {
		sum := it.SHA256
		if len(sum) > 12 {
			sum = sum[:12]
		}
		fmt.Printf("%-10s run-%03d %8d  %s  %s\n", it.Category, it.Run, it.SizeBytes, sum, it.RelativePath)
	}
	return nil
}

func cmdGitea(path string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("使い方: gitea ping|status|resync")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if !cfg.Gitea.Enabled {
		return fmt.Errorf("Gitea 連携が無効です(gitea.enabled=false)")
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.Build(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer a.Close()
	ctx := context.Background()
	switch args[0] {
	case "ping":
		if err := a.GiteaClient.Ping(ctx); err != nil {
			return fmt.Errorf("Gitea に接続できません: %w", err)
		}
		fmt.Printf("Gitea 接続 OK: %s\n", cfg.Gitea.URL)
		return nil
	case "status":
		pending, failed, err := a.Syncer.PendingCount(ctx)
		if err != nil {
			return err
		}
		errs, err := a.Syncer.ListErrors(ctx, 20)
		if err != nil {
			return err
		}
		printJSON(map[string]any{"pending": pending, "failed": failed, "recent_errors": errs})
		return nil
	case "resync":
		fs := flag.NewFlagSet("gitea resync", flag.ContinueOnError)
		taskID := fs.String("task", "", "タスクID(省略時は全失敗分)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		n, err := a.Syncer.ResyncTask(ctx, *taskID)
		if err != nil {
			return err
		}
		fmt.Printf("%d 件を再同期対象にしました(次回同期で処理されます)\n", n)
		return nil
	default:
		return fmt.Errorf("不明なサブコマンド: gitea %s", args[0])
	}
}

func cmdAgent(path string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("使い方: agent add|list|disable")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.Build(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer a.Close()
	ctx := context.Background()
	switch args[0] {
	case "list":
		agents, err := a.Auth.ListAgents(ctx)
		if err != nil {
			return err
		}
		for _, ag := range agents {
			fmt.Printf("%-20s %-10s %-30s projects=%v types=%v\n",
				ag.AgentID, ag.Role, ag.AgentName, ag.SupportedProjects, ag.SupportedTaskTypes)
		}
		return nil
	case "disable":
		if len(args) < 2 {
			return fmt.Errorf("agent_id を指定してください")
		}
		if err := a.Auth.DisableAgent(ctx, args[1]); err != nil {
			return err
		}
		fmt.Printf("無効化しました: %s\n", args[1])
		return nil
	case "add":
		fs := flag.NewFlagSet("agent add", flag.ContinueOnError)
		id := fs.String("id", "", "agent_id")
		name := fs.String("name", "", "表示名")
		role := fs.String("role", "worker", "requester/worker/observer/admin")
		projects := fs.String("projects", "", "対象プロジェクト(カンマ区切り)")
		types := fs.String("types", "", "対象作業種別(カンマ区切り)")
		token := fs.String("token", "", "トークン(未指定なら自動生成)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *id == "" {
			return fmt.Errorf("--id は必須です")
		}
		if *name == "" {
			*name = *id
		}
		tok := *token
		generated := false
		if tok == "" {
			tok = generateToken()
			generated = true
		}
		rec := auth.AgentRecord{
			AgentID: *id, AgentName: *name, Role: auth.Role(*role),
			Token: tok, Enabled: true,
			SupportedProjects:  splitCSV(*projects),
			SupportedTaskTypes: splitCSV(*types),
		}
		if err := a.Auth.UpsertAgent(ctx, rec); err != nil {
			return err
		}
		fmt.Printf("登録しました: %s (role=%s)\n", *id, *role)
		if generated {
			fmt.Printf("トークン(この表示は一度限りです。安全な場所に保存してください):\n  %s\n", tok)
			fmt.Println("systemd では LoadCredentialEncrypted で保管してください。")
		}
		return nil
	default:
		return fmt.Errorf("不明なサブコマンド: agent %s", args[0])
	}
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func generateToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func cmdBackup(path string, args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	out := fs.String("out", "", "出力先ファイル")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	db, err := database.Open(context.Background(), cfg.Database.Path)
	if err != nil {
		return err
	}
	defer db.Close()
	dest := *out
	if dest == "" {
		dest = filepath.Join(cfg.Retention.BackupDir,
			"ai-task-bridge-"+time.Now().Format("20060102150405")+".db")
	}
	if err := db.Backup(context.Background(), dest); err != nil {
		return err
	}
	info, err := os.Stat(dest)
	if err != nil {
		return err
	}
	fmt.Printf("バックアップを作成しました: %s (%d bytes)\n", dest, info.Size())
	fmt.Printf("復元手順: サービス停止 → %s を %s に置換 → サービス起動\n",
		dest, cfg.Database.Path)
	return nil
}

// cmdCleanup は保持期間に基づくクリーンアップを行います。
//
// 対象は「完了 + 元システムへ反映済み + 未レビュー結果なし + 期限超過」のタスクのみです。
func cmdCleanup(path string, args []string) error {
	fs := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "対象を表示するだけ(削除しない)")
	apply := fs.Bool("apply", false, "実際に削除する")
	days := fs.Int("days", -1, "この日数より古い完了タスクを対象にする(既定: 設定値)")
	auditDays := fs.Int("audit-days", -1, "監査ログの保持日数(既定: 設定値)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *apply && *dryRun {
		return fmt.Errorf("--dry-run と --apply は同時に指定できません")
	}

	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if *days < 0 {
		*days = cfg.Retention.CompletedTaskDays
	}
	if *auditDays < 0 {
		*auditDays = cfg.Retention.AuditDays
	}

	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.Build(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer a.Close()
	ctx := context.Background()

	params := task.CleanupParams{OlderThanDays: *days, AuditOlderThanDays: *auditDays}
	if !*apply {
		plan, err := a.Store.PlanCleanup(ctx, params)
		if err != nil {
			return err
		}
		fmt.Printf("=== クリーンアップ対象(--dry-run。何も削除していません)===\n")
		fmt.Printf("対象条件: 完了 + 元システム反映済み + 未レビュー結果なし + %d 日超過\n", *days)
		fmt.Printf("基準日時: %s\n\n", plan.Cutoff)
		fmt.Printf("対象タスク:     %d 件\n", plan.TaskCount)
		fmt.Printf("削除する成果物: %d 件 (%.1f MiB)\n", plan.ArtifactCount, float64(plan.ArtifactBytes)/(1<<20))
		if *auditDays > 0 {
			fmt.Printf("削除する監査ログ: %d 件(基準 %s より前)\n", plan.AuditLogs, plan.AuditCutoff)
		}
		if plan.SkippedPending > 0 {
			fmt.Printf("対象外(未レビューの結果あり): %d 件\n", plan.SkippedPending)
		}
		if plan.TaskCount > 0 {
			fmt.Printf("\n先頭の対象タスク:\n")
			for i, t := range plan.Tasks {
				if i >= 10 {
					fmt.Printf("  ... 他 %d 件\n", plan.TaskCount-10)
					break
				}
				fmt.Printf("  %-12s %-20s 成果物 %d 件, 完了 %s\n",
					t.TaskID, t.Project, t.ArtifactCount, t.UpdatedAt)
			}
		}
		fmt.Printf("\n実行する場合: ai-task-bridge-cli cleanup --apply\n")
		fmt.Printf("(タスク・結果・コメントは残ります。削除するのは成果物の実ファイルとメタデータです)\n")
		return nil
	}

	plan, res, err := a.Store.ApplyCleanup(ctx, params)
	if err != nil {
		return err
	}
	fmt.Printf("クリーンアップを実行しました\n")
	fmt.Printf("  対象タスク:       %d 件\n", plan.TaskCount)
	fmt.Printf("  削除した成果物:   %d 件\n", res.DeletedArtifacts)
	fmt.Printf("  解放した容量:     %.1f MiB\n", float64(res.FreedBytes)/(1<<20))
	fmt.Printf("  削除した監査ログ: %d 件\n", res.DeletedAuditLogs)
	if res.FailedArtifacts > 0 {
		fmt.Printf("  失敗:             %d 件(手動で確認してください)\n", res.FailedArtifacts)
	}
	return nil
}

func printJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(string(b))
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
