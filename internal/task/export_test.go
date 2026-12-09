package task

import "database/sql"

// StorageRootForTest exposes the storage root to tests.
func (s *Store) StorageRootForTest() string { return s.opt.StorageRoot }

// DBForCleanupTest exposes the database handle to tests.
func (s *Store) DBForCleanupTest() *sql.DB { return s.db }
