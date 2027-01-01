package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/postgres"
)

// isolatedPostgres creates a private schema so a legacy database can be
// restored without changing tables used by the other live tests.
func isolatedPostgres(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("FASTYGO_TEST_POSTGRES_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		t.Skip("live database is not configured")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("FASTYGO_TEST_POSTGRES_DSN must be a PostgreSQL URL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("fastygo_upgrade_%d", time.Now().UnixNano())
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
		db.Close()
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// TestPostgresTenantUpgrade upgrades a fixture written by d206056, before
// per-tenant IDs, tenant-aware tombstones, and chunked blobs existed.
func TestPostgresTenantUpgrade(t *testing.T) {
	dsn := isolatedPostgres(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	expect := func(err, want error, what string) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", what, err, want)
		}
	}
	db, err := sql.Open("pgx", dsn)
	must(err)
	defer db.Close()
	fixture, err := os.ReadFile("testdata/legacy_d206056.sql")
	must(err)
	_, err = db.Exec(string(fixture))
	must(err)

	var added int
	must(db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema()
		AND ((table_name IN ('fastygo_records', 'fastygo_tombstones') AND column_name IN ('public_id', 'tenant_key'))
		OR (table_name = 'fastygo_tombstones' AND column_name = 'data_json'))`).Scan(&added))
	if added != 0 {
		t.Fatalf("legacy fixture already has %d new columns", added)
	}

	content := func(query string) string {
		t.Helper()
		var out string
		must(db.QueryRow(query).Scan(&out))
		return out
	}
	original := map[string]string{}
	queries := map[string]string{
		"records":    `SELECT coalesce(jsonb_agg(to_jsonb(r) - 'public_id' - 'tenant_key' ORDER BY id), '[]'::jsonb)::text FROM fastygo_records r`,
		"tombstones": `SELECT coalesce(jsonb_agg(to_jsonb(r) - 'public_id' - 'tenant_key' - 'data_json' ORDER BY id), '[]'::jsonb)::text FROM fastygo_tombstones r`,
		"datasets":   `SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY id), '[]'::jsonb)::text FROM fastygo_datasets r`,
		"ancestry":   `SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY id), '[]'::jsonb)::text FROM fastygo_record_ancestry r`,
		"conflicts":  `SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY id), '[]'::jsonb)::text FROM fastygo_sync_conflicts r`,
		"media":      `SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY digest), '[]'::jsonb)::text FROM fastygo_media_blobs r`,
	}
	for name, query := range queries {
		original[name] = content(query)
	}

	// Opening the database runs the migration; reopening it must be harmless.
	for i := 0; i < 2; i++ {
		st, err := postgres.Open(ctx, dsn)
		must(err)
		must(st.Close())
		for name, query := range queries {
			if got := content(query); got != original[name] {
				t.Fatalf("%s changed by upgrade (open %d):\n got %s\nwant %s", name, i+1, got, original[name])
			}
		}
	}
	for _, table := range []string{"fastygo_records", "fastygo_tombstones"} {
		var bad int
		must(db.QueryRow("SELECT count(*) FROM " + table + " WHERE public_id IS DISTINCT FROM id").Scan(&bad))
		if bad != 0 {
			t.Fatalf("%s: %d rows without their legacy public ID", table, bad)
		}
	}

	st, err := postgres.Open(ctx, dsn)
	must(err)
	defer func() {
		if st != nil {
			st.Close()
		}
	}()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	caps := []domain.Capability{domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapSnapshotRead, domain.CapSnapshotWrite, domain.CapPIIRead}
	principals := map[string]domain.Principal{
		"a": domain.WithTenant(domain.NewTokenPrincipal("a", caps...), "a"),
		"b": domain.WithTenant(domain.NewTokenPrincipal("b", caps...), "b"),
	}
	others := map[string]string{"a": "b", "b": "a"}
	tenants := []string{"a", "b"}

	checkRecord := func(p domain.Principal, id, title, tenant string) {
		t.Helper()
		rec, err := svc.GetRecord(ctx, p, "up", "deals", id)
		if err != nil || rec.ID != id || rec.Data["title"] != title || rec.Data["tenant_id"] != tenant {
			t.Fatalf("tenant %s record %s: %+v, %v; want title %q", tenant, id, rec, err, title)
		}
	}
	checkExport := func(p domain.Principal, wantRecords, wantTombs []string, tenant string) {
		t.Helper()
		snap, err := svc.ExportSnapshot(ctx, p, "up", 0)
		must(err)
		var records, tombs []string
		for _, rec := range snap.Collections["deals"] {
			records = append(records, rec.ID)
			if tenant != "" && rec.Data["tenant_id"] != tenant {
				t.Fatalf("tenant %s export exposes foreign record %+v", tenant, rec)
			}
		}
		for _, tb := range snap.Tombstones {
			tombs = append(tombs, tb.ID)
		}
		slices.Sort(records)
		slices.Sort(tombs)
		wantRecords = slices.Clone(wantRecords)
		wantTombs = slices.Clone(wantTombs)
		slices.Sort(wantRecords)
		slices.Sort(wantTombs)
		if !slices.Equal(records, wantRecords) || !slices.Equal(tombs, wantTombs) {
			t.Fatalf("tenant %q export: records %v tombstones %v; want %v and %v", tenant, records, tombs, wantRecords, wantTombs)
		}
	}

	for _, tn := range tenants {
		p, other := principals[tn], others[tn]
		checkRecord(p, "kept-"+tn, tn+" kept-"+tn, tn)
		checkRecord(p, "recreated-"+tn, tn+" recreated", tn)
		rec, err := svc.GetRecord(ctx, p, "up", "deals", "recreated-"+tn)
		must(err)
		if rec.Version != 2 {
			t.Fatalf("recreated legacy record lost version or ancestry: %+v", rec)
		}
		_, err = svc.GetRecord(ctx, p, "up", "deals", "gone-"+tn)
		expect(err, domain.ErrNotFound, "deleted legacy record")
		_, err = svc.GetRecord(ctx, p, "up", "deals", "kept-"+other)
		expect(err, domain.ErrNotFound, "foreign read")
		_, err = svc.PatchRecord(ctx, p, "up", "deals", "kept-"+other, map[string]any{"title": "foreign"}, 1)
		expect(err, domain.ErrNotFound, "foreign update")
		_, err = svc.DeleteRecord(ctx, p, "up", "deals", "kept-"+other)
		expect(err, domain.ErrNotFound, "foreign delete")

		// Legacy tombstones have no body, so their tenant is unknown.
		checkExport(p, []string{"kept-" + tn, "recreated-" + tn}, nil, tn)

		conflicts, err := svc.SyncConflicts(ctx, p, "up")
		must(err)
		if len(conflicts) != 1 || conflicts[0].ID != "kept-"+tn || conflicts[0].Remote.Data["title"] != "remote-"+tn {
			t.Fatalf("tenant %s legacy conflicts: %+v", tn, conflicts)
		}
		expect(svc.ResolveSyncConflict(ctx, p, "up", "deals", "kept-"+other), domain.ErrNotFound, "foreign conflict resolution")
	}
	checkExport(admin, []string{"kept-a", "kept-b", "recreated-a", "recreated-b"}, []string{"gone-a", "gone-b"}, "")
	const legacyDigest = "sha256:042da6c21d4e2b31278258ab917421399b34749b463f8bcdfd7bf0697dede552"
	rc, err := st.OpenBlob(ctx, legacyDigest)
	must(err)
	media, err := io.ReadAll(rc)
	must(err)
	must(rc.Close())
	if string(media) != "legacy PostgreSQL media" {
		t.Fatalf("legacy blob: %q", media)
	}

	// Incremental sync is tenant-filtered too.
	for _, tn := range tenants {
		snap, err := svc.ExportSnapshot(ctx, principals[tn], "up", 1)
		must(err)
		if len(snap.Tombstones) != 0 {
			t.Fatalf("tenant %s incremental export exposes legacy tombstones: %+v", tn, snap.Tombstones)
		}
		for _, rec := range snap.Collections["deals"] {
			if rec.Data["tenant_id"] != tn {
				t.Fatalf("tenant %s incremental export exposes %+v", tn, rec)
			}
		}
	}

	full, err := svc.ExportSnapshot(ctx, admin, "up", 0)
	must(err)
	now := time.Now().UTC()
	for _, tn := range tenants {
		p, other := principals[tn], others[tn]
		imp := full
		imp.Collections = map[string][]domain.Record{"deals": {{
			ID: "kept-" + other, DatasetID: "up", Collection: "deals", Version: 10,
			Data: map[string]any{"title": "foreign", "tenant_id": tn}, CreatedAt: now, UpdatedAt: now,
		}}}
		imp.Tombstones = nil
		expect(svc.ApplySnapshot(ctx, p, imp), domain.ErrNotFound, "foreign snapshot record")
		imp.Collections = map[string][]domain.Record{}
		for _, id := range []string{"kept-" + other, "gone-" + other} {
			imp.Tombstones = []domain.Tombstone{{Collection: "deals", ID: id, Revision: 99, Version: 99, DeletedAt: now}}
			expect(svc.ApplySnapshot(ctx, p, imp), domain.ErrNotFound, "foreign snapshot tombstone "+id)
		}
	}
	after, err := svc.ExportSnapshot(ctx, admin, "up", 0)
	must(err)
	if !reflect.DeepEqual(full.Collections, after.Collections) || !reflect.DeepEqual(full.Tombstones, after.Tombstones) || full.Revision != after.Revision {
		t.Fatalf("rejected imports changed the dataset:\nbefore %+v\nafter %+v", full, after)
	}

	for _, tn := range tenants {
		if err := svc.ResolveSyncConflict(ctx, principals[tn], "up", "deals", "kept-"+tn); err != nil {
			t.Fatalf("tenant %s resolve own conflict: %v", tn, err)
		}
	}

	// Both tenants can reuse the other tenant's live and deleted legacy IDs.
	for _, tn := range tenants {
		p, other := principals[tn], others[tn]
		for _, id := range []string{"kept-" + other, "gone-" + other} {
			rec, err := svc.CreateRecord(ctx, p, "up", "deals", id, map[string]any{"title": tn + " reused " + id})
			if err != nil {
				t.Fatalf("tenant %s reuse of %s: %v", tn, id, err)
			}
			if rec.ID != id {
				t.Fatalf("reused record returned storage ID: %+v", rec)
			}
			checkRecord(p, id, tn+" reused "+id, tn)
			_, err = svc.CreateRecord(ctx, p, "up", "deals", id, map[string]any{"title": "duplicate"})
			expect(err, domain.ErrDuplicate, "same-tenant duplicate "+id)
		}
		_, err := svc.CreateRecord(ctx, p, "up", "deals", "kept-"+tn, map[string]any{"title": "duplicate"})
		expect(err, domain.ErrDuplicate, "duplicate of own legacy ID")
		checkRecord(p, "kept-"+tn, tn+" kept-"+tn, tn)
	}
	_, err = svc.GetRecord(ctx, admin, "up", "deals", "kept-a")
	expect(err, domain.ErrValidation, "ambiguous unscoped lookup")

	// Deleting a reused ID writes a tombstone visible only to that tenant.
	_, err = svc.DeleteRecord(ctx, principals["b"], "up", "deals", "kept-a")
	must(err)
	checkRecord(principals["a"], "kept-a", "a kept-a", "a")

	want := func() {
		t.Helper()
		// Tenant keys are backfilled by the first tenant-scoped write.
		for _, tn := range tenants {
			var key string
			must(db.QueryRow(`SELECT tenant_key FROM fastygo_records WHERE dataset_id = 'up' AND collection = 'deals' AND id = $1`, "kept-"+tn).Scan(&key))
			if key != tn {
				t.Fatalf("tenant key of kept-%s: %q", tn, key)
			}
		}
		for _, tn := range tenants {
			checkRecord(principals[tn], "kept-"+tn, tn+" kept-"+tn, tn)
			checkRecord(principals[tn], "recreated-"+tn, tn+" recreated", tn)
		}
		checkRecord(principals["a"], "kept-b", "a reused kept-b", "a")
		checkRecord(principals["a"], "gone-b", "a reused gone-b", "a")
		checkRecord(principals["b"], "gone-a", "b reused gone-a", "b")
		_, err := svc.GetRecord(ctx, principals["b"], "up", "deals", "kept-a")
		expect(err, domain.ErrNotFound, "deleted reused ID")
		checkExport(principals["a"], []string{"kept-a", "kept-b", "recreated-a", "gone-b"}, nil, "a")
		checkExport(principals["b"], []string{"kept-b", "recreated-b", "gone-a"}, []string{"kept-a"}, "b")
	}
	want()

	// A second upgrade pass must not overwrite per-tenant mappings.
	must(st.Close())
	st = nil
	st, err = postgres.Open(ctx, dsn)
	must(err)
	svc = service.NewCoreService(st, st, st, st, st)
	want()
}
