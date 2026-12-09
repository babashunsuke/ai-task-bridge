package task

import "database/sql"

// StorageRootForTest はテストから保存領域のパスを取得します。
func (s *Store) StorageRootForTest() string { return s.opt.StorageRoot }

// DBForCleanupTest はテストから直接 SQL を実行します。
func (s *Store) DBForCleanupTest() *sql.DB { return s.db }
