// Package migrations embeds the SQLite migration SQL files.
// The SQL files live in migrations/ at the repository root,
// so this small package exists only to embed them.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
