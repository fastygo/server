package sqlite_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestUpgradeIndexesExistingEmptyStrings(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SaveDataset(ctx, domain.Dataset{ID: "up", Name: "up", EntityFingerprint: "3:abcdef1234567890"}))
	spec := domain.IndexSpec{Name: "code", Collection: "items", Fields: []string{"code"}, Unique: true}
	must(st.EnsureIndex(ctx, "up", spec))
	rec := func(id string, code any) domain.Record {
		return domain.Record{ID: id, DatasetID: "up", Collection: "items", Data: map[string]any{"code": code}}
	}
	_, err = st.CreateRecord(ctx, rec("a", ""))
	must(err)
	_, err = st.CreateRecord(ctx, rec("n", nil))
	must(err)

	reset := func() {
		t.Helper()
		_, err := st.DB().Exec("DELETE FROM fastygo_index_entries")
		must(err)
		_, err = st.DB().Exec("DELETE FROM fastygo_data_migrations")
		must(err)
	}
	reset()
	must(st.Migrate(ctx))
	if _, err := st.CreateRecord(ctx, rec("b", "")); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("existing empty string was not backfilled: %v", err)
	}
	_, err = st.CreateRecord(ctx, rec("n2", nil))
	must(err)

	// Simulate a legacy database that already contains duplicate empty strings.
	_, err = st.CreateRecord(ctx, rec("c", "other"))
	must(err)
	_, err = st.DB().Exec("UPDATE fastygo_records SET data_json = ? WHERE dataset_id = ? AND collection = ? AND id = ?",
		`{"code":""}`, "up", "items", "c")
	must(err)
	reset()
	err = st.Migrate(ctx)
	if !errors.Is(err, domain.ErrDuplicate) || !strings.Contains(err.Error(), "backfill index") {
		t.Fatalf("legacy duplicate migration: %v", err)
	}
	var count int
	must(st.DB().QueryRow("SELECT COUNT(*) FROM fastygo_index_entries").Scan(&count))
	if count != 0 {
		t.Fatalf("failed migration left %d index entries", count)
	}
	must(st.DB().QueryRow("SELECT COUNT(*) FROM fastygo_records").Scan(&count))
	if count != 4 {
		t.Fatalf("failed migration changed records: %d", count)
	}
}
