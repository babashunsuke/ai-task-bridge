package database_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/babashunsuke/ai-task-bridge/internal/database"
)

func TestMigrateAndBackupRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bridge.db")
	db, err := database.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ver, err := db.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ver < 1 {
		t.Fatalf("migrations were not applied: %d", ver)
	}
	// insert one row
	if _, err := db.SQL().ExecContext(ctx, `INSERT INTO audit_logs
		(at, actor, actor_role, action, result) VALUES ('2024-01-01T00:00:00Z','t','admin','x','ok')`); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(dir, "backup", "bridge-backup.db")
	if err := db.Backup(ctx, backupPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(backupPath); err != nil {
		t.Fatalf("backup was not created: %v", err)
	}
	db.Close()

	// restore: open the backup as a new database
	restored, err := database.Open(ctx, backupPath)
	if err != nil {
		t.Fatalf("cannot open the restored database: %v", err)
	}
	defer restored.Close()
	var count int
	if err := restored.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("restored data does not match: %d", count)
	}
}

func TestStateRestoredAfterReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bridge.db")
	db, err := database.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := "2024-01-01T00:00:00Z"
	if _, err := db.SQL().ExecContext(ctx, `INSERT INTO tasks (schema_version, task_id, project,
		task_type, title, description, priority, status, requester, source_json, related_items_json,
		repository, git_ref, git_commit, requested_actions_json, constraints_json,
		acceptance_criteria_json, attempt, progress, progress_note, block_reason, fail_reason,
		gitea_owner, gitea_repo, created_at, updated_at)
		VALUES (1,'TASK-000001','sample-product','bug-reproduction','t','d','normal','running','ado-agent',
		'{}','[]','','','','[]','{}','[]',1,50,'','','','','',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db2, err := database.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var status string
	var progress int
	if err := db2.SQL().QueryRowContext(ctx,
		`SELECT status, progress FROM tasks WHERE task_id='TASK-000001'`).Scan(&status, &progress); err != nil {
		t.Fatal(err)
	}
	if status != "running" || progress != 50 {
		t.Fatalf("state was not restored after restart: %s %d", status, progress)
	}
}
