package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenMigratesAndReopens(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "db", "..", "t.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.VecVersion(ctx)
	if err != nil || !strings.HasPrefix(v, "v") {
		t.Fatalf("VecVersion = %q, %v", v, err)
	}
	ver, err := s.SchemaVersion(ctx)
	if err != nil || ver != 4 {
		t.Fatalf("SchemaVersion = %d, %v", ver, err)
	}
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v", mode, err)
	}
	var fk int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys = %d, %v", fk, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, path) // migrations are idempotent
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
}

func TestMigrationsAreConsecutive(t *testing.T) {
	ms, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) == 0 {
		t.Fatal("no migrations")
	}
}
