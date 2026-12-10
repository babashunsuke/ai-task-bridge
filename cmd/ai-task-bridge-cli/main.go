// Command ai-task-bridge-cli is the AI Task Bridge administration CLI.
// It validates configuration, manages the database, and inspects Gitea sync without MCP.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/babashunsuke/ai-task-bridge/internal/app"
	"github.com/babashunsuke/ai-task-bridge/internal/auth"
	"github.com/babashunsuke/ai-task-bridge/internal/config"
	"github.com/babashunsuke/ai-task-bridge/internal/database"
	"github.com/babashunsuke/ai-task-bridge/internal/gitea"
	"github.com/babashunsuke/ai-task-bridge/internal/model"
	"github.com/babashunsuke/ai-task-bridge/internal/task"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const usage = `ai-task-bridge-cli - AI Task Bridge administration tool

Usage:
  ai-task-bridge-cli [--config PATH] <command> [arguments]

Commands:
  config validate                     Validate the configuration file
  db migrate                          Apply database migrations
  status                              Show server state and DB statistics
  task list [--status S] [--limit N]  List tasks
  task show <task_id>                 Show task details
  task create --project P --type T --title TITLE [--description D] [--priority P]
                                      Create a task (admin equivalent)
  task cancel <task_id> [--reason R]  Cancel a task
  task retry <task_id> [--reason R]   Return a task to the queue
  task complete <task_id>             Complete a task
  artifact list <task_id>             List artifacts of a task
  gitea ping                          Check connectivity to Gitea
  gitea status                        Show Gitea sync status
  gitea resync [--task TASK_ID]       Re-queue failed Gitea syncs
  gitea-token set [--credential NAME] Encrypt and install the Gitea token
  gitea-token check                  Verify the stored token decrypts and authenticates
  gitea-token remove                 Delete the stored token
  agent add --id ID --name N --role R [--projects a,b] [--types t1,t2] [--token T]
                                      Register an agent (token is generated if omitted)
  agent list                          List agents
  agent disable <agent_id>            Disable an agent
  backup [--out PATH]                 Back up the database
  cleanup [--dry-run|--apply]         Delete artifacts past the retention period
                                      --dry-run  only show targets (default)
                                      --apply    actually delete

Environment:
  AI_TASK_BRIDGE_CONFIG   Default path for --config (default: /etc/ai-task-bridge/config.yaml)
`

func run(args []string) error {
	// Extract the global --config option first.
	fs := flag.NewFlagSet("ai-task-bridge-cli", flag.ContinueOnError)
	cfgPath := fs.String("config", envOr("AI_TASK_BRIDGE_CONFIG", "/etc/ai-task-bridge/config.yaml"), "path to the configuration file")
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(usage)
		return nil
	}
	// If the first argument is an option, parse only --config.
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
	// Also accept --config among the command arguments.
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
	case "gitea-token":
		return cmdGiteaTokenCmd(*cfgPath, args[1:])
	case "agent":
		return cmdAgent(*cfgPath, args[1:])
	case "backup":
		return cmdBackup(*cfgPath, args[1:])
	case "cleanup":
		return cmdCleanup(*cfgPath, args[1:])
	default:
		return fmt.Errorf("unknown command: %s\n\n%s", cmd, usage)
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
		return fmt.Errorf("usage: config validate [--config PATH]")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	fmt.Printf("Configuration is valid: %s\n", path)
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
		return fmt.Errorf("usage: db migrate")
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
	fmt.Printf("Migrations applied: schema_version=%d\n", ver)
	return nil
}

