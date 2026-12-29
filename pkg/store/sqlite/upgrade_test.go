package sqlite_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestOpenUpgradesExistingDatasetTable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE fastygo_datasets (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, entity_model TEXT NOT NULL DEFAULT '',
		entity_fingerprint TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
		INSERT INTO fastygo_datasets (id, name, created_at, updated_at)
		VALUES ('old', 'Old', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := st.GetDataset(ctx, "old")
	if err != nil || ds.Name != "Old" {
		st.Close()
		t.Fatalf("existing dataset lost: %+v, %v", ds, err)
	}
	ds.Bindings = map[string]domain.MutationBinding{"contact": {Name: "contact", Collection: "leads"}}
	if err := st.SaveDataset(ctx, ds); err != nil {
		st.Close()
		t.Fatal(err)
	}
	st.Close()
	st, err = sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ds, err = st.GetDataset(ctx, "old")
	if err != nil || ds.Bindings["contact"].Collection != "leads" {
		t.Fatalf("binding lost after reopen: %+v, %v", ds.Bindings, err)
	}
}
