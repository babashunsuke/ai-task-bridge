// Package database は SQLite 接続とマイグレーションを管理します。
package database

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/babashunsuke/ai-task-bridge/migrations"
)

// DB は SQLite への薄いラッパです。
type DB struct {
	sql *sql.DB
}

// Open はデータベースを開き、必要な設定とマイグレーションを行います。
func Open(ctx context.Context, path string) (*DB, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("DB ディレクトリを作成できません: %w", err)
		}
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("SQLite を開けません: %w", err)
	}
	// SQLite は単一ライタなので接続数を絞り、WAL でリーダを並行させる。
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(4)
	sqlDB.SetConnMaxLifetime(time.Hour)
	if err := sqlDB.PingContext(ctx); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("SQLite に接続できません: %w", err)
	}
	db := &DB{sql: sqlDB}
	if err := db.Migrate(ctx); err != nil {
		sqlDB.Close()
		return nil, err
	}
	return db, nil
}

// Close は接続を閉じます。
func (d *DB) Close() error { return d.sql.Close() }

// SQL は生の *sql.DB を返します(リポジトリ層専用)。
func (d *DB) SQL() *sql.DB { return d.sql }

// Migrate は未適用のマイグレーションを順に適用します。
func (d *DB) Migrate(ctx context.Context) error {
	if _, err := d.sql.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("schema_migrations を作成できません: %w", err)
	}
	applied := map[int]bool{}
	rows, err := d.sql.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return err
		}
		applied[v] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	entries, err := migrations.FS.ReadDir(".")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		ver, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("マイグレーション名が不正です: %s", name)
		}
		if applied[ver] {
			continue
		}
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			return err
		}
		if err := applyMigration(ctx, d.sql, ver, string(body)); err != nil {
			return fmt.Errorf("マイグレーション %s を適用できません: %w", name, err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, db *sql.DB, version int, body string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range splitStatements(body) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("statement failed: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`,
		version, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	return tx.Commit()
}

// splitStatements は SQL をセミコロンで分割します(コメントとクォートを考慮)。
func splitStatements(body string) []string {
	var out []string
	var sb strings.Builder
	var inSingle, inLineComment bool
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case inLineComment:
			if c == '\n' {
				inLineComment = false
				sb.WriteByte(c)
			}
		case inSingle:
			sb.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
		case c == '-' && i+1 < len(body) && body[i+1] == '-':
			inLineComment = true
			i++
		case c == '\'':
			inSingle = true
			sb.WriteByte(c)
		case c == ';':
			if s := strings.TrimSpace(sb.String()); s != "" {
				out = append(out, s)
			}
			sb.Reset()
		default:
			sb.WriteByte(c)
		}
	}
	if s := strings.TrimSpace(sb.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// Backup は VACUUM INTO による一貫スナップショットを作成します。
func (d *DB) Backup(ctx context.Context, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o750); err != nil {
		return err
	}
	_ = os.Remove(destPath)
	if _, err := d.sql.ExecContext(ctx, `VACUUM INTO ?`, destPath); err != nil {
		return fmt.Errorf("バックアップに失敗しました: %w", err)
	}
	return nil
}

// SchemaVersion は適用済みの最大バージョンを返します。
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var v sql.NullInt64
	err := d.sql.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	if err != nil {
		return 0, err
	}
	return int(v.Int64), nil
}