func cmdStatus(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.BuildWithOptions(context.Background(), cfg, logger, app.Options{SkipGitea: true})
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
		return fmt.Errorf("usage: task list|show|create|cancel|retry|complete")
	}
	sub := args[0]
	fs := flag.NewFlagSet("task "+sub, flag.ContinueOnError)
	status := fs.String("status", "", "filter by status")
	limit := fs.Int("limit", 20, "maximum number of tasks")
	project := fs.String("project", "", "project key")
	typ := fs.String("type", "", "task type")
	title := fs.String("title", "", "task title")
	desc := fs.String("description", "", "task description")
	prio := fs.String("priority", "normal", "priority: low/normal/high/urgent")
	reason := fs.String("reason", "", "reason")
	// Also parse positional arguments after the subcommand
	// flag.Parse stops at the first non-flag, so reorder flags to the front first.
	if err := fs.Parse(reorderFlags(args[1:])); err != nil {
		return err
	}
	positional := fs.Args()

	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.BuildWithOptions(context.Background(), cfg, logger, app.Options{SkipGitea: true})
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
		fmt.Printf("total %d, showing %d\n", total, len(tasks))
		for _, t := range tasks {
			fmt.Printf("%-12s %-20s %-18s %-8s %s\n", t.TaskID, t.Status, t.TaskType,
				string(t.Priority), truncate(t.Title, 50))
		}
		return nil
	case "show":
		if len(positional) < 1 {
			return fmt.Errorf("task_id is required")
		}
		d, err := a.Store.GetTaskDetail(ctx, positional[0])
		if err != nil {
			return err
		}
		printJSON(d)
		return nil
	case "create":
		if *project == "" || *typ == "" || *title == "" {
			return fmt.Errorf("--project, --type and --title are required")
		}
		t, created, err := a.Store.CreateTask(ctx, task.CreateTaskParams{
			Project: *project, TaskType: *typ, Title: *title, Description: *desc,
			Priority: model.Priority(*prio), Requester: actor,
		})
		if err != nil {
			return err
		}
		fmt.Printf("created: %s (new=%v, status=%s)\n", t.TaskID, created, t.Status)
		return nil
	case "cancel":
		if len(positional) < 1 {
			return fmt.Errorf("task_id is required")
		}
		t, err := a.Store.CancelTask(ctx, positional[0], actor, *reason)
		if err != nil {
			return err
		}
		fmt.Printf("cancelled: %s (status=%s)\n", t.TaskID, t.Status)
		return nil
	case "retry":
		if len(positional) < 1 {
			return fmt.Errorf("task_id is required")
		}
		t, err := a.Store.RetryTask(ctx, positional[0], actor, *reason)
		if err != nil {
			return err
		}
		fmt.Printf("queued for retry: %s (status=%s)\n", t.TaskID, t.Status)
		return nil
	case "complete":
		if len(positional) < 1 {
			return fmt.Errorf("task_id is required")
		}
		t, err := a.Store.CompleteTask(ctx, positional[0], *reason, actor)
		if err != nil {
			return err
		}
		fmt.Printf("completed: %s (status=%s)\n", t.TaskID, t.Status)
		return nil
	default:
		return fmt.Errorf("unknown subcommand: task %s", sub)
	}
}

