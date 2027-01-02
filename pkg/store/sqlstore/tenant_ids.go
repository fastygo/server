package sqlstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

// Record IDs are unique per tenant. The physical key of fastygo_records stays
// (dataset_id, collection, id), where id is a storage ID: it equals the public
// record ID for the first row that uses that ID, and is a generated value for a
// later row of another tenant with the same public ID. public_id holds the ID
// clients see, tenant_key the tenant that owns the row ("" when the record has
// no tenant). Tombstones, ancestry, index entries, and conflicts reference the
// storage ID.

func (s *Store) hasColumn(ctx context.Context, table, column string) bool {
	rows, err := s.db.QueryContext(ctx, "SELECT "+column+" FROM "+table+" WHERE 1 = 0")
	if err != nil {
		return false
	}
	rows.Close()
	return true
}

func (s *Store) addColumn(ctx context.Context, table, column, typ string) error {
	if s.hasColumn(ctx, table, column) {
		return nil
	}
	stmt := "ALTER TABLE " + table + " ADD COLUMN " + column + " " + typ
	if s.dialect.Name() == "postgres" {
		stmt = "ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS " + column + " " + typ
	}
	if _, err := s.migrationExec(ctx, stmt); err != nil && !s.hasColumn(ctx, table, column) {
		return fmt.Errorf("sqlstore(%s) add %s.%s: %w", s.dialect.Name(), table, column, err)
	}
	return nil
}

