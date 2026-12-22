// Package migrations embeds the work_item schema migrations. Their versions
// live in public.work_item_schema_migrations.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
