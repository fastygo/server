package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/fastygo/server/pkg/domain"
)

// Store is a thread-safe in-memory implementation of all core server persistence ports.
type Store struct {
	mu          sync.RWMutex
	datasets    map[string]domain.Dataset
	records     map[string]map[string]map[string]domain.Record // dataset -> collection -> id
	tombstones  map[string][]domain.Tombstone                  // dataset -> tombstones
	idempotency map[string]map[string]string                   // dataset -> key -> recordID
	blobs       map[string][]byte
	jobs        []domain.Job
}

func NewStore() *Store {
	return &Store{
		datasets:    make(map[string]domain.Dataset),
		records:     make(map[string]map[string]map[string]domain.Record),
		tombstones:  make(map[string][]domain.Tombstone),
		idempotency: make(map[string]map[string]string),
		blobs:       make(map[string][]byte),
	}
}

func (s *Store) ListDatasets(_ context.Context) ([]domain.Dataset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Dataset, 0, len(s.datasets))
	for _, ds := range s.datasets {
		out = append(out, ds)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) GetDataset(_ context.Context, id string) (domain.Dataset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ds, ok := s.datasets[id]
	if !ok {
		return domain.Dataset{}, domain.ErrNotFound
	}
	return ds, nil
}

func (s *Store) SaveDataset(_ context.Context, ds domain.Dataset) error {
	if err := ds.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if existing, ok := s.datasets[ds.ID]; ok {
		ds.CreatedAt = existing.CreatedAt
		if ds.Revision < existing.Revision {
			ds.Revision = existing.Revision
		}
	} else {
		ds.CreatedAt = now
	}
	ds.UpdatedAt = now
	s.datasets[ds.ID] = ds
	if _, ok := s.records[ds.ID]; !ok {
		s.records[ds.ID] = make(map[string]map[string]domain.Record)
	}
	return nil
}

func (s *Store) DeleteDataset(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.datasets[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.datasets, id)
	delete(s.records, id)
	delete(s.tombstones, id)
	delete(s.idempotency, id)
	return nil
}

