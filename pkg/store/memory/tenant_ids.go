package memory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

// Record IDs are unique per tenant. The map key is a storage key: the public ID
// for the first record that uses it, and a generated key for another tenant's
// record with the same public ID.

// findKey returns the storage key of the live record with public ID id visible in ctx.
func (s *Store) findKey(ctx context.Context, datasetID, collection, id string) (string, bool, error) {
	var keys []string
	for k, r := range s.records[datasetID][collection] {
		if r.ID == id {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "", false, nil
	}
	if _, scoped := domain.TenantScopeFrom(ctx); scoped {
		for _, k := range keys {
			if domain.InTenant(ctx, datasetID, collection, s.records[datasetID][collection][k].Data) {
				return k, true, nil
			}
		}
		return "", false, nil
	}
	if len(keys) == 1 {
		return keys[0], true, nil
	}
	return "", false, fmt.Errorf("%w: record id %q exists in several tenants; use a tenant-scoped principal", domain.ErrValidation, id)
}

// sameTenant reports whether two record bodies belong to the same tenant.
// Without tenant information IDs stay unique across the collection.
func sameTenant(ctx context.Context, datasetID, collection string, a, b map[string]any) bool {
	if scope, ok := domain.TenantScopeFrom(ctx); ok {
		field := scope.FieldFor(datasetID, collection)
		if field == "" {
			return true
		}
		av, aok := domain.IndexValue(a[field])
		bv, bok := domain.IndexValue(b[field])
		return aok == bok && av == bv
	}
	for _, field := range []string{domain.DefaultTenantField} {
		av, aok := domain.IndexValue(a[field])
		bv, bok := domain.IndexValue(b[field])
		if aok && bok && av != bv {
			return false
		}
	}
	return true
}

func (s *Store) newKey(datasetID, collection, id string) string {
	if _, ok := s.records[datasetID][collection][id]; !ok {
		return id
	}
	for {
		var b [12]byte
		_, _ = rand.Read(b[:])
		if k := "~" + hex.EncodeToString(b[:]); true {
			if _, ok := s.records[datasetID][collection][k]; !ok {
				return k
			}
		}
	}
}

// tombSameTenant reports whether a tombstone belongs to the tenant of data.
func (s *Store) tombSameTenant(ctx context.Context, datasetID string, tb domain.Tombstone, data map[string]any) bool {
	body := s.tombData[datasetID][[2]string{tb.Collection, tb.ID}]
	if body == nil {
		return true
	}
	return sameTenant(ctx, datasetID, tb.Collection, body, data)
}

// keyForData returns the storage key of the live record with rec.ID owned by the
// same tenant as rec.Data.
func (s *Store) keyForData(ctx context.Context, ds string, rec domain.Record, cols map[string]map[string]domain.Record) (string, bool) {
	var keys []string
	for k, r := range cols[rec.Collection] {
		if r.ID == rec.ID {
			keys = append(keys, k)
		}
	}
	if scope, ok := domain.TenantScopeFrom(ctx); ok && scope.FieldFor(ds, rec.Collection) != "" {
		for _, k := range keys {
			if domain.InTenant(ctx, ds, rec.Collection, cols[rec.Collection][k].Data) {
				return k, true
			}
		}
		return "", false
	}
	for _, k := range keys {
		if sameTenant(ctx, ds, rec.Collection, cols[rec.Collection][k].Data, rec.Data) {
			return k, true
		}
	}
	return "", false
}

func (s *Store) newKeyIn(datasetID, collection, id string, cols map[string]map[string]domain.Record) string {
	if _, ok := cols[collection][id]; !ok {
		return id
	}
	for {
		var b [12]byte
		_, _ = rand.Read(b[:])
		if k := "~" + hex.EncodeToString(b[:]); true {
			if _, ok := cols[collection][k]; !ok {
				return k
			}
		}
	}
}
