// Package migrations embeds the runner schema migrations.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