// reorderFlags separates "-flag value" pairs from positional arguments.
// Values are consumed for flags that need one; boolean flags are left alone.
func reorderFlags(args []string) []string {
	boolFlags := map[string]bool{
		"-h": true, "--help": true, "-retry": true, "--retry": true,
	}
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			// "--flag=value" already carries its value
			if strings.Contains(a, "=") {
				continue
			}
			if boolFlags[a] {
				continue
			}
			// take the next argument as the value if it exists and is not a flag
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
		return fmt.Errorf("usage: artifact list <task_id>")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.BuildWithOptions(context.Background(), cfg, logger, app.Options{SkipGitea: true})
	if err != nil {
		return err
	}
	defer a.Close()
	items, total, err := a.Store.ListArtifacts(context.Background(), args[1], nil, 0, 100, 0)
	if err != nil {
		return err
	}
	fmt.Printf("artifacts: %d\n", total)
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
		return fmt.Errorf("usage: gitea ping|status|resync")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if !cfg.Gitea.Enabled {
		return fmt.Errorf("Gitea integration is disabled (gitea.enabled=false)")
	}
	// Only `ping` talks to Gitea. `status` and `resync` work on the outbox
	// table alone, so they must not require the Gitea token: the CLI runs
	// outside systemd, where $CREDENTIALS_DIRECTORY is never set.
	switch args[0] {
	case "ping", "status", "resync":
	default:
		return fmt.Errorf("unknown subcommand: gitea %s", args[0])
	}
	opts := app.Options{SkipGitea: args[0] != "ping"}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.BuildWithOptions(context.Background(), cfg, logger, opts)
	if err != nil {
		return err
	}
	defer a.Close()
	ctx := context.Background()
	switch args[0] {
	case "ping":
		if err := a.GiteaClient.Ping(ctx); err != nil {
			return fmt.Errorf("cannot connect to Gitea: %w", err)
		}
		fmt.Printf("Gitea connection OK: %s\n", cfg.Gitea.URL)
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
		taskID := fs.String("task", "", "task ID (default: all failed items)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		n, err := a.Syncer.ResyncTask(ctx, *taskID)
		if err != nil {
			return err
		}
		fmt.Printf("re-queued %d item(s) for sync (processed on the next run)\n", n)
		return nil
	}
	return nil
}

func cmdAgent(path string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: agent add|list|disable")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger := app.NewLogger("error", "text", os.Stdout)
	a, err := app.BuildWithOptions(context.Background(), cfg, logger, app.Options{SkipGitea: true})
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
			return fmt.Errorf("agent_id is required")
		}
		if err := a.Auth.DisableAgent(ctx, args[1]); err != nil {
			return err
		}
		fmt.Printf("disabled: %s\n", args[1])
		return nil
	case "add":
		fs := flag.NewFlagSet("agent add", flag.ContinueOnError)
		id := fs.String("id", "", "agent_id")
		name := fs.String("name", "", "display name")
		role := fs.String("role", "worker", "requester/worker/observer/admin")
		projects := fs.String("projects", "", "supported projects, comma separated")
		types := fs.String("types", "", "supported task types, comma separated")
		token := fs.String("token", "", "token (generated if omitted)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *id == "" {
			return fmt.Errorf("--id is required")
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
		fmt.Printf("registered: %s (role=%s)\n", *id, *role)
		if generated {
			fmt.Printf("token (shown only once; store it securely):\n  %s\n", tok)
			fmt.Println("With systemd, keep it as a LoadCredentialEncrypted credential.")
		}
		return nil
	default:
		return fmt.Errorf("unknown subcommand: agent %s", args[0])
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
	out := fs.String("out", "", "output file")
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
	fmt.Printf("backup created: %s (%d bytes)\n", dest, info.Size())
	fmt.Printf("To restore: stop the service, replace %s with %s, then start the service\n",
		dest, cfg.Database.Path)
	return nil
}

// cmdCleanup performs retention-based cleanup.
//
// Only completed, acknowledged tasks with no unreviewed results, past the cutoff, are targeted.
func cmdCleanup(path string, args []string) error {
	fs := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "only show targets (do not delete)")
	apply := fs.Bool("apply", false, "actually delete")
	days := fs.Int("days", -1, "clean up completed tasks older than this many days (default: config value)")
	auditDays := fs.Int("audit-days", -1, "audit log retention in days (default: config value)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *apply && *dryRun {
		return fmt.Errorf("--dry-run and --apply cannot be used together")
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
	a, err := app.BuildWithOptions(context.Background(), cfg, logger, app.Options{SkipGitea: true})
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
		fmt.Printf("=== Cleanup targets (--dry-run; nothing was deleted) ===\n")
		fmt.Printf("Criteria: completed + acknowledged to the source system + no unreviewed results + older than %d days\n", *days)
		fmt.Printf("Cutoff: %s\n\n", plan.Cutoff)
		fmt.Printf("Tasks to clean:            %d\n", plan.TaskCount)
		fmt.Printf("Artifacts to delete:       %d (%.1f MiB)\n", plan.ArtifactCount, float64(plan.ArtifactBytes)/(1<<20))
		if *auditDays > 0 {
			fmt.Printf("Audit logs to delete:      %d (older than %s)\n", plan.AuditLogs, plan.AuditCutoff)
		}
		if plan.SkippedPending > 0 {
			fmt.Printf("Skipped (unreviewed results): %d\n", plan.SkippedPending)
		}
		if plan.TaskCount > 0 {
			fmt.Printf("\nFirst targets:\n")
			for i, t := range plan.Tasks {
				if i >= 10 {
					fmt.Printf("  ... and %d more\n", plan.TaskCount-10)
					break
				}
				fmt.Printf("  %-12s %-20s artifacts=%d updated=%s\n",
					t.TaskID, t.Project, t.ArtifactCount, t.UpdatedAt)
			}
		}
		fmt.Printf("\nTo apply: ai-task-bridge-cli cleanup --apply\n")
		fmt.Printf("(Tasks, results and comments are kept; only artifact files and metadata are deleted.)\n")
		return nil
	}

	plan, res, err := a.Store.ApplyCleanup(ctx, params)
	if err != nil {
		return err
	}
	fmt.Printf("Cleanup applied\n")
	fmt.Printf("  tasks:            %d\n", plan.TaskCount)
	fmt.Printf("  deleted artifacts: %d\n", res.DeletedArtifacts)
	fmt.Printf("  freed space:       %.1f MiB\n", float64(res.FreedBytes)/(1<<20))
	fmt.Printf("  deleted audit logs: %d\n", res.DeletedAuditLogs)
	if res.FailedArtifacts > 0 {
		fmt.Printf("  failed:            %d (please check manually)\n", res.FailedArtifacts)
	}
	return nil
}

