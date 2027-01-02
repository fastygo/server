package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// ContentHash is the canonical digest of a record's data, independent of
// Go number types and map ordering.
func (r Record) ContentHash() string {
	data := r.Data
	if data == nil {
		data = map[string]any{}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		if depthErr := CheckDataDepth(data); depthErr != nil {
			raw = []byte(depthErr.Error())
		} else {
			raw = []byte(fmt.Sprintf("%#v", data))
		}
	} else {
		var norm any
		if json.Unmarshal(raw, &norm) == nil {
			raw, _ = json.Marshal(norm)
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// SyncConflict records two independent edits of one record.
type SyncConflict struct {
	DatasetID  string    `json:"datasetId"`
	Collection string    `json:"collection"`
	ID         string    `json:"id"`
	Version    int64     `json:"version"`
	Local      Record    `json:"local"`
	Remote     Record    `json:"remote"`
	DetectedAt time.Time `json:"detectedAt"`
	// RemoteDeleted marks a conflict with a remote deletion of the record.
	RemoteDeleted bool `json:"remoteDeleted,omitempty"`
}

// SyncConflictError rejects a snapshot import that diverged from local records.
type SyncConflictError struct {
	Conflicts []SyncConflict
}

func (e *SyncConflictError) Error() string {
	if len(e.Conflicts) == 0 {
		return ErrVersionConflict.Error()
	}
	c := e.Conflicts[0]
	return fmt.Sprintf("%v: %d sync conflict(s), first %s/%s at version %d", ErrVersionConflict, len(e.Conflicts), c.Collection, c.ID, c.Version)
}

func (e *SyncConflictError) Unwrap() error { return ErrVersionConflict }

// MergeDecision is the outcome of comparing an incoming snapshot record with the local one.
type MergeDecision int

const (
	MergeApply MergeDecision = iota
	MergeSkip
	MergeConflict
)

// DecideMerge orders an incoming record against the stored one by version only.
// Stores use MergeRecord, which falls back to DecideMerge in SyncMirror mode.
func DecideMerge(local, remote Record) (MergeDecision, error) {
	if err := checkMergeDepth(local, remote); err != nil {
		return MergeConflict, err
	}
	switch {
	case remote.Version < local.Version:
		return MergeSkip, fmt.Errorf("%w: snapshot record %s/%s version %d < local %d", ErrVersionConflict, remote.Collection, remote.ID, remote.Version, local.Version)
	case remote.Version > local.Version:
		return MergeApply, nil
	case local.ContentHash() == remote.ContentHash():
		return MergeSkip, nil
	}
	return MergeConflict, nil
}

// NewSyncConflict builds a conflict entry for one diverged record.
func NewSyncConflict(local, remote Record) SyncConflict {
	return SyncConflict{DatasetID: local.DatasetID, Collection: local.Collection, ID: local.ID, Version: local.Version, Local: local, Remote: remote, DetectedAt: time.Now().UTC()}
}
