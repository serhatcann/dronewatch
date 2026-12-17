// Package migrations embeds the SQL migrations (PLAN.md §3.5) in the server binary, so
// `server migrate` needs no files next to it.
package migrations

import "embed"

// FS holds every *.sql migration, applied in file-name order by goose.
//
//go:embed *.sql
var FS embed.FS
