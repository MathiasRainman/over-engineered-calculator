package deadletter

import (
	"embed"
	"io/fs"
)

//go:generate go tool -modfile=../../tools/go.mod sqlc generate

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Schema is the Postgres schema this service owns.
const Schema = "deadletter"

// Migrations returns the service's goose migrations, applied at startup.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err) // the directory is embedded above
	}
	return sub
}
