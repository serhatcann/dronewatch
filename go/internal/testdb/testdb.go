// Package testdb gives tests a private, migrated PostgreSQL database.
//
// Tests need a real server: the guarantees under test (unique keys, row locks, conditional
// updates) are the database's own. TEST_DATABASE_URL names a PostgreSQL server the tests may
// create databases on, for example postgres://user:pass@host:5432/postgres. `make test-go`
// starts one in a container and sets it; without it, tests that need a database are skipped.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"dronewatch/internal/server/store"
)

// New creates an empty database with every migration applied and returns its connection URL.
// The database is dropped when the test ends.
func New(t testing.TB) string {
	t.Helper()
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set: run `make test-go` to start PostgreSQL for the tests")
	}
	ctx := context.Background()

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	name := "t_" + hex.EncodeToString(suffix) // generated here, so safe to put in the statement

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connect to TEST_DATABASE_URL: %v", err)
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		_ = conn.Close(ctx)
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		// WITH (FORCE) disconnects whatever a failed test left open.
		dropCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = conn.Exec(dropCtx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = conn.Close(dropCtx)
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	u.Path = "/" + name
	if err := store.Migrate(ctx, u.String(), slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	return u.String()
}