// cmdGiteaTokenCmd loads the configuration and manages the Gitea credential.
// It works even when gitea.enabled=false so a token can be stored first.
func cmdGiteaTokenCmd(configPath string, args []string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	return cmdGiteaToken(cfg, args)
}

// cmdGiteaToken manages the Gitea token stored as a systemd credential.
//
// The token is never written to the configuration file. It is encrypted with
// `systemd-creds encrypt` and installed under /etc/credstore.encrypted/, which
// the unit references through LoadCredentialEncrypted.
func cmdGiteaToken(cfg *config.Config, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: gitea-token set|check|remove")
	}
	name := cfg.Gitea.TokenCredential
	if name == "" {
		name = "gitea_token"
	}
	dir := credentialDir()

	switch args[0] {
	case "set":
		fs := flag.NewFlagSet("gitea-token set", flag.ContinueOnError)
		cred := fs.String("credential", name, "credential name used by the systemd unit")
		noTPM := fs.Bool("no-tpm2", false, "encrypt with the host key only (no TPM2)")
		tokenFile := fs.String("file", "", "read the token from this file instead of prompting")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := requireRoot(); err != nil {
			return err
		}
		tok, err := readToken(*tokenFile)
		if err != nil {
			return err
		}
		if strings.TrimSpace(tok) == "" {
			return fmt.Errorf("the token is empty")
		}
		withKey := "host+tpm2"
		if *noTPM {
			withKey = "host"
		}
		if err := ensureSystemdCreds(); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		dest := filepath.Join(dir, *cred)
		cmd := exec.Command("systemd-creds", "encrypt",
			"--name="+*cred, "--with-key="+withKey, "/dev/stdin", dest)
		cmd.Stdin = strings.NewReader(tok)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("systemd-creds encrypt failed: %w", err)
		}
		if err := os.Chmod(dest, 0o600); err != nil {
			return err
		}
		fmt.Printf("Stored the Gitea token as an encrypted credential.\n")
		fmt.Printf("  file:       %s\n", dest)
		fmt.Printf("  encryption: %s\n", withKey)
		fmt.Printf("\nNext steps:\n")
		fmt.Printf("  1. Set the same name in the config if it differs:\n")
		fmt.Printf("       gitea.token_credential: %q\n", *cred)
		fmt.Printf("  2. Make sure the unit picks it up (optional by design):\n")
		fmt.Printf("       ImportCredential=%s\n", *cred)
		fmt.Printf("     Do NOT use LoadCredentialEncrypted=-%s:%s:\n", *cred, dest)
		fmt.Printf("     systemd treats the leading '-' as part of the name and refuses to start.\n")
		fmt.Printf("  3. Restart and verify:\n")
		fmt.Printf("       sudo systemctl restart ai-task-bridge\n")
		fmt.Printf("       sudo ai-task-bridge-cli gitea-token check\n")
		return nil

	case "check":
		if err := requireRoot(); err != nil {
			return err
		}
		dest := filepath.Join(dir, name)
		if _, err := os.Stat(dest); err != nil {
			return fmt.Errorf("credential not found: %s (run 'gitea-token set')", dest)
		}
		// Decrypt via systemd-creds (works both with TPM2 and host keys).
		dec := exec.Command("systemd-creds", "decrypt", "--name="+name, dest, "-")
		dec.Stderr = os.Stderr
		out, err := dec.Output()
		if err != nil {
			return fmt.Errorf("cannot decrypt %s: %w", dest, err)
		}
		tok := strings.TrimSpace(string(out))
		if tok == "" {
			return fmt.Errorf("the decrypted token is empty")
		}
		fmt.Printf("OK: decrypted %s (length %d)\n", dest, len(tok))
		// Decrypting here does not prove that systemd can hand the credential to
		// the service: a malformed unit directive fails only at unit start-up.
		checkUnitCredentials(name)
		if cfg.Gitea.URL == "" {
			fmt.Printf("gitea.url is not configured; skipping the connectivity test.\n")
			return nil
		}
		// Use the decrypted token directly (not via systemd) for the API check.
		client := gitea.NewClient(cfg.Gitea.URL, tok, 15*time.Second)
		if err := client.Ping(context.Background()); err != nil {
			return fmt.Errorf("decryption succeeded but Gitea rejected the token: %w", err)
		}
		fmt.Printf("OK: authenticated to %s\n", cfg.Gitea.URL)
		return nil

	case "remove":
		if err := requireRoot(); err != nil {
			return err
		}
		dest := filepath.Join(dir, name)
		if err := os.Remove(dest); err != nil {
			if os.IsNotExist(err) {
				fmt.Printf("nothing to remove (%s does not exist)\n", dest)
				return nil
			}
			return err
		}
		fmt.Printf("Removed %s\n", dest)
		return nil
	}
	return fmt.Errorf("usage: gitea-token set|check|remove")
}

