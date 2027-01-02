package sqlstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/fastygo/server/internal/storeinit"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

const timeLayout = time.RFC3339Nano

var (
	_ ports.Store      = (*Store)(nil)
	_ ports.Transactor = (*Store)(nil)
)

type txKey struct{}

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Store implements all fastygo/server persistence ports over standard database/sql + Dialect.
type Store struct {
	db        *sql.DB
	dialect   Dialect
	maxBlob   atomic.Int64
	writeGate WriteGate
}

// New creates a Store and applies idempotent DDL migrations for the dialect.
func New(ctx context.Context, db *sql.DB, dialect Dialect) (*Store, error) {
	if db == nil || dialect == nil {
		return nil, fmt.Errorf("%w: db and dialect are required", domain.ErrValidation)
	}
	s := &Store{db: db, dialect: dialect}
	if err := s.Migrate(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Dialect returns the active SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB exposes the underlying *sql.DB for advanced host wiring.
func (s *Store) DB() *sql.DB { return s.db }

// Close closes the underlying *sql.DB pool.
func (s *Store) Close() error { return s.db.Close() }

// WithinTx executes fn inside a single SQL transaction, reusing an active transaction in ctx when nested.
// Writers are serialized across processes before any state is read. Declare the touched datasets
// with ports.WithDatasets to lock only those datasets.
func (s *Store) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if inTx(ctx) {
		return fn(ctx)
	}
	return s.writeTx(ctx, nil, func(ctx context.Context, tx *sql.Tx) error {
		return s.withinTx(ctx, tx, fn)
	})
}

func (s *Store) withinTx(ctx context.Context, tx *sql.Tx, fn func(context.Context) error) error {
	scope := ports.DatasetScope(ctx)
	if err := s.lockWriters(ctx, tx, scope); err != nil {
		return err
	}
	txCtx := context.WithValue(ctx, txKey{}, tx)
	if len(scope) > 0 {
		txCtx = context.WithValue(txCtx, lockScopeKey{}, scope)
	}
	if err := fn(txCtx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) conn(ctx context.Context) sqlExecer {
	if s.writeGate != nil {
		var ex sqlExecer = s.db
		if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok && tx != nil {
			ex = tx
		}
		readOnly, _ := ctx.Value(readOnlyTxKey{}).(bool)
		l := activeLease(ctx)
		return guardedConnection{sqlExecer: ex, store: s, allowed: !readOnly && l != nil && l.store == s, lease: l}
	}
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok && tx != nil {
		return tx
	}
	return s.db
}

// Migrate runs the dialect DDL statements idempotently.
func (s *Store) Migrate(ctx context.Context) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if s.writeGate == nil {
		return s.migrate(ctx)
	}
	// A migration called from an active transaction keeps using that transaction's gate entry.
	if inTx(ctx) {
		if l := activeLease(ctx); l == nil || l.store != s {
			return &WriteGateError{Err: errors.New("migration outside write gate")}
		}
		return s.migrate(ctx)
	}
	return s.withWrite(ctx, func(ctx context.Context) error {
		if prelude := storeinit.Prelude(ctx); prelude != nil {
			if err := prelude(ctx); err != nil {
				return err
			}
		}
		return s.migrate(ctx)
	})
}

func (s *Store) migrate(ctx context.Context) error {
	for i, stmt := range s.dialect.DDL() {
		if _, err := s.migrationExec(ctx, stmt); err != nil {
			return fmt.Errorf("sqlstore(%s) migrate step %d: %w", s.dialect.Name(), i+1, err)
		}
	}
	if err := s.upgradeSchema(ctx); err != nil {
		return err
	}
	if err := s.upgradeTombstones(ctx); err != nil {
		return err
	}
	if err := s.upgradeTombstoneData(ctx); err != nil {
		return err
	}
	if err := s.upgradeTenantIDs(ctx); err != nil {
		return err
	}
	if err := s.createChunkTable(ctx); err != nil {
		return err
	}
	if err := s.createExtensions(ctx); err != nil {
		return err
	}
	return s.upgradeEmptyIndexes(ctx)
}

func (s *Store) upgradeSchema(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "SELECT bindings_json FROM fastygo_datasets WHERE 1 = 0")
	if err != nil {
		column := "TEXT NOT NULL DEFAULT '{}'"
		switch s.dialect.Name() {
		case "postgres":
			_, err = s.migrationExec(ctx, "ALTER TABLE fastygo_datasets ADD COLUMN IF NOT EXISTS bindings_json "+column)
		default:
			_, err = s.migrationExec(ctx, "ALTER TABLE fastygo_datasets ADD COLUMN bindings_json "+column)
		}
		if err != nil {
			// Another instance may have completed the same upgrade concurrently.
			check, checkErr := s.db.QueryContext(ctx, "SELECT bindings_json FROM fastygo_datasets WHERE 1 = 0")
			if checkErr != nil {
				return fmt.Errorf("sqlstore(%s) upgrade bindings: %w", s.dialect.Name(), err)
			}
			check.Close()
		}
	} else {
		rows.Close()
	}

	createLock := "CREATE TABLE IF NOT EXISTS fastygo_transaction_lock (id INTEGER PRIMARY KEY)"
	insertLock := "INSERT OR IGNORE INTO fastygo_transaction_lock (id) VALUES (1)"
	switch s.dialect.Name() {
	case "postgres":
		insertLock = "INSERT INTO fastygo_transaction_lock (id) VALUES (1) ON CONFLICT DO NOTHING"
	}
	for _, stmt := range []string{createLock, insertLock} {
		if _, err := s.migrationExec(ctx, stmt); err != nil {
			return fmt.Errorf("sqlstore(%s) transaction lock: %w", s.dialect.Name(), err)
		}
	}
	return nil
}

