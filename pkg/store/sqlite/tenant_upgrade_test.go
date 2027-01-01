package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
)

// TestTenantIDUpgradeFromLegacySchema opens a database written before public
// IDs and tenant keys existed and checks that its records stay readable and
// that another tenant can then reuse one of their IDs.
func TestTenantIDUpgradeFromLegacySchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-ids.db")
	model := `{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[{"name":"deals","fields":[{"name":"title","type":"string"},{"name":"tenant_id","type":"string"}]}]}`
	caps := []domain.Capability{domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapSnapshotRead, domain.CapPIIRead}
	pa := domain.WithTenant(domain.NewTokenPrincipal("a", caps...), "a")
	pb := domain.WithTenant(domain.NewTokenPrincipal("b", caps...), "b")

	st, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewCoreService(st, st, st, st, st)
	if _, err := svc.CreateDataset(ctx, domain.OfflinePrincipal{}, domain.Dataset{ID: "up", Name: "up", EntityModel: json.RawMessage(model)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, pa, "up", "deals", "legacy", map[string]any{"title": "old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteRecord(ctx, pa, "up", "deals", "legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, pa, "up", "deals", "kept", map[string]any{"title": "kept"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Strip the columns and tables added by the tenant ID upgrade.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"DROP INDEX IF EXISTS idx_fastygo_records_public",
		"DROP INDEX IF EXISTS idx_fastygo_tombstones_public",
		"ALTER TABLE fastygo_records DROP COLUMN public_id",
		"ALTER TABLE fastygo_records DROP COLUMN tenant_key",
		"ALTER TABLE fastygo_tombstones DROP COLUMN public_id",
		"ALTER TABLE fastygo_tombstones DROP COLUMN tenant_key",
		"ALTER TABLE fastygo_tombstones DROP COLUMN data_json",
		"DROP TABLE IF EXISTS fastygo_tenant_fields",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	db.Close()

	st, err = sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc = service.NewCoreService(st, st, st, st, st)
	rec, err := svc.GetRecord(ctx, pa, "up", "deals", "kept")
	if err != nil || rec.Data["title"] != "kept" {
		t.Fatalf("legacy record after upgrade: %+v, %v", rec, err)
	}
	if _, err := svc.CreateRecord(ctx, pb, "up", "deals", "kept", map[string]any{"title": "b"}); err != nil {
		t.Fatalf("tenant b reuse of legacy ID: %v", err)
	}
	rec, err = svc.GetRecord(ctx, pa, "up", "deals", "kept")
	if err != nil || rec.Data["title"] != "kept" {
		t.Fatalf("tenant a record changed: %+v, %v", rec, err)
	}
	if _, err := svc.CreateRecord(ctx, pb, "up", "deals", "legacy", map[string]any{"title": "b-legacy"}); err != nil {
		t.Fatalf("tenant b reuse of legacy deleted ID: %v", err)
	}
	snap, err := svc.ExportSnapshot(ctx, pa, "up", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range snap.Collections["deals"] {
		if r.ID != "kept" {
			t.Fatalf("tenant a export has foreign record %+v", r)
		}
	}
}