// credentialDir returns the directory holding encrypted credentials.
func credentialDir() string {
	if d := os.Getenv("CREDSTORE_DIR"); d != "" {
		return d
	}
	return "/etc/credstore.encrypted"
}

// unitFile is the systemd unit that consumes the credential.
const unitFile = "/usr/lib/systemd/system/ai-task-bridge.service"

// checkUnitCredentials warns about unit directives that cannot work at runtime.
//
// systemd parses "LoadCredentialEncrypted=-NAME:PATH" with "-NAME" as the
// credential ID (unlike WorkingDirectory=, which honours a leading "-"), so
// the embedded name NAME never matches and the unit fails with
// status=243/CREDENTIALS. A missing plaintext file is not fatal for
// LoadCredential=, so the leading "-" is never needed.
func checkUnitCredentials(name string) {
	if _, err := os.Stat(unitFile); err != nil {
		return // unit not installed from this tree; nothing to check
	}
	if unitCredentialWarning(unitFile, name) {
		fmt.Printf("WARNING: %s contains\n", unitFile)
		fmt.Printf("           LoadCredentialEncrypted=-%s:...\n", name)
		fmt.Printf("         systemd treats the leading '-' as part of the credential name and\n")
		fmt.Printf("         refuses to start (status=243/CREDENTIALS). Use 'ImportCredential=%s'\n", name)
		fmt.Printf("         or 'LoadCredentialEncrypted=%s:<path>' instead.\n", name)
		return
	}
	fmt.Printf("OK: %s references the credential correctly\n", unitFile)
}

// requireRoot makes sure we can write to the credstore.
func requireRoot() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("this command must run as root (use sudo)")
	}
	return nil
}

// ensureSystemdCreds verifies that systemd-creds is available.
func ensureSystemdCreds() error {
	if _, err := exec.LookPath("systemd-creds"); err != nil {
		return fmt.Errorf("systemd-creds not found; install systemd (v250+) or use --no-tpm2 on a supported host")
	}
	return nil
}

// isTerminal reports whether f is a terminal.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// readPassword reads a line from fd with echo disabled, restoring the terminal afterwards.
func readPassword(fd int) (string, error) {
	var oldState syscall.Termios
	if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd),
		ioctlGetTermios, uintptr(unsafe.Pointer(&oldState)), 0, 0, 0); errno != 0 {
		return "", errno
	}
	newState := oldState
	newState.Lflag &^= syscall.ECHO
	newState.Lflag |= syscall.ICANON | syscall.ISIG
	newState.Iflag |= syscall.ICRNL
	if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd),
		ioctlSetTermios, uintptr(unsafe.Pointer(&newState)), 0, 0, 0); errno != 0 {
		return "", errno
	}
	defer syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd),
		ioctlSetTermios, uintptr(unsafe.Pointer(&oldState)), 0, 0, 0)

	var buf [1]byte
	var out []byte
	for {
		n, err := syscall.Read(fd, buf[:])
		if n <= 0 || err != nil {
			return string(out), err
		}
		if buf[0] == '\n' || buf[0] == '\r' {
			return string(out), nil
		}
		out = append(out, buf[0])
	}
}

// readToken reads the token from a file, or prompts for it without echo.
func readToken(file string) (string, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	if !isTerminal(os.Stdin) {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	fmt.Fprint(os.Stderr, "Gitea token (input is hidden): ")
	tok, err := readPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(tok), nil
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

// ioctlGetTermios and ioctlSetTermios are the Linux ioctl numbers for termios.
const (
	ioctlGetTermios = 0x5401 // TCGETS
	ioctlSetTermios = 0x5402 // TCSETS
)

// unitCredentialWarning reports whether path contains a
// LoadCredentialEncrypted= directive whose leading "-" would be parsed by
// systemd as part of the credential name.
func unitCredentialWarning(path, name string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(b), "LoadCredentialEncrypted=-"+name+":")
}