// upgradeTenantIDs adds public IDs and tenant keys and the remembered tenant
// field of each collection. Existing rows keep their IDs as public IDs.
func (s *Store) upgradeTenantIDs(ctx context.Context) error {
	for _, table := range []string{"fastygo_records", "fastygo_tombstones"} {
		fresh := !s.hasColumn(ctx, table, "public_id")
		if err := s.addColumn(ctx, table, "public_id", "TEXT NULL"); err != nil {
			return err
		}
		if err := s.addColumn(ctx, table, "tenant_key", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
		if fresh {
			if _, err := s.migrationExec(ctx, "UPDATE "+table+" SET public_id = id WHERE public_id IS NULL"); err != nil {
				return err
			}
		}
	}
	if _, err := s.migrationExec(ctx, "UPDATE fastygo_records SET public_id = id WHERE public_id IS NULL"); err != nil {
		return err
	}
	if _, err := s.migrationExec(ctx, "UPDATE fastygo_tombstones SET public_id = id WHERE public_id IS NULL"); err != nil {
		return err
	}
	if err := s.execAll(ctx, s.extTable("fastygo_tenant_fields", `dataset_id {id} NOT NULL, collection {id} NOT NULL,
		field {id} NOT NULL, PRIMARY KEY (dataset_id, collection)`)); err != nil {
		return err
	}
	return s.execAll(ctx,
		"CREATE INDEX IF NOT EXISTS idx_fastygo_records_public ON fastygo_records (dataset_id, collection, public_id)",
		"CREATE INDEX IF NOT EXISTS idx_fastygo_tombstones_public ON fastygo_tombstones (dataset_id, collection, public_id)")
}

// tenantFieldFor returns the tenant field of a collection and whether it is known.
// A tenant scope teaches the store the field; otherwise the remembered field is used.
func (s *Store) tenantFieldFor(ctx context.Context, datasetID, collection string) (string, bool, error) {
	if scope, ok := domain.TenantScopeFrom(ctx); ok {
		if err := scope.CheckCollection(datasetID, collection); err != nil {
			return "", false, err
		}
		field := scope.FieldFor(datasetID, collection)
		var stored string
		err := s.conn(ctx).QueryRowContext(ctx, s.q(`SELECT field FROM fastygo_tenant_fields WHERE dataset_id = ? AND collection = ?`), datasetID, collection).Scan(&stored)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
		if err != nil || stored != field {
			if readOnly, _ := ctx.Value(readOnlyTxKey{}).(bool); readOnly {
				return field, true, nil
			}
			if err := s.rememberTenantField(ctx, datasetID, collection, field); err != nil {
				return "", false, err
			}
		}
		return field, true, nil
	}
	var stored string
	err := s.conn(ctx).QueryRowContext(ctx, s.q(`SELECT field FROM fastygo_tenant_fields WHERE dataset_id = ? AND collection = ?`), datasetID, collection).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return stored, err == nil, err
}

func (s *Store) rememberTenantField(ctx context.Context, datasetID, collection, field string) error {
	if s.writeGate != nil && !inTx(ctx) {
		return s.withWrite(ctx, func(ctx context.Context) error {
			return s.saveTenantField(ctx, datasetID, collection, field)
		})
	}
	return s.saveTenantField(ctx, datasetID, collection, field)
}

func (s *Store) saveTenantField(ctx context.Context, datasetID, collection, field string) error {
	ex := s.conn(ctx)
	if _, err := ex.ExecContext(ctx, s.q(`DELETE FROM fastygo_tenant_fields WHERE dataset_id = ? AND collection = ?`), datasetID, collection); err != nil {
		return err
	}
	if _, err := ex.ExecContext(ctx, s.q(`INSERT INTO fastygo_tenant_fields (dataset_id, collection, field) VALUES (?, ?, ?)`), datasetID, collection, field); err != nil {
		return err
	}
	return s.backfillTenantKeys(ctx, datasetID, collection, field)
}

func tenantKeyOf(field string, data map[string]any) string {
	if field == "" {
		return ""
	}
	if v, ok := domain.IndexValue(data[field]); ok {
		return v
	}
	return ""
}

// backfillTenantKeys recomputes tenant keys of live records from field.
func (s *Store) backfillTenantKeys(ctx context.Context, datasetID, collection, field string) error {
	ex := s.conn(ctx)
	rows, err := ex.QueryContext(ctx, s.q(`SELECT id, data_json FROM fastygo_records WHERE dataset_id = ? AND collection = ?`), datasetID, collection)
	if err != nil {
		return err
	}
	type kv struct{ id, key string }
	var updates []kv
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		var data map[string]any
		_ = json.Unmarshal([]byte(raw), &data)
		updates = append(updates, kv{id, tenantKeyOf(field, data)})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, u := range updates {
		if _, err := ex.ExecContext(ctx, s.q(`UPDATE fastygo_records SET tenant_key = ? WHERE dataset_id = ? AND collection = ? AND id = ?`), u.key, datasetID, collection, u.id); err != nil {
			return err
		}
	}
	rows, err = ex.QueryContext(ctx, s.q(`SELECT id, data_json FROM fastygo_tombstones WHERE dataset_id = ? AND collection = ?`), datasetID, collection)
	if err != nil {
		return err
	}
	updates = nil
	for rows.Next() {
		var id string
		var raw sql.NullString
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		var data map[string]any
		if raw.Valid {
			_ = json.Unmarshal([]byte(raw.String), &data)
		}
		updates = append(updates, kv{id, tenantKeyOf(field, data)})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, u := range updates {
		if _, err := ex.ExecContext(ctx, s.q(`UPDATE fastygo_tombstones SET tenant_key = ? WHERE dataset_id = ? AND collection = ? AND id = ?`), u.key, datasetID, collection, u.id); err != nil {
			return err
		}
	}
	return nil
}

// idRow is one stored row that uses a public ID.
type idRow struct {
	storageID string
	tenantKey string
	data      map[string]any
}

func (s *Store) rowsWithPublicID(ctx context.Context, table, datasetID, collection, publicID string) ([]idRow, error) {
	rows, err := s.conn(ctx).QueryContext(ctx, s.q(`SELECT id, tenant_key, data_json FROM `+table+` WHERE dataset_id = ? AND collection = ? AND public_id = ? ORDER BY id`), datasetID, collection, publicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []idRow
	for rows.Next() {
		var r idRow
		var raw sql.NullString
		if err := rows.Scan(&r.storageID, &r.tenantKey, &raw); err != nil {
			return nil, err
		}
		if raw.Valid {
			_ = json.Unmarshal([]byte(raw.String), &r.data)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// resolveID maps a public record ID to the storage ID visible in ctx.
// found is false when no visible row uses the public ID. When the tenant field
// is unknown and several tenants use the ID, the lookup is ambiguous and fails.
func (s *Store) resolveID(ctx context.Context, datasetID, collection, publicID string) (storageID string, found bool, err error) {
	live, err := s.rowsWithPublicID(ctx, "fastygo_records", datasetID, collection, publicID)
	if err != nil {
		return "", false, err
	}
	if len(live) == 0 {
		return publicID, false, nil
	}
	if scope, ok := domain.TenantScopeFrom(ctx); ok {
		for _, r := range live {
			if domain.InTenant(ctx, datasetID, collection, r.data) {
				return r.storageID, true, nil
			}
		}
		_ = scope
		return publicID, false, nil
	}
	if len(live) == 1 {
		return live[0].storageID, true, nil
	}
	return "", false, fmt.Errorf("%w: record id %q exists in several tenants; use a tenant-scoped principal", domain.ErrValidation, publicID)
}

// resolveTombstone maps a public ID to the storage ID of its tombstone for the tenant key.
func (s *Store) resolveTombstone(ctx context.Context, datasetID, collection, publicID, tenantKey string, known bool) (string, bool, error) {
	rows, err := s.rowsWithPublicID(ctx, "fastygo_tombstones", datasetID, collection, publicID)
	if err != nil {
		return "", false, err
	}
	if len(rows) == 0 {
		return "", false, nil
	}
	if known {
		for _, r := range rows {
			if r.tenantKey == tenantKey {
				return r.storageID, true, nil
			}
		}
		return "", false, nil
	}
	if scope, ok := domain.TenantScopeFrom(ctx); ok && scope.FieldFor(datasetID, collection) != "" {
		for _, r := range rows {
			if r.tenantKey == scope.ID {
				return r.storageID, true, nil
			}
		}
		return "", false, nil
	}
	if len(rows) == 1 {
		return rows[0].storageID, true, nil
	}
	return "", false, fmt.Errorf("%w: tombstone %q exists in several tenants", domain.ErrValidation, publicID)
}

// newStorageID picks the storage ID for a new row with publicID.
func (s *Store) newStorageID(ctx context.Context, datasetID, collection, publicID string) (string, error) {
	var n int
	if err := s.conn(ctx).QueryRowContext(ctx, s.q(`SELECT (SELECT COUNT(*) FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?)
		+ (SELECT COUNT(*) FROM fastygo_tombstones WHERE dataset_id = ? AND collection = ? AND id = ?)`),
		datasetID, collection, publicID, datasetID, collection, publicID).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return publicID, nil
	}
	for {
		var b [12]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		candidate := "~" + hex.EncodeToString(b[:])
		if err := s.conn(ctx).QueryRowContext(ctx, s.q(`SELECT (SELECT COUNT(*) FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?)
			+ (SELECT COUNT(*) FROM fastygo_tombstones WHERE dataset_id = ? AND collection = ? AND id = ?)`),
			datasetID, collection, candidate, datasetID, collection, candidate).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return candidate, nil
		}
	}
}

// storageIDOf returns the storage ID of a live record identified by its public ID and tenant.
func (s *Store) storageIDOf(ctx context.Context, rec domain.Record) (string, error) {
	live, err := s.rowsWithPublicID(ctx, "fastygo_records", rec.DatasetID, rec.Collection, rec.ID)
	if err != nil {
		return "", err
	}
	if len(live) == 1 {
		return live[0].storageID, nil
	}
	if scope, ok := domain.TenantScopeFrom(ctx); ok {
		for _, r := range live {
			if domain.InTenant(ctx, rec.DatasetID, rec.Collection, r.data) {
				return r.storageID, nil
			}
		}
		_ = scope
	}
	field, known, err := s.tenantFieldFor(ctx, rec.DatasetID, rec.Collection)
	if err != nil {
		return "", err
	}
	if known {
		key := tenantKeyOf(field, rec.Data)
		for _, r := range live {
			if r.tenantKey == key {
				return r.storageID, nil
			}
		}
	}
	if len(live) == 0 {
		return rec.ID, nil
	}
	return "", fmt.Errorf("%w: record id %q exists in several tenants", domain.ErrValidation, rec.ID)
}

// resolveForData maps the public ID of rec to the storage ID of the row owned by
// the same tenant as rec.Data. found is false when that tenant has no live row.
func (s *Store) resolveForData(ctx context.Context, rec domain.Record) (string, bool, error) {
	live, err := s.rowsWithPublicID(ctx, "fastygo_records", rec.DatasetID, rec.Collection, rec.ID)
	if err != nil || len(live) == 0 {
		return rec.ID, false, err
	}
	if scope, ok := domain.TenantScopeFrom(ctx); ok && scope.FieldFor(rec.DatasetID, rec.Collection) != "" {
		for _, r := range live {
			if domain.InTenant(ctx, rec.DatasetID, rec.Collection, r.data) {
				return r.storageID, true, nil
			}
		}
		return rec.ID, false, nil
	}
	field, known, err := s.tenantFieldFor(ctx, rec.DatasetID, rec.Collection)
	if err != nil {
		return "", false, err
	}
	if known && field != "" {
		key := tenantKeyOf(field, rec.Data)
		for _, r := range live {
			if r.tenantKey == key {
				return r.storageID, true, nil
			}
		}
		return rec.ID, false, nil
	}
	if len(live) == 1 {
		return live[0].storageID, true, nil
	}
	return "", false, fmt.Errorf("%w: record id %q exists in several tenants", domain.ErrValidation, rec.ID)
}

// tombstoneForData finds the tombstone of rec.ID owned by the tenant of data.
func (s *Store) tombstoneForData(ctx context.Context, datasetID, collection, publicID string, data map[string]any) (domain.Tombstone, string, bool, error) {
	field, known, err := s.tenantFieldFor(ctx, datasetID, collection)
	if err != nil {
		return domain.Tombstone{}, "", false, err
	}
	if scope, ok := domain.TenantScopeFrom(ctx); ok {
		field, known = scope.FieldFor(datasetID, collection), true
	}
	sid, found, err := s.resolveTombstone(ctx, datasetID, collection, publicID, tenantKeyOf(field, data), known)
	if err != nil || !found {
		return domain.Tombstone{Collection: collection, ID: publicID}, "", false, err
	}
	tb, _, err := s.getTombstone(ctx, datasetID, collection, sid)
	tb.ID = publicID
	return tb, sid, err == nil, err
}

// scanStored loads a live record by storage ID.
func (s *Store) scanStored(ctx context.Context, datasetID, collection, sid string) (domain.Record, error) {
	row := s.conn(ctx).QueryRowContext(ctx, s.q(
		"SELECT "+recordCols+" FROM fastygo_records r WHERE r.dataset_id = ? AND r.collection = ? AND r.id = ?",
	), datasetID, collection, sid)
	return scanRecord(row)
}

// tombstoneDataPublic returns the stored body of a tombstone with this public ID.
func (s *Store) tombstoneDataPublic(ctx context.Context, datasetID, collection, publicID string) (map[string]any, error) {
	rows, err := s.rowsWithPublicID(ctx, "fastygo_tombstones", datasetID, collection, publicID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0].data, nil
}
