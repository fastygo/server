package memory

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fastygo/server/pkg/domain"
)

// Store is a thread-safe in-memory implementation of all core server persistence ports.
type Store struct {
	txMu        sync.Mutex
	mu          sync.RWMutex
	datasets    map[string]domain.Dataset
	records     map[string]map[string]map[string]domain.Record // dataset -> collection -> id
	tombstones  map[string][]domain.Tombstone                  // dataset -> tombstones
	idempotency map[string]map[string]string                   // dataset -> key -> recordID
	blobs       map[string][]byte
	jobs        []queuedJob
	indexDefs   indexSet
	maxBlob     atomic.Int64
	conflicts   map[string]map[string]domain.SyncConflict // dataset -> collection/id
	tombData    map[string]map[[2]string]map[string]any   // dataset -> collection/id -> deleted body
}

func NewStore() *Store {
	return &Store{
		datasets:    make(map[string]domain.Dataset),
		records:     make(map[string]map[string]map[string]domain.Record),
		tombstones:  make(map[string][]domain.Tombstone),
		idempotency: make(map[string]map[string]string),
		blobs:       make(map[string][]byte),
		indexDefs:   make(indexSet),
		conflicts:   make(map[string]map[string]domain.SyncConflict),
		tombData:    make(map[string]map[[2]string]map[string]any),
	}
}

func (s *Store) ListDatasets(ctx context.Context) ([]domain.Dataset, error) {
	release := s.enter(ctx)
	defer release()

	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Dataset, 0, len(s.datasets))
	for _, ds := range s.datasets {
		out = append(out, ds)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) GetDataset(ctx context.Context, id string) (domain.Dataset, error) {
	release := s.enter(ctx)
	defer release()

	s.mu.RLock()
	defer s.mu.RUnlock()
	ds, ok := s.datasets[id]
	if !ok {
		return domain.Dataset{}, domain.ErrNotFound
	}
	return ds, nil
}