func (s *Store) ListRecords(_ context.Context, datasetID, collection string) ([]domain.Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.datasets[datasetID]; !ok {
		return nil, domain.ErrNotFound
	}
	colMap := s.records[datasetID][collection]
	out := make([]domain.Record, 0, len(colMap))
	for _, r := range colMap {
		out = append(out, cloneRecord(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) GetRecord(_ context.Context, datasetID, collection, id string) (domain.Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	colMap := s.records[datasetID][collection]
	r, ok := colMap[id]
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	return cloneRecord(r), nil
}

func (s *Store) CreateRecord(_ context.Context, rec domain.Record) (domain.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ds, ok := s.datasets[rec.DatasetID]
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	if _, ok := s.records[rec.DatasetID][rec.Collection]; !ok {
		s.records[rec.DatasetID][rec.Collection] = make(map[string]domain.Record)
	}
	if _, exists := s.records[rec.DatasetID][rec.Collection][rec.ID]; exists {
		return domain.Record{}, domain.ErrDuplicate
	}
	now := time.Now().UTC()
	ds.Revision++
	ds.UpdatedAt = now
	s.datasets[rec.DatasetID] = ds

	rec.Version = 1
	rec.Revision = ds.Revision
	rec.CreatedAt = now
	rec.UpdatedAt = now
	if err := rec.Validate(); err != nil {
		return domain.Record{}, err
	}
	s.records[rec.DatasetID][rec.Collection][rec.ID] = cloneRecord(rec)
	return cloneRecord(rec), nil
}

func (s *Store) UpdateRecord(_ context.Context, rec domain.Record, expectedVersion int64) (domain.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ds, ok := s.datasets[rec.DatasetID]
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	colMap := s.records[rec.DatasetID][rec.Collection]
	existing, ok := colMap[rec.ID]
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	if expectedVersion > 0 && existing.Version != expectedVersion {
		return domain.Record{}, fmt.Errorf("%w: expected version %d, actual %d", domain.ErrVersionConflict, expectedVersion, existing.Version)
	}
	now := time.Now().UTC()
	ds.Revision++
	ds.UpdatedAt = now
	s.datasets[rec.DatasetID] = ds

	rec.Version = existing.Version + 1
	rec.Revision = ds.Revision
	rec.CreatedAt = existing.CreatedAt
	rec.UpdatedAt = now
	colMap[rec.ID] = cloneRecord(rec)
	return cloneRecord(rec), nil
}

func (s *Store) DeleteRecord(_ context.Context, datasetID, collection, id string) (domain.Tombstone, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ds, ok := s.datasets[datasetID]
	if !ok {
		return domain.Tombstone{}, domain.ErrNotFound
	}
	colMap := s.records[datasetID][collection]
	if _, exists := colMap[id]; !exists {
		return domain.Tombstone{}, domain.ErrNotFound
	}
	delete(colMap, id)
	now := time.Now().UTC()
	ds.Revision++
	ds.UpdatedAt = now
	s.datasets[datasetID] = ds

	tb := domain.Tombstone{
		Collection: collection,
		ID:         id,
		DeletedAt:  now,
		Revision:   ds.Revision,
	}
	s.tombstones[datasetID] = append(s.tombstones[datasetID], tb)
	return tb, nil
}

func (s *Store) RecordIdempotency(_ context.Context, datasetID, key, recordID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.idempotency[datasetID]; !ok {
		s.idempotency[datasetID] = make(map[string]string)
	}
	if existing, ok := s.idempotency[datasetID][key]; ok {
		return existing, true, nil
	}
	s.idempotency[datasetID][key] = recordID
	return recordID, false, nil
}

func (s *Store) ExportSnapshot(_ context.Context, datasetID string, sinceRevision int64) (domain.Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ds, ok := s.datasets[datasetID]
	if !ok {
		return domain.Snapshot{}, domain.ErrNotFound
	}
	cols := make(map[string][]domain.Record)
	for colName, colMap := range s.records[datasetID] {
		for _, r := range colMap {
			if r.Revision > sinceRevision {
				cols[colName] = append(cols[colName], cloneRecord(r))
			}
		}
		sort.Slice(cols[colName], func(i, j int) bool { return cols[colName][i].ID < cols[colName][j].ID })
	}
	var tbs []domain.Tombstone
	for _, tb := range s.tombstones[datasetID] {
		if tb.Revision > sinceRevision {
			tbs = append(tbs, tb)
		}
	}
	return domain.Snapshot{
		SchemaVersion:     domain.SnapshotSchemaVersion,
		DatasetID:         ds.ID,
		EntityFingerprint: ds.EntityFingerprint,
		ExportedAt:        time.Now().UTC(),
		Revision:          ds.Revision,
		Collections:       cols,
		Tombstones:        tbs,
	}, nil
}

func (s *Store) ApplySnapshot(_ context.Context, snap domain.Snapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ds, ok := s.datasets[snap.DatasetID]
	if !ok {
		return domain.ErrNotFound
	}
	if ds.EntityFingerprint != "" && ds.EntityFingerprint != snap.EntityFingerprint {
		return fmt.Errorf("%w: dataset=%q snapshot=%q", domain.ErrFingerprintMismatch, ds.EntityFingerprint, snap.EntityFingerprint)
	}
	// Stage changes atomically before mutating live maps.
	nextCols := make(map[string]map[string]domain.Record, len(s.records[snap.DatasetID]))
	for colName, colMap := range s.records[snap.DatasetID] {
		cp := make(map[string]domain.Record, len(colMap))
		for id, r := range colMap {
			cp[id] = cloneRecord(r)
		}
		nextCols[colName] = cp
	}
	for colName, rows := range snap.Collections {
		if _, ok := nextCols[colName]; !ok {
			nextCols[colName] = make(map[string]domain.Record)
		}
		for _, r := range rows {
			if existing, exists := nextCols[colName][r.ID]; exists && r.Version < existing.Version {
				return fmt.Errorf("%w: snapshot record %s/%s version %d < local %d", domain.ErrVersionConflict, colName, r.ID, r.Version, existing.Version)
			}
			nextCols[colName][r.ID] = cloneRecord(r)
		}
	}
	nextTbs := append([]domain.Tombstone(nil), s.tombstones[snap.DatasetID]...)
	for _, tb := range snap.Tombstones {
		if colMap, ok := nextCols[tb.Collection]; ok {
			delete(colMap, tb.ID)
		}
		nextTbs = append(nextTbs, tb)
	}
	if snap.Revision > ds.Revision {
		ds.Revision = snap.Revision
	}
	ds.UpdatedAt = time.Now().UTC()
	s.datasets[snap.DatasetID] = ds
	s.records[snap.DatasetID] = nextCols
	s.tombstones[snap.DatasetID] = nextTbs
	return nil
}

func (s *Store) PutBlob(_ context.Context, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	s.blobs[digest] = cp
	return digest, nil
}

func (s *Store) GetBlob(_ context.Context, digest string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.blobs[digest]
	if !ok {
		return nil, domain.ErrNotFound
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

func (s *Store) Enqueue(_ context.Context, job domain.Job) error {
	if err := job.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, job)
	return nil
}

func (s *Store) Dequeue(_ context.Context) (domain.Job, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) == 0 {
		return domain.Job{}, false, nil
	}
	job := s.jobs[0]
	s.jobs = s.jobs[1:]
	return job, true, nil
}

func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.jobs)
}

func cloneRecord(r domain.Record) domain.Record {
	cp := r
	if r.Data != nil {
		cp.Data = make(map[string]any, len(r.Data))
		for k, v := range r.Data {
			cp.Data[k] = v
		}
	}
	return cp
}

func (s *Store) Close() error { return nil }

func (s *Store) ListBlobs(_ context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.blobs))
	for d := range s.blobs {
		out = append(out, d)
	}
	sort.Strings(out)
	return out, nil
}

func (s *Store) ExportIdempotency(_ context.Context, datasetID string) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]string)
	for k, v := range s.idempotency[datasetID] {
		out[k] = v
	}
	return out, nil
}

func (s *Store) ImportIdempotency(_ context.Context, datasetID string, entries map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.idempotency[datasetID]; !ok {
		s.idempotency[datasetID] = make(map[string]string)
	}
	for k, v := range entries {
		if _, exists := s.idempotency[datasetID][k]; !exists {
			s.idempotency[datasetID][k] = v
		}
	}
	return nil
}

func (s *Store) ListJobs(_ context.Context) ([]domain.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Job, len(s.jobs))
	copy(out, s.jobs)
	return out, nil
}
