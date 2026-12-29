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
	a, err := s.getAncestry(ctx, rec.DatasetID, rec.Collection, rec.ID)
	rec.Ancestry = a
	return rec, err
}

// attachAncestry adds stored ancestry to every record and tombstone of an exported snapshot.
func (s *Store) attachAncestry(ctx context.Context, snap *domain.Snapshot, since int64) error {
	if len(snap.Collections) == 0 && len(snap.Tombstones) == 0 {
		return nil
	}
	rows, err := s.conn(ctx).QueryContext(ctx, s.q(`SELECT collection, id, ancestry_json FROM fastygo_record_ancestry WHERE dataset_id = ? AND revision > ?`),
		snap.DatasetID, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := map[[2]string]*domain.Ancestry{}
	for rows.Next() {
		var col, id, raw string
		if err := rows.Scan(&col, &id, &raw); err != nil {
			return err
		}
		var a domain.Ancestry
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return err
		}
		found[[2]string{col, id}] = &a
	}
	for col, list := range snap.Collections {
		for i := range list {
			list[i].Ancestry = found[[2]string{col, list[i].ID}]
		}
	}
	for i := range snap.Tombstones {
		tb := &snap.Tombstones[i]
		tb.Ancestry = found[[2]string{tb.Collection, tb.ID}]
	}
	return rows.Err()
}