func (s *Store) SaveDataset(ctx context.Context, ds domain.Dataset) error {
	release := s.enter(ctx)
	defer release()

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
		if ds.Bindings == nil {
			ds.Bindings = existing.Bindings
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

func (s *Store) DeleteDataset(ctx context.Context, id string) error {
	release := s.enter(ctx)
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.datasets[id]; !ok {
		return domain.ErrNotFound
	}
	delete(s.datasets, id)
	delete(s.records, id)
	delete(s.tombstones, id)
	delete(s.idempotency, id)
	delete(s.indexDefs, id)
	delete(s.conflicts, id)
	delete(s.tombData, id)
	return nil
}

func (s *Store) ListRecords(ctx context.Context, datasetID, collection string) ([]domain.Record, error) {
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return nil, err
	}
	release := s.enter(ctx)
	defer release()

	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.datasets[datasetID]; !ok {
		return nil, domain.ErrNotFound
	}
	colMap := s.records[datasetID][collection]
	out := make([]domain.Record, 0, len(colMap))
	for _, r := range colMap {
		if domain.InTenant(ctx, datasetID, collection, r.Data) {
			out = append(out, cloneRecord(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) GetRecord(ctx context.Context, datasetID, collection, id string) (domain.Record, error) {
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Record{}, err
	}
	release := s.enter(ctx)
	defer release()

	s.mu.RLock()
	defer s.mu.RUnlock()
	key, ok, err := s.findKey(ctx, datasetID, collection, id)
	if err != nil {
		return domain.Record{}, err
	}
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	return cloneRecord(s.records[datasetID][collection][key]), nil
}

func (s *Store) CreateRecord(ctx context.Context, rec domain.Record) (domain.Record, error) {
	if err := domain.CheckDataDepth(rec.Data); err != nil {
		return domain.Record{}, err
	}
	if err := domain.CheckTenantCollection(ctx, rec.DatasetID, rec.Collection); err != nil {
		return domain.Record{}, err
	}
	release := s.enter(ctx)
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()
	ds, ok := s.datasets[rec.DatasetID]
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	if _, ok := s.records[rec.DatasetID][rec.Collection]; !ok {
		s.records[rec.DatasetID][rec.Collection] = make(map[string]domain.Record)
	}
	var err error
	if rec.Data, err = domain.StampTenant(ctx, rec.DatasetID, rec.Collection, rec.Data); err != nil {
		return domain.Record{}, err
	}
	for _, existing := range s.records[rec.DatasetID][rec.Collection] {
		if existing.ID == rec.ID && sameTenant(ctx, rec.DatasetID, rec.Collection, existing.Data, rec.Data) {
			return domain.Record{}, domain.ErrDuplicate
		}
	}
	if err := s.checkRecordUnique(rec); err != nil {
		return domain.Record{}, err
	}
	now := time.Now().UTC()
	ds.Revision++
	ds.UpdatedAt = now
	s.datasets[rec.DatasetID] = ds

	rec.Version = 1
	rec.Ancestry = nil
	for _, tb := range s.tombstones[rec.DatasetID] {
		if tb.Collection == rec.Collection && tb.ID == rec.ID && s.tombSameTenant(ctx, rec.DatasetID, tb, rec.Data) {
			rec.Version = tb.NextVersion()
			rec.Ancestry = domain.RecreatedAncestry(tb, rec.Version)
		}
	}
	rec.Revision = ds.Revision
	rec.CreatedAt = now
	rec.UpdatedAt = now
	if err := rec.Validate(); err != nil {
		return domain.Record{}, err
	}
	s.records[rec.DatasetID][rec.Collection][s.newKey(rec.DatasetID, rec.Collection, rec.ID)] = storeRecord(rec)
	kept := make([]domain.Tombstone, 0, len(s.tombstones[rec.DatasetID]))
	for _, tb := range s.tombstones[rec.DatasetID] {
		if tb.Collection == rec.Collection && tb.ID == rec.ID && s.tombSameTenant(ctx, rec.DatasetID, tb, rec.Data) {
			continue
		}
		kept = append(kept, tb)
	}
	if len(kept) == 0 {
		delete(s.tombstones, rec.DatasetID)
	} else {
		s.tombstones[rec.DatasetID] = kept
	}
	return cloneRecord(rec), nil
}

func (s *Store) UpdateRecord(ctx context.Context, rec domain.Record, expectedVersion int64) (domain.Record, error) {
	if err := domain.CheckDataDepth(rec.Data); err != nil {
		return domain.Record{}, err
	}
	if err := domain.CheckTenantCollection(ctx, rec.DatasetID, rec.Collection); err != nil {
		return domain.Record{}, err
	}
	release := s.enter(ctx)
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()
	ds, ok := s.datasets[rec.DatasetID]
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	colMap := s.records[rec.DatasetID][rec.Collection]
	key, ok, ferr := s.findKey(ctx, rec.DatasetID, rec.Collection, rec.ID)
	if ferr != nil {
		return domain.Record{}, ferr
	}
	if !ok {
		return domain.Record{}, domain.ErrNotFound
	}
	existing := colMap[key]
	if scope, scoped := domain.TenantScopeFrom(ctx); scoped {
		field := scope.FieldFor(rec.DatasetID, rec.Collection)
		if field != "" && fmt.Sprint(rec.Data[field]) != fmt.Sprint(existing.Data[field]) {
			return domain.Record{}, fmt.Errorf("%w: tenant field %q cannot be changed", domain.ErrValidation, field)
		}
	}
	if existing.Version != expectedVersion {
		return domain.Record{}, fmt.Errorf("%w: expected version %d, actual %d", domain.ErrVersionConflict, expectedVersion, existing.Version)
	}
	if err := s.checkRecordUnique(rec); err != nil {
		return domain.Record{}, err
	}
	now := time.Now().UTC()
	ds.Revision++
	ds.UpdatedAt = now
	s.datasets[rec.DatasetID] = ds

	rec.Version = existing.Version + 1
	rec.Revision = ds.Revision
	rec.CreatedAt = existing.CreatedAt
	rec.UpdatedAt = now
	rec.Ancestry = domain.NextAncestry(existing, rec)
	colMap[key] = storeRecord(rec)
	return cloneRecord(rec), nil
}

func (s *Store) DeleteRecord(ctx context.Context, datasetID, collection, id string) (domain.Tombstone, error) {
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Tombstone{}, err
	}
	release := s.enter(ctx)
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()
	ds, ok := s.datasets[datasetID]
	if !ok {
		return domain.Tombstone{}, domain.ErrNotFound
	}
	colMap := s.records[datasetID][collection]
	key, exists, ferr := s.findKey(ctx, datasetID, collection, id)
	if ferr != nil {
		return domain.Tombstone{}, ferr
	}
	if !exists {
		return domain.Tombstone{}, domain.ErrNotFound
	}
	existing := colMap[key]
	delete(colMap, key)
	now := time.Now().UTC()
	ds.Revision++
	ds.UpdatedAt = now
	s.datasets[datasetID] = ds

	tb := domain.Tombstone{
		Collection: collection,
		ID:         id,
		DeletedAt:  now,
		Revision:   ds.Revision,
		Version:    existing.Version,
	}
	stored := tb
	stored.Ancestry = domain.DeletedAncestry(existing)
	s.tombstones[datasetID] = append(s.tombstones[datasetID], stored)
	s.putTombData(datasetID, collection, id, existing.Data)
	return tb, nil
}

func (s *Store) RecordIdempotency(ctx context.Context, datasetID, key, recordID string) (string, bool, error) {
	release := s.enter(ctx)
	defer release()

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

func (s *Store) ExportSnapshot(ctx context.Context, datasetID string, sinceRevision int64) (domain.Snapshot, error) {
	release := s.enter(ctx)
	defer release()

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
				cols[colName] = append(cols[colName], storeRecord(r))
			}
		}
		sort.Slice(cols[colName], func(i, j int) bool { return cols[colName][i].ID < cols[colName][j].ID })
	}
	var tbs []domain.Tombstone
	for _, tb := range s.tombstones[datasetID] {
		if tb.Revision > sinceRevision {
			tb.Ancestry = tb.Ancestry.Clone()
			tbs = append(tbs, tb)
		}
	}
	snap := domain.Snapshot{
		SchemaVersion:     domain.SnapshotSchemaVersion,
		DatasetID:         ds.ID,
		EntityFingerprint: ds.EntityFingerprint,
		ExportedAt:        time.Now().UTC(),
		Revision:          ds.Revision,
		Collections:       cols,
		Tombstones:        tbs,
	}
	if err := s.filterSnapshotForTenant(ctx, &snap); err != nil {
		return domain.Snapshot{}, err
	}
	return snap, nil
}

func (s *Store) ApplySnapshot(ctx context.Context, snap domain.Snapshot) error {
	release := s.enter(ctx)
	defer release()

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
	if err := s.guardTenantSnapshot(ctx, &snap); err != nil {
		return err
	}
	// Stage changes atomically before mutating live maps.
	nextCols := make(map[string]map[string]domain.Record, len(s.records[snap.DatasetID]))
	for colName, colMap := range s.records[snap.DatasetID] {
		cp := make(map[string]domain.Record, len(colMap))
		for id, r := range colMap {
			cp[id] = storeRecord(r)
		}
		nextCols[colName] = cp
	}
	nextTbs := append([]domain.Tombstone(nil), s.tombstones[snap.DatasetID]...)
	var conflicts []domain.SyncConflict
	mode := domain.SyncModeOf(ctx)
	cursor := domain.NewImportCursor(ctx, ds.Revision, snap)
	for _, colName := range snap.CollectionNames() {
		rows := snap.Collections[colName]
		if _, ok := nextCols[colName]; !ok {
			nextCols[colName] = make(map[string]domain.Record)
		}
		for _, r := range rows {
			r.Ancestry = r.Ancestry.Normalize()
			key, exists := s.keyForData(ctx, snap.DatasetID, r, nextCols)
			if existing := nextCols[colName][key]; exists {
				merged, decision, err := domain.MergeRecord(existing, r, mode)
				if err != nil {
					return err
				}
				if decision == domain.MergeConflict {
					conflicts = append(conflicts, domain.NewSyncConflict(storeRecord(existing), storeRecord(r)))
				}
				if decision != domain.MergeApply {
					continue
				}
				r = merged
			}
			deletedLater := false
			kept := nextTbs[:0:0]
			for _, tb := range nextTbs {
				if tb.Collection == colName && tb.ID == r.ID && s.tombSameTenant(ctx, snap.DatasetID, tb, r.Data) {
					if tb.Supersedes(r) {
						deletedLater = true
					} else {
						continue
					}
				}
				kept = append(kept, tb)
			}
			nextTbs = kept
			if deletedLater {
				return fmt.Errorf("%w: snapshot record %s/%s was deleted later", domain.ErrVersionConflict, colName, r.ID)
			}
			r.Revision = cursor.Next(r.Revision)
			if !exists {
				key = s.newKeyIn(snap.DatasetID, colName, r.ID, nextCols)
			}
			nextCols[colName][key] = storeRecord(r)
		}
	}
	nextTombData := map[[2]string]map[string]any{}
	for k, v := range s.tombData[snap.DatasetID] {
		nextTombData[k] = v
	}
	for _, tb := range snap.Tombstones {
		tb.Ancestry = tb.Ancestry.Normalize()
		key := [2]string{tb.Collection, tb.ID}
		var body map[string]any
		if tenantScoped(ctx) {
			body, _ = domain.StampTenant(ctx, snap.DatasetID, tb.Collection, nil)
		}
		recKey := ""
		if colMap, ok := nextCols[tb.Collection]; ok {
			if tenantScoped(ctx) || body != nil {
				probe := domain.Record{ID: tb.ID, Collection: tb.Collection, Data: body}
				recKey, _ = s.keyForData(ctx, snap.DatasetID, probe, nextCols)
			} else {
				for k, r := range colMap {
					if r.ID == tb.ID {
						if recKey != "" {
							return fmt.Errorf("%w: record id %q exists in several tenants", domain.ErrValidation, tb.ID)
						}
						recKey = k
					}
				}
			}
			if existing, exists := colMap[recKey]; exists && recKey != "" {
				body = existing.Data
				nextTombData[key] = cloneData(existing.Data)
				decision := domain.DecideDelete(existing, tb, mode)
				if decision == domain.MergeConflict {
					conflicts = append(conflicts, domain.NewDeleteConflict(storeRecord(existing), tb))
				}
				if decision != domain.MergeApply {
					continue
				}
			}
			if recKey != "" {
				delete(colMap, recKey)
			}
		}
		kept := make([]domain.Tombstone, 0, len(nextTbs)+1)
		newer := false
		for _, existing := range nextTbs {
			if existing.Collection == tb.Collection && existing.ID == tb.ID {
				if existing.NewerThan(tb) || existing.SameDeletion(tb) {
					newer = true
					kept = append(kept, existing)
				}
				continue
			}
			kept = append(kept, existing)
		}
		if !newer {
			tb.Ancestry = tb.Ancestry.Clone()
			tb.Revision = cursor.Next(tb.Revision)
			kept = append(kept, tb)
			if _, had := nextTombData[key]; !had {
				if body, err := domain.StampTenant(ctx, snap.DatasetID, tb.Collection, nil); err == nil && body != nil && tenantScoped(ctx) {
					nextTombData[key] = body
				}
			}
		}
		nextTbs = kept
	}
	if len(conflicts) > 0 {
		// Conflicts outlive the rejected import when this call owns the transaction.
		if !s.inTx(ctx) {
			s.recordConflicts(conflicts)
		}
		return &domain.SyncConflictError{Conflicts: conflicts}
	}
	if err := s.checkAllUnique(snap.DatasetID, nextCols); err != nil {
		return err
	}
	ds.Revision = cursor.Revision()
	ds.UpdatedAt = time.Now().UTC()
	s.datasets[snap.DatasetID] = ds
	s.records[snap.DatasetID] = nextCols
	s.tombstones[snap.DatasetID] = nextTbs
	s.tombData[snap.DatasetID] = nextTombData
	return nil
}

// PutBlob stores data. It is a thin wrapper over PutBlobStream.
func (s *Store) PutBlob(ctx context.Context, data []byte) (string, error) {
	digest, _, err := s.PutBlobStream(ctx, bytes.NewReader(data))
	return digest, err
}

func (s *Store) GetBlob(ctx context.Context, digest string) ([]byte, error) {
	release := s.enter(ctx)
	defer release()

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

func (s *Store) Enqueue(ctx context.Context, job domain.Job) error {
	release := s.enter(ctx)
	defer release()

	if err := job.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if job.IdempotencyKey != "" {
		for _, j := range s.jobs {
			if j.DatasetID == job.DatasetID && j.IdempotencyKey == job.IdempotencyKey {
				return nil
			}
		}
	}
	job.LeaseToken = ""
	s.jobs = append(s.jobs, queuedJob{Job: job})
	return nil
}

func (s *Store) Dequeue(ctx context.Context) (domain.Job, bool, error) {
	release := s.enter(ctx)
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()
	for i, j := range s.jobs {
		if !j.Dead && j.LeaseToken == "" {
			s.jobs = append(s.jobs[:i:i], s.jobs[i+1:]...)
			return j.Job, true, nil
		}
	}
	return domain.Job{}, false, nil
}

// cloneRecord copies r without its sync ancestry.
func cloneRecord(r domain.Record) domain.Record {
	cp := r
	cp.Ancestry = nil
	if r.Data != nil {
		cp.Data = make(map[string]any, len(r.Data))
		for k, v := range r.Data {
			cp.Data[k] = v
		}
	}
	return cp
}

// storeRecord copies r including its sync ancestry.
func storeRecord(r domain.Record) domain.Record {
	cp := cloneRecord(r)
	cp.Ancestry = r.Ancestry.Clone()
	return cp
}

func (s *Store) Close() error { return nil }

func (s *Store) ListBlobs(ctx context.Context) ([]string, error) {
	release := s.enter(ctx)
	defer release()

	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.blobs))
	for d := range s.blobs {
		out = append(out, d)
	}
	sort.Strings(out)
	return out, nil
}

func (s *Store) ExportIdempotency(ctx context.Context, datasetID string) (map[string]string, error) {
	release := s.enter(ctx)
	defer release()

	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]string)
	for k, v := range s.idempotency[datasetID] {
		out[k] = v
	}
	return out, nil
}

func (s *Store) ImportIdempotency(ctx context.Context, datasetID string, entries map[string]string) error {
	release := s.enter(ctx)
	defer release()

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

func (s *Store) ListJobs(ctx context.Context) ([]domain.Job, error) {
	release := s.enter(ctx)
	defer release()

	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Job, len(s.jobs))
	for i, j := range s.jobs {
		out[i] = j.Job
		out[i].LeaseToken = ""
	}
	return out, nil
}

func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.jobs)
}
