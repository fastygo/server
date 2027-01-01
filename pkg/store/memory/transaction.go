package memory

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/fastygo/server/pkg/domain"
)

type memoryTxKey struct{}

type memoryTx struct {
	owner  *Store
	mu     sync.Mutex
	active bool
}

func (s *Store) inTx(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	tx, ok := ctx.Value(memoryTxKey{}).(*memoryTx)
	if !ok || tx.owner != s {
		return false
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.active
}

func (s *Store) enter(ctx context.Context) func() {
	if s.inTx(ctx) {
		return func() {}
	}
	s.txMu.Lock()
	return s.txMu.Unlock
}

type memoryState struct {
	datasets    map[string]domain.Dataset
	records     map[string]map[string]map[string]domain.Record
	tombstones  map[string][]domain.Tombstone
	idempotency map[string]map[string]string
	blobs       map[string][]byte
	jobs        []queuedJob
	indexDefs   indexSet
	conflicts   map[string]map[string]domain.SyncConflict
	tombData    map[string]map[[2]string]map[string]any
}

func (s *Store) saveState() memoryState {
	st := memoryState{
		datasets:    maps.Clone(s.datasets),
		records:     make(map[string]map[string]map[string]domain.Record, len(s.records)),
		tombstones:  make(map[string][]domain.Tombstone, len(s.tombstones)),
		idempotency: make(map[string]map[string]string, len(s.idempotency)),
		blobs:       maps.Clone(s.blobs),
		jobs:        slices.Clone(s.jobs),
		indexDefs:   s.indexDefs.clone(),
		conflicts:   cloneConflicts(s.conflicts),
		tombData:    cloneTombData(s.tombData),
	}
	for id, cols := range s.records {
		cp := make(map[string]map[string]domain.Record, len(cols))
		for name, rows := range cols {
			cp[name] = maps.Clone(rows)
		}
		st.records[id] = cp
	}
	for id, tbs := range s.tombstones {
		st.tombstones[id] = slices.Clone(tbs)
	}
	for id, entries := range s.idempotency {
		st.idempotency[id] = maps.Clone(entries)
	}
	return st
}

// WithinTx isolates a transaction from concurrent operations and rolls back on failure.
func (s *Store) WithinTx(ctx context.Context, fn func(context.Context) error) (err error) {
	if s.inTx(ctx) {
		return fn(ctx)
	}
	s.txMu.Lock()
	defer s.txMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	before := s.saveState()
	tx := &memoryTx{owner: s, active: true}
	committed := false
	defer func() {
		tx.mu.Lock()
		tx.active = false
		tx.mu.Unlock()
		if !committed {
			s.datasets = before.datasets
			s.records = before.records
			s.tombstones = before.tombstones
			s.idempotency = before.idempotency
			s.blobs = before.blobs
			s.jobs = before.jobs
			s.indexDefs = before.indexDefs
			s.conflicts = before.conflicts
			s.tombData = before.tombData
		}
	}()
	if err := fn(context.WithValue(ctx, memoryTxKey{}, tx)); err != nil {
		return err
	}
	committed = true
	return nil
}