func (s *Store) q(query string) string {
	return Rebind(query, s.dialect)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format(timeLayout)
}

func parseTime(raw string) time.Time {
	t, err := time.Parse(timeLayout, raw)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func marshalBindings(b map[string]domain.MutationBinding) (string, error) {
	if len(b) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func unmarshalBindings(raw string) map[string]domain.MutationBinding {
	if raw == "" || raw == "{}" {
		return nil
	}
	var out map[string]domain.MutationBinding
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// --- DatasetStore ---

func (s *Store) ListDatasets(ctx context.Context) (_ []domain.Dataset, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	rows, err := s.conn(ctx).QueryContext(ctx, s.q(
		`SELECT id, name, entity_model, entity_fingerprint, bindings_json, revision, created_at, updated_at FROM fastygo_datasets ORDER BY id ASC`,
	))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Dataset, 0)
	for rows.Next() {
		var ds domain.Dataset
		var modelStr, bindingsStr, createdStr, updatedStr string
		if err := rows.Scan(&ds.ID, &ds.Name, &modelStr, &ds.EntityFingerprint, &bindingsStr, &ds.Revision, &createdStr, &updatedStr); err != nil {
			return nil, err
		}
		if modelStr != "" {
			ds.EntityModel = json.RawMessage(modelStr)
		}
		ds.Bindings = unmarshalBindings(bindingsStr)
		ds.CreatedAt = parseTime(createdStr)
		ds.UpdatedAt = parseTime(updatedStr)
		out = append(out, ds)
	}
	return out, rows.Err()
}

func (s *Store) GetDataset(ctx context.Context, id string) (_ domain.Dataset, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	var ds domain.Dataset
	var modelStr, bindingsStr, createdStr, updatedStr string
	err := s.conn(ctx).QueryRowContext(ctx, s.q(
		`SELECT id, name, entity_model, entity_fingerprint, bindings_json, revision, created_at, updated_at FROM fastygo_datasets WHERE id = ?`,
	), id).Scan(&ds.ID, &ds.Name, &modelStr, &ds.EntityFingerprint, &bindingsStr, &ds.Revision, &createdStr, &updatedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Dataset{}, fmt.Errorf("%w: dataset %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.Dataset{}, err
	}
	if modelStr != "" {
		ds.EntityModel = json.RawMessage(modelStr)
	}
	ds.Bindings = unmarshalBindings(bindingsStr)
	ds.CreatedAt = parseTime(createdStr)
	ds.UpdatedAt = parseTime(updatedStr)
	return ds, nil
}

func (s *Store) SaveDataset(ctx context.Context, ds domain.Dataset) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.datasetTx(ctx, func(txCtx context.Context) error {
		return s.saveDataset(txCtx, ds)
	}, ds.ID)
}

func (s *Store) saveDataset(ctx context.Context, ds domain.Dataset) error {
	if err := ds.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if existing, err := s.GetDataset(ctx, ds.ID); err == nil {
		ds.CreatedAt = existing.CreatedAt
		if ds.Revision == 0 {
			ds.Revision = existing.Revision
		}
		if ds.Bindings == nil && len(existing.Bindings) > 0 {
			ds.Bindings = existing.Bindings
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	} else {
		ds.CreatedAt = now
	}
	ds.UpdatedAt = now
	bindingsStr, err := marshalBindings(ds.Bindings)
	if err != nil {
		return err
	}
	modelStr := string(ds.EntityModel)
	_, err = s.conn(ctx).ExecContext(ctx, s.q(s.dialect.UpsertDatasetSQL()),
		ds.ID, ds.Name, modelStr, ds.EntityFingerprint, bindingsStr, ds.Revision, formatTime(ds.CreatedAt), formatTime(ds.UpdatedAt),
	)
	return err
}

func (s *Store) DeleteDataset(ctx context.Context, id string) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.datasetTx(ctx, func(txCtx context.Context) error {
		ex := s.conn(txCtx)
		for _, table := range []string{"fastygo_records", "fastygo_tombstones", "fastygo_idempotency", "fastygo_index_defs", "fastygo_index_entries", "fastygo_sync_conflicts", "fastygo_record_ancestry"} {
			if _, err := ex.ExecContext(txCtx, s.q("DELETE FROM "+table+" WHERE dataset_id = ?"), id); err != nil {
				return err
			}
		}
		res, err := ex.ExecContext(txCtx, s.q(`DELETE FROM fastygo_datasets WHERE id = ?`), id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return fmt.Errorf("%w: dataset %q", domain.ErrNotFound, id)
		}
		return nil
	}, id)
}

// --- RecordStore ---

func (s *Store) ListRecords(ctx context.Context, datasetID, collection string) (_ []domain.Record, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if _, err := s.GetDataset(ctx, datasetID); err != nil {
		return nil, err
	}
	where, args, err := s.andTenant(ctx, "r.dataset_id = ? AND r.collection = ?", []any{datasetID, collection}, datasetID, collection)
	if err != nil {
		return nil, err
	}
	rows, err := s.conn(ctx).QueryContext(ctx, s.q(
		`SELECT `+recordCols+` FROM fastygo_records r WHERE `+where+` ORDER BY `+s.binary("r.id")+` ASC`,
	), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Record, 0)
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) GetRecord(ctx context.Context, datasetID, collection, id string) (_ domain.Record, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	sid, _, err := s.resolveID(ctx, datasetID, collection, id)
	if err != nil {
		return domain.Record{}, err
	}
	where, args, err := s.andTenant(ctx, "r.dataset_id = ? AND r.collection = ? AND r.id = ?", []any{datasetID, collection, sid}, datasetID, collection)
	if err != nil {
		return domain.Record{}, err
	}
	row := s.conn(ctx).QueryRowContext(ctx, s.q(
		`SELECT `+recordCols+` FROM fastygo_records r WHERE `+where,
	), args...)
	rec, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Record{}, fmt.Errorf("%w: record %s/%s/%s", domain.ErrNotFound, datasetID, collection, id)
	}
	return rec, err
}

func (s *Store) CreateRecord(ctx context.Context, rec domain.Record) (_ domain.Record, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if rec.Version == 0 {
		rec.Version = 1
	}
	if err := rec.Validate(); err != nil {
		return domain.Record{}, err
	}
	var created domain.Record
	err := s.datasetTx(ctx, func(txCtx context.Context) error {
		ex := s.conn(txCtx)
		rev, err := bumpDatasetRevisionExec(txCtx, ex, s.dialect, rec.DatasetID)
		if err != nil {
			return err
		}
		if rec.Data, err = domain.StampTenant(txCtx, rec.DatasetID, rec.Collection, rec.Data); err != nil {
			return err
		}
		publicID := rec.ID
		field, known, err := s.tenantFieldFor(txCtx, rec.DatasetID, rec.Collection)
		if err != nil {
			return err
		}
		key := tenantKeyOf(field, rec.Data)
		live, err := s.rowsWithPublicID(txCtx, "fastygo_records", rec.DatasetID, rec.Collection, publicID)
		if err != nil {
			return err
		}
		for _, row := range live {
			if !known {
				// The tenant field is unknown, so IDs stay unique across the collection.
				if !domain.InTenant(txCtx, rec.DatasetID, rec.Collection, row.data) {
					return hiddenRecord(rec.DatasetID, rec.Collection, publicID)
				}
				return fmt.Errorf("%w: record %q already exists", domain.ErrDuplicate, publicID)
			}
			if row.tenantKey == key {
				return fmt.Errorf("%w: record %q already exists", domain.ErrDuplicate, publicID)
			}
		}
		now := time.Now().UTC()
		rec.Version = 1
		tsid, deleted, err := s.resolveTombstone(txCtx, rec.DatasetID, rec.Collection, publicID, key, known)
		if err != nil {
			return err
		}
		var tb domain.Tombstone
		if deleted {
			tb, _, err = s.getTombstone(txCtx, rec.DatasetID, rec.Collection, tsid)
			if err != nil {
				return err
			}
		}
		rec.Ancestry = nil
		if deleted {
			rec.Version = tb.NextVersion()
		}
		rec.Revision = rev
		rec.CreatedAt = now
		rec.UpdatedAt = now
		dataBytes, err := json.Marshal(rec.Data)
		if err != nil {
			return err
		}
		sid, err := s.newStorageID(txCtx, rec.DatasetID, rec.Collection, publicID)
		if err != nil {
			return err
		}
		_, err = ex.ExecContext(txCtx, s.q(
			`INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at, public_id, tenant_key)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		), rec.DatasetID, rec.Collection, sid, rec.Version, rec.Revision, string(dataBytes), formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt), publicID, key)
		if err != nil {
			if s.dialect.IsUniqueViolation(err) {
				return fmt.Errorf("%w: record %q already exists", domain.ErrDuplicate, rec.ID)
			}
			return err
		}
		// Clear the tombstone of a re-created record ID; its version continues the sequence.
		if deleted {
			if _, err := ex.ExecContext(txCtx, s.q(
				`DELETE FROM fastygo_tombstones WHERE dataset_id = ? AND collection = ? AND id = ?`,
			), rec.DatasetID, rec.Collection, tsid); err != nil {
				return err
			}
			if tb.Ancestry, err = s.getAncestry(txCtx, rec.DatasetID, rec.Collection, tsid); err != nil {
				return err
			}
			if err := s.putAncestry(txCtx, rec.DatasetID, rec.Collection, sid, rev, domain.RecreatedAncestry(tb, rec.Version)); err != nil {
				return err
			}
		}

		created = rec
		return s.reindex(txCtx, rec)
	}, rec.DatasetID)
	return created, err
}

func (s *Store) UpdateRecord(ctx context.Context, rec domain.Record, expectedVersion int64) (_ domain.Record, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if err := rec.Validate(); err != nil {
		return domain.Record{}, err
	}
	var updated domain.Record
	err := s.datasetTx(ctx, func(txCtx context.Context) error {
		ex := s.conn(txCtx)
		prev, err := s.GetRecord(txCtx, rec.DatasetID, rec.Collection, rec.ID)
		if err != nil {
			return err
		}
		sid, _, err := s.resolveID(txCtx, rec.DatasetID, rec.Collection, rec.ID)
		if err != nil {
			return err
		}
		if scope, ok := domain.TenantScopeFrom(txCtx); ok {
			field := scope.FieldFor(rec.DatasetID, rec.Collection)
			if _, present := rec.Data[field]; field != "" && (present || prev.Data[field] != nil) {
				if fmt.Sprint(rec.Data[field]) != fmt.Sprint(prev.Data[field]) {
					return fmt.Errorf("%w: tenant field %q cannot be changed", domain.ErrValidation, field)
				}
			}
		}
		currentVersion := prev.Version
		if currentVersion != expectedVersion {
			return fmt.Errorf("%w: expected version %d, got %d", domain.ErrVersionConflict, expectedVersion, currentVersion)
		}

		rev, err := bumpDatasetRevisionExec(txCtx, ex, s.dialect, rec.DatasetID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		rec.Version = currentVersion + 1
		rec.Revision = rev
		rec.CreatedAt = prev.CreatedAt
		rec.UpdatedAt = now
		if prev, err = s.withAncestry(txCtx, prev); err != nil {
			return err
		}
		ancestry := domain.NextAncestry(prev, rec)
		rec.Ancestry = nil
		dataBytes, err := json.Marshal(rec.Data)
		if err != nil {
			return err
		}

		res, err := ex.ExecContext(txCtx, s.q(
			`UPDATE fastygo_records SET version = ?, revision = ?, data_json = ?, updated_at = ?
			 WHERE dataset_id = ? AND collection = ? AND id = ? AND version = ?`,
		), rec.Version, rec.Revision, string(dataBytes), formatTime(rec.UpdatedAt),
			rec.DatasetID, rec.Collection, sid, expectedVersion)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return fmt.Errorf("%w: concurrent update", domain.ErrVersionConflict)
		}
		if err := s.putAncestry(txCtx, rec.DatasetID, rec.Collection, sid, rev, ancestry); err != nil {
			return err
		}
		updated = rec
		return s.reindex(txCtx, rec)
	}, rec.DatasetID)
	return updated, err
}

func (s *Store) DeleteRecord(ctx context.Context, datasetID, collection, id string) (_ domain.Tombstone, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	var tb domain.Tombstone
	err := s.datasetTx(ctx, func(txCtx context.Context) error {
		ex := s.conn(txCtx)
		prev, err := s.GetRecord(txCtx, datasetID, collection, id)
		if err != nil {
			return err
		}
		sid, _, err := s.resolveID(txCtx, datasetID, collection, id)
		if err != nil {
			return err
		}
		if prev, err = s.withAncestrySID(txCtx, prev, sid); err != nil {
			return err
		}
		version := prev.Version
		if _, err := ex.ExecContext(txCtx, s.q(
			`DELETE FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?`,
		), datasetID, collection, sid); err != nil {
			return err
		}

		rev, err := bumpDatasetRevisionExec(txCtx, ex, s.dialect, datasetID)
		if err != nil {
			return err
		}
		tb = domain.Tombstone{
			Collection: collection,
			ID:         id,
			DeletedAt:  time.Now().UTC(),
			Revision:   rev,
			Version:    version,
		}
		stored := tb
		stored.Ancestry = domain.DeletedAncestry(prev)
		if err := s.putTombstoneSID(txCtx, datasetID, stored, sid, prev.Data); err != nil {
			return err
		}
		return s.dropEntries(txCtx, datasetID, collection, sid)
	}, datasetID)
	return tb, err
}

func (s *Store) RecordIdempotency(ctx context.Context, datasetID, key, recordID string) (_ string, _ bool, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	ex := s.conn(ctx)
	res, err := s.writeExec(ctx, s.q(s.dialect.InsertIdempotencyIgnoreSQL()), datasetID, key, recordID)
	if err != nil {
		return "", false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		return recordID, false, nil
	}
	var existing string
	err = ex.QueryRowContext(ctx, s.q(
		`SELECT record_id FROM fastygo_idempotency WHERE dataset_id = ? AND idem_key = ?`,
	), datasetID, key).Scan(&existing)
	if err != nil {
		return "", false, err
	}
	return existing, true, nil
}

// --- SnapshotStore ---

func (s *Store) ExportSnapshot(ctx context.Context, datasetID string, sinceRevision int64) (_ domain.Snapshot, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if inTx(ctx) {
		return s.exportSnapshot(ctx, datasetID, sinceRevision)
	}
	// A read-only transaction at snapshot isolation sees one consistent state without blocking writers.
	opts := &sql.TxOptions{ReadOnly: true}
	if s.rowLocks() {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return domain.Snapshot{}, err
	}
	defer tx.Rollback()
	readCtx := context.WithValue(ctx, txKey{}, tx)
	if s.writeGate != nil {
		readCtx = context.WithValue(readCtx, readOnlyTxKey{}, true)
	}
	return s.exportSnapshot(readCtx, datasetID, sinceRevision)
}

func (s *Store) exportSnapshot(ctx context.Context, datasetID string, sinceRevision int64) (domain.Snapshot, error) {
	ds, err := s.GetDataset(ctx, datasetID)
	if err != nil {
		return domain.Snapshot{}, err
	}
	snap := domain.Snapshot{
		SchemaVersion:     domain.SnapshotSchemaVersion,
		DatasetID:         ds.ID,
		EntityFingerprint: ds.EntityFingerprint,
		ExportedAt:        time.Now().UTC(),
		Revision:          ds.Revision,
		Collections:       make(map[string][]domain.Record),
	}

	ex := s.conn(ctx)
	rows, err := ex.QueryContext(ctx, s.q(
		`SELECT COALESCE(public_id, id), dataset_id, collection, version, revision, data_json, created_at, updated_at
		 FROM fastygo_records WHERE dataset_id = ? AND revision > ? ORDER BY collection ASC, id ASC`,
	), datasetID, sinceRevision)
	if err != nil {
		return domain.Snapshot{}, err
	}
	defer rows.Close()
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return domain.Snapshot{}, err
		}
		snap.Collections[rec.Collection] = append(snap.Collections[rec.Collection], rec)
	}
	if err := rows.Err(); err != nil {
		return domain.Snapshot{}, err
	}

	tRows, err := ex.QueryContext(ctx, s.q(
		`SELECT collection, COALESCE(public_id, id), revision, version, deleted_at, data_json
		 FROM fastygo_tombstones WHERE dataset_id = ? AND revision > ? ORDER BY revision ASC, collection ASC, id ASC`,
	), datasetID, sinceRevision)
	if err != nil {
		return domain.Snapshot{}, err
	}
	defer tRows.Close()
	tombData := map[[2]string]map[string]any{}
	for tRows.Next() {
		var tb domain.Tombstone
		var deletedStr string
		var raw sql.NullString
		if err := tRows.Scan(&tb.Collection, &tb.ID, &tb.Revision, &tb.Version, &deletedStr, &raw); err != nil {
			return domain.Snapshot{}, err
		}
		tb.DeletedAt = parseTime(deletedStr)
		snap.Tombstones = append(snap.Tombstones, tb)
		if raw.Valid {
			var data map[string]any
			if err := json.Unmarshal([]byte(raw.String), &data); err != nil {
				return domain.Snapshot{}, err
			}
			tombData[[2]string{tb.Collection, tb.ID}] = data
		}
	}
	if err := tRows.Err(); err != nil {
		return domain.Snapshot{}, err
	}
	tRows.Close()
	rows.Close()
	if err := s.attachAncestry(ctx, &snap, sinceRevision); err != nil {
		return domain.Snapshot{}, err
	}
	if err := s.filterSnapshotForTenant(ctx, &snap, tombData); err != nil {
		return domain.Snapshot{}, err
	}
	return snap, nil
}

func (s *Store) ApplySnapshot(ctx context.Context, snap domain.Snapshot) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if err := snap.Validate(); err != nil {
		return err
	}
	err := s.datasetTx(ctx, func(txCtx context.Context) error {
		ex := s.conn(txCtx)
		var currentFP string
		var currentRev int64
		err := ex.QueryRowContext(txCtx, s.q(
			`SELECT entity_fingerprint, revision FROM fastygo_datasets WHERE id = ?`,
		), snap.DatasetID).Scan(&currentFP, &currentRev)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: dataset %q", domain.ErrNotFound, snap.DatasetID)
		}
		if err != nil {
			return err
		}
		if currentFP != "" && currentFP != snap.EntityFingerprint {
			return fmt.Errorf("%w: dataset has %s, snapshot has %s", domain.ErrFingerprintMismatch, currentFP, snap.EntityFingerprint)
		}
		if err := s.guardTenantSnapshot(txCtx, &snap); err != nil {
			return err
		}

		var conflicts []domain.SyncConflict
		mode := domain.SyncModeOf(ctx)
		cursor := domain.NewImportCursor(ctx, currentRev, snap)
		for _, col := range snap.CollectionNames() {
			list := snap.Collections[col]
			for _, rec := range list {
				rec.Ancestry = rec.Ancestry.Normalize()
				sid, exists, err := s.resolveForData(txCtx, rec)
				if err != nil {
					return err
				}
				var existing domain.Record
				if exists {
					if existing, err = s.scanStored(txCtx, snap.DatasetID, col, sid); err != nil {
						return err
					}
				}
				if exists {
					if existing, err = s.withAncestrySID(txCtx, existing, sid); err != nil {
						return err
					}
					merged, decision, err := domain.MergeRecord(existing, rec, mode)
					if err != nil {
						return err
					}
					if decision == domain.MergeConflict {
						conflicts = append(conflicts, domain.NewSyncConflict(existing, rec))
					}
					if decision != domain.MergeApply {
						continue
					}
					rec = merged
				}

				tb, tsid, deleted, err := s.tombstoneForData(txCtx, snap.DatasetID, col, rec.ID, rec.Data)
				if err != nil {
					return err
				}
				if deleted && tb.Supersedes(rec) {
					return fmt.Errorf("%w: snapshot record %s/%s was deleted later", domain.ErrVersionConflict, col, rec.ID)
				}

				dataBytes, err := json.Marshal(rec.Data)
				if err != nil {
					return err
				}
				rec.Revision = cursor.Next(rec.Revision)
				if !exists {
					if sid, err = s.newStorageID(txCtx, snap.DatasetID, col, rec.ID); err != nil {
						return err
					}
				}
				field, _, err := s.tenantFieldFor(txCtx, snap.DatasetID, col)
				if err != nil {
					return err
				}
				if _, err := ex.ExecContext(txCtx, s.q(s.dialect.UpsertRecordSQL()),
					snap.DatasetID, col, sid, rec.Version, rec.Revision, string(dataBytes), formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt),
				); err != nil {
					return err
				}
				if _, err := ex.ExecContext(txCtx, s.q(`UPDATE fastygo_records SET public_id = ?, tenant_key = ? WHERE dataset_id = ? AND collection = ? AND id = ?`),
					rec.ID, tenantKeyOf(field, rec.Data), snap.DatasetID, col, sid); err != nil {
					return err
				}
				if err := s.putAncestry(txCtx, snap.DatasetID, col, sid, rec.Revision, rec.Ancestry); err != nil {
					return err
				}
				// Drop the older tombstone superseded by this record.
				if deleted {
					if _, err := ex.ExecContext(txCtx, s.q(
						`DELETE FROM fastygo_tombstones WHERE dataset_id = ? AND collection = ? AND id = ?`,
					), snap.DatasetID, col, tsid); err != nil {
						return err
					}
				}
			}
		}

		for _, tb := range snap.Tombstones {
			tb.Ancestry = tb.Ancestry.Normalize()
			var existing domain.Record
			live := false
			sid := ""
			if tenantScoped(txCtx) {
				var err error
				sid, live, err = s.resolveID(txCtx, snap.DatasetID, tb.Collection, tb.ID)
				if err != nil {
					return err
				}
			} else {
				// Unscoped imports match the tenant recorded for an earlier deletion of this ID.
				cands, err := s.rowsWithPublicID(txCtx, "fastygo_records", snap.DatasetID, tb.Collection, tb.ID)
				if err != nil {
					return err
				}
				switch len(cands) {
				case 0:
				case 1:
					sid, live = cands[0].storageID, true
				default:
					tombs, err := s.rowsWithPublicID(txCtx, "fastygo_tombstones", snap.DatasetID, tb.Collection, tb.ID)
					if err != nil {
						return err
					}
					for _, c := range cands {
						for _, t := range tombs {
							if t.tenantKey == c.tenantKey {
								sid, live = c.storageID, true
							}
						}
					}
					if !live {
						return fmt.Errorf("%w: record id %q exists in several tenants", domain.ErrValidation, tb.ID)
					}
				}
			}
			var err error
			if live {
				if existing, err = s.scanStored(txCtx, snap.DatasetID, tb.Collection, sid); err != nil {
					return err
				}
				if existing, err = s.withAncestrySID(txCtx, existing, sid); err != nil {
					return err
				}
				// Never let an older or divergent tombstone delete a local record.
				decision := domain.DecideDelete(existing, tb, mode)
				if decision == domain.MergeConflict {
					conflicts = append(conflicts, domain.NewDeleteConflict(existing, tb))
				}
				if decision != domain.MergeApply {
					continue
				}
			}
			body0 := existing.Data
			if !live {
				body0, err = domain.StampTenant(txCtx, snap.DatasetID, tb.Collection, nil)
				if err != nil {
					return err
				}
			}
			prev, ptsid, found, err := s.tombstoneForData(txCtx, snap.DatasetID, tb.Collection, tb.ID, body0)
			if err != nil {
				return err
			}
			if found && (prev.NewerThan(tb) || prev.SameDeletion(tb)) {
				continue
			}
			tb.Revision = cursor.Next(tb.Revision)
			if live {
				if _, err := ex.ExecContext(txCtx, s.q(
					`DELETE FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?`,
				), snap.DatasetID, tb.Collection, sid); err != nil {
					return err
				}
			}
			var body map[string]any
			switch {
			case live:
				body = existing.Data
			case found:
				// Keep the body recorded by the previous deletion.
				if body, err = s.tombstoneData(txCtx, snap.DatasetID, tb.Collection, ptsid); err != nil {
					return err
				}
			default:
				// A tombstone for a record this store never saw belongs to the importing tenant.
				body, err = domain.StampTenant(txCtx, snap.DatasetID, tb.Collection, nil)
				if err != nil {
					return err
				}
			}
			tsid := sid
			switch {
			case live:
			case found:
				tsid = ptsid
			default:
				if tsid, err = s.newStorageID(txCtx, snap.DatasetID, tb.Collection, tb.ID); err != nil {
					return err
				}
			}
			if err := s.putTombstoneSID(txCtx, snap.DatasetID, tb, tsid, body); err != nil {
				return err
			}
			if live {
				if err := s.dropEntries(txCtx, snap.DatasetID, tb.Collection, sid); err != nil {
					return err
				}
			}
		}

		if len(conflicts) > 0 {
			return &domain.SyncConflictError{Conflicts: conflicts}
		}

		if err := s.reindexSnapshot(txCtx, snap); err != nil {
			return err
		}
		nextRev := cursor.Revision()
		if _, err := ex.ExecContext(txCtx, s.q(
			`UPDATE fastygo_datasets SET entity_fingerprint = ?, revision = ?, updated_at = ? WHERE id = ?`,
		), snap.EntityFingerprint, nextRev, formatTime(time.Now().UTC()), snap.DatasetID); err != nil {
			return err
		}
		return nil
	}, snap.DatasetID)
	// Persist conflicts after the rejected import rolled back, unless an outer transaction owns ctx.
	var ce *domain.SyncConflictError
	if !inTx(ctx) && errors.As(err, &ce) {
		if recErr := s.RecordSyncConflicts(ctx, ce.Conflicts); recErr != nil {
			return errors.Join(err, recErr)
		}
	}
	return err
}

// --- MediaStore ---

// PutBlob stores data. It is a thin wrapper over PutBlobStream.
func (s *Store) PutBlob(ctx context.Context, data []byte) (_ string, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if max := s.maxBlobBytes(); max > 0 && int64(len(data)) > max {
		return "", fmt.Errorf("%w: limit is %d bytes", domain.ErrBlobTooLarge, max)
	}
	digest, _, err := s.PutBlobStream(ctx, bytes.NewReader(data))
	return digest, err
}

// GetBlob returns the whole blob. Use OpenBlob to stream large blobs.
func (s *Store) GetBlob(ctx context.Context, digest string) (_ []byte, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.readBlob(ctx, digest)
}

// --- JobQueue (Transactional Outbox) ---

func (s *Store) Enqueue(ctx context.Context, job domain.Job) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if err := job.Validate(); err != nil {
		return err
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	return s.datasetTx(ctx, func(ctx context.Context) error { return s.enqueue(ctx, job) }, job.DatasetID)
}

// Dequeue removes the oldest pending job. Prefer Claim and Ack for reliable delivery.
func (s *Store) Dequeue(ctx context.Context) (_ domain.Job, _ bool, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	var job domain.Job
	var found bool
	err := s.queueTx(ctx, func(txCtx context.Context) error {
		if err := s.adoptJobs(txCtx); err != nil {
			return err
		}
		seq, ok, err := s.lockNextJob(txCtx, "s.dead = 0 AND s.lease_token = ''")
		if err != nil || !ok {
			return err
		}
		_, j, err := scanJob(s.conn(txCtx).QueryRowContext(txCtx, s.q(jobSelect+" WHERE j.seq = ?"), seq))
		if err != nil {
			return err
		}
		job, found = j, true
		return s.deleteJob(txCtx, seq)
	})
	return job, found, err
}

func (s *Store) Len() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM fastygo_jobs`).Scan(&n)
	return n
}

// --- helpers ---

type scanner interface {
	Scan(dest ...any) error
}

func scanRecord(sc scanner) (domain.Record, error) {
	var rec domain.Record
	var dataStr, createdStr, updatedStr string
	if err := sc.Scan(&rec.ID, &rec.DatasetID, &rec.Collection, &rec.Version, &rec.Revision, &dataStr, &createdStr, &updatedStr); err != nil {
		return domain.Record{}, err
	}
	rec.Data = make(map[string]any)
	if dataStr != "" {
		if err := json.Unmarshal([]byte(dataStr), &rec.Data); err != nil {
			return domain.Record{}, err
		}
	}
	rec.CreatedAt = parseTime(createdStr)
	rec.UpdatedAt = parseTime(updatedStr)
	return rec, nil
}

func bumpDatasetRevisionExec(ctx context.Context, ex sqlExecer, d Dialect, datasetID string) (int64, error) {
	var rev int64
	err := ex.QueryRowContext(ctx, Rebind(`SELECT revision FROM fastygo_datasets WHERE id = ?`, d), datasetID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: dataset %q", domain.ErrNotFound, datasetID)
	}
	if err != nil {
		return 0, err
	}
	rev++
	if _, err := ex.ExecContext(ctx, Rebind(`UPDATE fastygo_datasets SET revision = ?, updated_at = ? WHERE id = ?`, d),
		rev, formatTime(time.Now().UTC()), datasetID,
	); err != nil {
		return 0, err
	}
	return rev, nil
}

func (s *Store) ListBlobs(ctx context.Context) (_ []string, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	rows, err := s.conn(ctx).QueryContext(ctx, s.q(`SELECT digest FROM fastygo_media_blobs ORDER BY digest ASC`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) ExportIdempotency(ctx context.Context, datasetID string) (_ map[string]string, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	rows, err := s.conn(ctx).QueryContext(ctx, s.q(
		`SELECT idem_key, record_id FROM fastygo_idempotency WHERE dataset_id = ? ORDER BY idem_key ASC`,
	), datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) ImportIdempotency(ctx context.Context, datasetID string, keys map[string]string) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	if len(keys) == 0 {
		return nil
	}
	return s.datasetTx(ctx, func(txCtx context.Context) error {
		ex := s.conn(txCtx)
		for k, v := range keys {
			if _, err := ex.ExecContext(txCtx, s.q(s.dialect.InsertIdempotencyIgnoreSQL()), datasetID, k, v); err != nil {
				return err
			}
		}
		return nil
	}, datasetID)
}

func (s *Store) ListJobs(ctx context.Context) (_ []domain.Job, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.listJobs(ctx, jobSelect+" ORDER BY j.seq ASC")
}
