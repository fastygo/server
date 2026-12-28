package sqlstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

const timeLayout = time.RFC3339Nano

var _ ports.Store = (*Store)(nil)

// Store implements all fastygo/server persistence ports over standard database/sql + Dialect.
type Store struct {
	db      *sql.DB
	dialect Dialect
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

// Migrate runs the dialect DDL statements idempotently.
func (s *Store) Migrate(ctx context.Context) error {
	for i, stmt := range s.dialect.DDL() {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("sqlstore(%s) migrate step %d: %w", s.dialect.Name(), i+1, err)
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

// --- DatasetStore ---

func (s *Store) ListDatasets(ctx context.Context) ([]domain.Dataset, error) {
	rows, err := s.db.QueryContext(ctx, s.q(
		`SELECT id, name, entity_model, entity_fingerprint, revision, created_at, updated_at FROM fastygo_datasets ORDER BY id ASC`,
	))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Dataset, 0)
	for rows.Next() {
		var ds domain.Dataset
		var modelStr, createdStr, updatedStr string
		if err := rows.Scan(&ds.ID, &ds.Name, &modelStr, &ds.EntityFingerprint, &ds.Revision, &createdStr, &updatedStr); err != nil {
			return nil, err
		}
		if modelStr != "" {
			ds.EntityModel = json.RawMessage(modelStr)
		}
		ds.CreatedAt = parseTime(createdStr)
		ds.UpdatedAt = parseTime(updatedStr)
		out = append(out, ds)
	}
	return out, rows.Err()
}

func (s *Store) GetDataset(ctx context.Context, id string) (domain.Dataset, error) {
	var ds domain.Dataset
	var modelStr, createdStr, updatedStr string
	err := s.db.QueryRowContext(ctx, s.q(
		`SELECT id, name, entity_model, entity_fingerprint, revision, created_at, updated_at FROM fastygo_datasets WHERE id = ?`,
	), id).Scan(&ds.ID, &ds.Name, &modelStr, &ds.EntityFingerprint, &ds.Revision, &createdStr, &updatedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Dataset{}, fmt.Errorf("%w: dataset %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.Dataset{}, err
	}
	if modelStr != "" {
		ds.EntityModel = json.RawMessage(modelStr)
	}
	ds.CreatedAt = parseTime(createdStr)
	ds.UpdatedAt = parseTime(updatedStr)
	return ds, nil
}

func (s *Store) SaveDataset(ctx context.Context, ds domain.Dataset) error {
	if err := ds.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if existing, err := s.GetDataset(ctx, ds.ID); err == nil {
		ds.CreatedAt = existing.CreatedAt
		if ds.Revision == 0 {
			ds.Revision = existing.Revision
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	} else {
		ds.CreatedAt = now
	}
	ds.UpdatedAt = now
	modelStr := string(ds.EntityModel)
	_, err := s.db.ExecContext(ctx, s.q(s.dialect.UpsertDatasetSQL()),
		ds.ID, ds.Name, modelStr, ds.EntityFingerprint, ds.Revision, formatTime(ds.CreatedAt), formatTime(ds.UpdatedAt),
	)
	return err
}

func (s *Store) DeleteDataset(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, table := range []string{"fastygo_records", "fastygo_tombstones", "fastygo_idempotency"} {
		if _, err := tx.ExecContext(ctx, s.q("DELETE FROM "+table+" WHERE dataset_id = ?"), id); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, s.q(`DELETE FROM fastygo_datasets WHERE id = ?`), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: dataset %q", domain.ErrNotFound, id)
	}
	return tx.Commit()
}

// --- RecordStore ---

func (s *Store) ListRecords(ctx context.Context, datasetID, collection string) ([]domain.Record, error) {
	if _, err := s.GetDataset(ctx, datasetID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, s.q(
		`SELECT id, dataset_id, collection, version, revision, data_json, created_at, updated_at
		 FROM fastygo_records WHERE dataset_id = ? AND collection = ? ORDER BY id ASC`,
	), datasetID, collection)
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

func (s *Store) GetRecord(ctx context.Context, datasetID, collection, id string) (domain.Record, error) {
	row := s.db.QueryRowContext(ctx, s.q(
		`SELECT id, dataset_id, collection, version, revision, data_json, created_at, updated_at
		 FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?`,
	), datasetID, collection, id)
	rec, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Record{}, fmt.Errorf("%w: record %s/%s/%s", domain.ErrNotFound, datasetID, collection, id)
	}
	return rec, err
}

func (s *Store) CreateRecord(ctx context.Context, rec domain.Record) (domain.Record, error) {
	if rec.Version == 0 {
		rec.Version = 1
	}
	if err := rec.Validate(); err != nil {
		return domain.Record{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Record{}, err
	}
	defer tx.Rollback()

	rev, err := bumpDatasetRevisionTx(ctx, tx, s.dialect, rec.DatasetID)
	if err != nil {
		return domain.Record{}, err
	}
	now := time.Now().UTC()
	rec.Version = 1
	rec.Revision = rev
	rec.CreatedAt = now
	rec.UpdatedAt = now
	dataBytes, err := json.Marshal(rec.Data)
	if err != nil {
		return domain.Record{}, err
	}

	_, err = tx.ExecContext(ctx, s.q(
		`INSERT INTO fastygo_records (dataset_id, collection, id, version, revision, data_json, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
	), rec.DatasetID, rec.Collection, rec.ID, rec.Version, rec.Revision, string(dataBytes), formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt))
	if err != nil {
		if s.dialect.IsUniqueViolation(err) {
			return domain.Record{}, fmt.Errorf("%w: record %q already exists", domain.ErrDuplicate, rec.ID)
		}
		return domain.Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Record{}, err
	}
	return rec, nil
}

func (s *Store) UpdateRecord(ctx context.Context, rec domain.Record, expectedVersion int64) (domain.Record, error) {
	if err := rec.Validate(); err != nil {
		return domain.Record{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Record{}, err
	}
	defer tx.Rollback()

	var currentVersion int64
	var createdStr string
	err = tx.QueryRowContext(ctx, s.q(
		`SELECT version, created_at FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?`,
	), rec.DatasetID, rec.Collection, rec.ID).Scan(&currentVersion, &createdStr)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Record{}, fmt.Errorf("%w: record %q", domain.ErrNotFound, rec.ID)
	}
	if err != nil {
		return domain.Record{}, err
	}
	if currentVersion != expectedVersion {
		return domain.Record{}, fmt.Errorf("%w: expected version %d, got %d", domain.ErrVersionConflict, expectedVersion, currentVersion)
	}

	rev, err := bumpDatasetRevisionTx(ctx, tx, s.dialect, rec.DatasetID)
	if err != nil {
		return domain.Record{}, err
	}
	now := time.Now().UTC()
	rec.Version = currentVersion + 1
	rec.Revision = rev
	rec.CreatedAt = parseTime(createdStr)
	rec.UpdatedAt = now
	dataBytes, err := json.Marshal(rec.Data)
	if err != nil {
		return domain.Record{}, err
	}

	res, err := tx.ExecContext(ctx, s.q(
		`UPDATE fastygo_records SET version = ?, revision = ?, data_json = ?, updated_at = ?
		 WHERE dataset_id = ? AND collection = ? AND id = ? AND version = ?`,
	), rec.Version, rec.Revision, string(dataBytes), formatTime(rec.UpdatedAt),
		rec.DatasetID, rec.Collection, rec.ID, expectedVersion)
	if err != nil {
		return domain.Record{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.Record{}, fmt.Errorf("%w: concurrent update", domain.ErrVersionConflict)
	}
	if err := tx.Commit(); err != nil {
		return domain.Record{}, err
	}
	return rec, nil
}

func (s *Store) DeleteRecord(ctx context.Context, datasetID, collection, id string) (domain.Tombstone, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Tombstone{}, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, s.q(
		`DELETE FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?`,
	), datasetID, collection, id)
	if err != nil {
		return domain.Tombstone{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.Tombstone{}, fmt.Errorf("%w: record %q", domain.ErrNotFound, id)
	}

	rev, err := bumpDatasetRevisionTx(ctx, tx, s.dialect, datasetID)
	if err != nil {
		return domain.Tombstone{}, err
	}
	tb := domain.Tombstone{
		Collection: collection,
		ID:         id,
		DeletedAt:  time.Now().UTC(),
		Revision:   rev,
	}
	if _, err := tx.ExecContext(ctx, s.q(s.dialect.UpsertTombstoneSQL()),
		datasetID, tb.Collection, tb.ID, tb.Revision, formatTime(tb.DeletedAt),
	); err != nil {
		return domain.Tombstone{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Tombstone{}, err
	}
	return tb, nil
}

func (s *Store) RecordIdempotency(ctx context.Context, datasetID, key, recordID string) (string, bool, error) {
	res, err := s.db.ExecContext(ctx, s.q(s.dialect.InsertIdempotencyIgnoreSQL()), datasetID, key, recordID)
	if err != nil {
		return "", false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		return recordID, false, nil
	}
	var existing string
	err = s.db.QueryRowContext(ctx, s.q(
		`SELECT record_id FROM fastygo_idempotency WHERE dataset_id = ? AND idem_key = ?`,
	), datasetID, key).Scan(&existing)
	if err != nil {
		return "", false, err
	}
	return existing, true, nil
}

// --- SnapshotStore ---

func (s *Store) ExportSnapshot(ctx context.Context, datasetID string, sinceRevision int64) (domain.Snapshot, error) {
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

	rows, err := s.db.QueryContext(ctx, s.q(
		`SELECT id, dataset_id, collection, version, revision, data_json, created_at, updated_at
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

	tRows, err := s.db.QueryContext(ctx, s.q(
		`SELECT collection, id, revision, deleted_at
		 FROM fastygo_tombstones WHERE dataset_id = ? AND revision > ? ORDER BY revision ASC, collection ASC, id ASC`,
	), datasetID, sinceRevision)
	if err != nil {
		return domain.Snapshot{}, err
	}
	defer tRows.Close()
	for tRows.Next() {
		var tb domain.Tombstone
		var deletedStr string
		if err := tRows.Scan(&tb.Collection, &tb.ID, &tb.Revision, &deletedStr); err != nil {
			return domain.Snapshot{}, err
		}
		tb.DeletedAt = parseTime(deletedStr)
		snap.Tombstones = append(snap.Tombstones, tb)
	}
	return snap, tRows.Err()
}

func (s *Store) ApplySnapshot(ctx context.Context, snap domain.Snapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var currentFP string
	var currentRev int64
	err = tx.QueryRowContext(ctx, s.q(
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

	for col, list := range snap.Collections {
		for _, rec := range list {
			dataBytes, err := json.Marshal(rec.Data)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, s.q(s.dialect.UpsertRecordSQL()),
				snap.DatasetID, col, rec.ID, rec.Version, rec.Revision, string(dataBytes), formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt),
			); err != nil {
				return err
			}
		}
	}

	for _, tb := range snap.Tombstones {
		if _, err := tx.ExecContext(ctx, s.q(
			`DELETE FROM fastygo_records WHERE dataset_id = ? AND collection = ? AND id = ?`,
		), snap.DatasetID, tb.Collection, tb.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, s.q(s.dialect.UpsertTombstoneSQL()),
			snap.DatasetID, tb.Collection, tb.ID, tb.Revision, formatTime(tb.DeletedAt),
		); err != nil {
			return err
		}
	}

	nextRev := currentRev
	if snap.Revision > nextRev {
		nextRev = snap.Revision
	}
	if _, err := tx.ExecContext(ctx, s.q(
		`UPDATE fastygo_datasets SET entity_fingerprint = ?, revision = ?, updated_at = ? WHERE id = ?`,
	), snap.EntityFingerprint, nextRev, formatTime(time.Now().UTC()), snap.DatasetID); err != nil {
		return err
	}

	return tx.Commit()
}

// --- MediaStore ---

func (s *Store) PutBlob(ctx context.Context, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	_, err := s.db.ExecContext(ctx, s.q(s.dialect.UpsertMediaBlobSQL()), digest, data, formatTime(time.Now().UTC()))
	return digest, err
}

func (s *Store) GetBlob(ctx context.Context, digest string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, s.q(`SELECT data FROM fastygo_media_blobs WHERE digest = ?`), digest).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: blob %q", domain.ErrNotFound, digest)
	}
	return data, err
}

// --- JobQueue ---

func (s *Store) Enqueue(ctx context.Context, job domain.Job) error {
	if err := job.Validate(); err != nil {
		return err
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, s.q(
		`INSERT INTO fastygo_jobs (id, dataset_id, topic, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`,
	), job.ID, job.DatasetID, job.Topic, string(job.Payload), formatTime(job.CreatedAt))
	return err
}

func (s *Store) Dequeue(ctx context.Context) (domain.Job, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Job{}, false, err
	}
	defer tx.Rollback()

	var seq int64
	var job domain.Job
	var payloadStr, createdStr string
	err = tx.QueryRowContext(ctx, s.q(
		`SELECT seq, id, dataset_id, topic, payload_json, created_at FROM fastygo_jobs ORDER BY seq ASC LIMIT 1`,
	)).Scan(&seq, &job.ID, &job.DatasetID, &job.Topic, &payloadStr, &createdStr)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Job{}, false, nil
	}
	if err != nil {
		return domain.Job{}, false, err
	}
	if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM fastygo_jobs WHERE seq = ?`), seq); err != nil {
		return domain.Job{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Job{}, false, err
	}
	if payloadStr != "" {
		job.Payload = json.RawMessage(payloadStr)
	}
	job.CreatedAt = parseTime(createdStr)
	return job, true, nil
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

func bumpDatasetRevisionTx(ctx context.Context, tx *sql.Tx, d Dialect, datasetID string) (int64, error) {
	var rev int64
	err := tx.QueryRowContext(ctx, Rebind(`SELECT revision FROM fastygo_datasets WHERE id = ?`, d), datasetID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: dataset %q", domain.ErrNotFound, datasetID)
	}
	if err != nil {
		return 0, err
	}
	rev++
	if _, err := tx.ExecContext(ctx, Rebind(`UPDATE fastygo_datasets SET revision = ?, updated_at = ? WHERE id = ?`, d),
		rev, formatTime(time.Now().UTC()), datasetID,
	); err != nil {
		return 0, err
	}
	return rev, nil
}

func (s *Store) ListBlobs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT digest FROM fastygo_media_blobs ORDER BY digest ASC`))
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

func (s *Store) ExportIdempotency(ctx context.Context, datasetID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, s.q(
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

func (s *Store) ImportIdempotency(ctx context.Context, datasetID string, entries map[string]string) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range entries {
		if _, err := tx.ExecContext(ctx, s.q(s.dialect.InsertIdempotencyIgnoreSQL()), datasetID, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListJobs(ctx context.Context) ([]domain.Job, error) {
	rows, err := s.db.QueryContext(ctx, s.q(
		`SELECT id, dataset_id, topic, payload_json, created_at FROM fastygo_jobs ORDER BY seq ASC`,
	))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Job, 0)
	for rows.Next() {
		var job domain.Job
		var payloadStr, createdStr string
		if err := rows.Scan(&job.ID, &job.DatasetID, &job.Topic, &payloadStr, &createdStr); err != nil {
			return nil, err
		}
		if payloadStr != "" {
			job.Payload = json.RawMessage(payloadStr)
		}
		job.CreatedAt = parseTime(createdStr)
		out = append(out, job)
	}
	return out, rows.Err()
}
