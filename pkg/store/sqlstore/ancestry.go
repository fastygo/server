package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/fastygo/server/pkg/domain"
)

func (s *Store) getAncestry(ctx context.Context, datasetID, collection, id string) (*domain.Ancestry, error) {
	var raw string
	err := s.conn(ctx).QueryRowContext(ctx, s.q(`SELECT ancestry_json FROM fastygo_record_ancestry WHERE dataset_id = ? AND collection = ? AND id = ?`),
		datasetID, collection, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a domain.Ancestry
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// putAncestry replaces the ancestry of a record or tombstone; revision mirrors its owner's revision.
func (s *Store) putAncestry(ctx context.Context, datasetID, collection, id string, revision int64, a *domain.Ancestry) error {
	ex := s.conn(ctx)
	if _, err := ex.ExecContext(ctx, s.q(`DELETE FROM fastygo_record_ancestry WHERE dataset_id = ? AND collection = ? AND id = ?`), datasetID, collection, id); err != nil {
		return err
	}
	if a == nil {
		return nil
	}
	raw, _ := json.Marshal(a)
	_, err := ex.ExecContext(ctx, s.q(`INSERT INTO fastygo_record_ancestry (dataset_id, collection, id, revision, ancestry_json) VALUES (?, ?, ?, ?, ?)`),
		datasetID, collection, id, revision, string(raw))
	return err
}

func (s *Store) withAncestry(ctx context.Context, rec domain.Record) (domain.Record, error) {
	sid, err := s.storageIDOf(ctx, rec)
	if err != nil {
		return rec, err
	}
	return s.withAncestrySID(ctx, rec, sid)
}

func (s *Store) withAncestrySID(ctx context.Context, rec domain.Record, sid string) (domain.Record, error) {
	a, err := s.getAncestry(ctx, rec.DatasetID, rec.Collection, sid)
	rec.Ancestry = a
	return rec, err
}

// attachAncestry adds stored ancestry to every record and tombstone of an exported snapshot.
func (s *Store) attachAncestry(ctx context.Context, snap *domain.Snapshot, since int64) error {
	if len(snap.Collections) == 0 && len(snap.Tombstones) == 0 {
		return nil
	}
	type owner struct {
		publicID  string
		tenantKey string
	}
	owners := map[[2]string]owner{}
	for _, table := range []string{"fastygo_records", "fastygo_tombstones"} {
		orows, err := s.conn(ctx).QueryContext(ctx, s.q(`SELECT collection, id, COALESCE(public_id, id), tenant_key FROM `+table+` WHERE dataset_id = ?`), snap.DatasetID)
		if err != nil {
			return err
		}
		for orows.Next() {
			var col, id, pub, key string
			if err := orows.Scan(&col, &id, &pub, &key); err != nil {
				orows.Close()
				return err
			}
			owners[[2]string{col, id}] = owner{pub, key}
		}
		err = orows.Err()
		orows.Close()
		if err != nil {
			return err
		}
	}
	rows, err := s.conn(ctx).QueryContext(ctx, s.q(`SELECT collection, id, ancestry_json FROM fastygo_record_ancestry WHERE dataset_id = ? AND revision > ?`),
		snap.DatasetID, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := map[[3]string]*domain.Ancestry{}
	for rows.Next() {
		var col, id, raw string
		if err := rows.Scan(&col, &id, &raw); err != nil {
			return err
		}
		var a domain.Ancestry
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return err
		}
		pub := id
		if o, ok := owners[[2]string{col, id}]; ok {
			pub = o.publicID
		}
		found[[3]string{col, id, pub}] = &a
	}
	keyOf := func(col string, data map[string]any) string {
		field, _, _ := s.tenantFieldFor(ctx, snap.DatasetID, col)
		return tenantKeyOf(field, data)
	}
	lookup := func(col, publicID, key string) *domain.Ancestry {
		var match *domain.Ancestry
		n := 0
		for k, a := range found {
			if k[0] != col || k[2] != publicID {
				continue
			}
			n++
			match = a
			if o, ok := owners[[2]string{col, k[1]}]; ok && o.tenantKey == key {
				return a
			}
		}
		if n == 1 {
			return match
		}
		return nil
	}
	for col, list := range snap.Collections {
		for i := range list {
			list[i].Ancestry = lookup(col, list[i].ID, keyOf(col, list[i].Data))
		}
	}
	for i := range snap.Tombstones {
		tb := &snap.Tombstones[i]
		data, _ := s.tombstoneDataPublic(ctx, snap.DatasetID, tb.Collection, tb.ID)
		tb.Ancestry = lookup(tb.Collection, tb.ID, keyOf(tb.Collection, data))
	}
	return rows.Err()
}
