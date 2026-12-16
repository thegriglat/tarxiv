package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

// TestMigrateSummaryV2 upgrades a v2 database holding a summary of the old
// prompt (novelty/evidence) and checks that it reads back with zero v2
// fields and is reported as stale.
func TestMigrateSummaryV2(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	ms, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms[:2] {
		if _, err := db.ExecContext(ctx, m.sql); err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
	}
	for _, q := range []string{
		"PRAGMA user_version = 2",
		`INSERT INTO papers (id, title) VALUES ('a', 'Old')`,
		`INSERT INTO summaries (paper_id, one_liner, problem, results_json, novelty, evidence, source, prompt_hash)
			VALUES ('a', 'old one-liner', 'p', '["r"]', 'solid', 'theory', 'pdf', 'v1')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must(t, db.Close())

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.SchemaVersion(ctx); v != len(ms) {
		t.Fatalf("schema v%d", v)
	}
	got, err := s.GetSummary(ctx, "a")
	must(t, err)
	if got.OneLiner != "old one-liner" || got.Level != 0 || got.Topic != "" || got.Kind != "" ||
		len(got.Prerequisites) != 0 || len(got.Results) != 1 {
		t.Errorf("old summary after migration: %+v", got)
	}
	stale, err := s.StaleSummaries(ctx, "v2")
	must(t, err)
	if fmt.Sprint(stale) != "[a]" {
		t.Errorf("stale %v", stale)
	}

	// Re-summarised: v2 fields written, obsolete columns cleared.
	got.Topic, got.Kind, got.Level, got.Prerequisites, got.PromptHash = "Тема", model.KindTheory, 5, []string{"x"}, "v2"
	must(t, s.SaveSummary(ctx, got))
	var nov, ev string
	must(t, s.db.QueryRowContext(ctx, "SELECT novelty, evidence FROM summaries WHERE paper_id = 'a'").Scan(&nov, &ev))
	if nov != "" || ev != "" {
		t.Errorf("obsolete columns kept %q %q", nov, ev)
	}
	if again, _ := s.GetSummary(ctx, "a"); again.Level != 5 || again.Prerequisites[0] != "x" {
		t.Errorf("%+v", again)
	}
}
