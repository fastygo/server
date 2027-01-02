package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const SnapshotSchemaVersion = 1

var slugRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// Dataset isolates a site, cabinet, or workspace inside the server.
type Dataset struct {
	ID                string                     `json:"id"`
	Name              string                     `json:"name"`
	EntityModel       json.RawMessage            `json:"entityModel,omitempty"`
	EntityFingerprint string                     `json:"entityFingerprint,omitempty"`
	Bindings          map[string]MutationBinding `json:"bindings,omitempty"`
	Revision          int64                      `json:"revision"`
	CreatedAt         time.Time                  `json:"createdAt"`
	UpdatedAt         time.Time                  `json:"updatedAt"`
}

func (d Dataset) Validate() error {
	if !slugRe.MatchString(d.ID) {
		return fmt.Errorf("%w: invalid dataset id %q", ErrValidation, d.ID)
	}
	if strings.TrimSpace(d.Name) == "" {
		return fmt.Errorf("%w: dataset name is required", ErrValidation)
	}
	return nil
}

// Record is a schema-driven entity row scoped to a Dataset and Collection.
type Record struct {
	ID         string         `json:"id"`
	DatasetID  string         `json:"datasetId"`
	Collection string         `json:"collection"`
	Version    int64          `json:"version"`
	Revision   int64          `json:"revision"`
	Data       map[string]any `json:"data"`
	CreatedAt  time.Time      `json:"createdAt"`
	UpdatedAt  time.Time      `json:"updatedAt"`
	// Ancestry is carried by snapshots so imports can tell descendants from divergent edits.
	Ancestry *Ancestry `json:"ancestry,omitempty"`
}

func (r Record) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("%w: record id is required", ErrValidation)
	}
	if !slugRe.MatchString(r.DatasetID) {
		return fmt.Errorf("%w: invalid datasetId %q", ErrValidation, r.DatasetID)
	}
	if !slugRe.MatchString(r.Collection) {
		return fmt.Errorf("%w: invalid collection %q", ErrValidation, r.Collection)
	}
	if r.Version < 1 {
		return fmt.Errorf("%w: record version must be >= 1", ErrValidation)
	}
	return CheckDataDepth(r.Data)
}

// Tombstone marks a deleted record for deterministic delta synchronization.
type Tombstone struct {
	Collection string    `json:"collection"`
	ID         string    `json:"id"`
	DeletedAt  time.Time `json:"deletedAt"`
	Revision   int64     `json:"revision"`
	// Version is the version of the deleted record; zero for legacy tombstones.
	Version int64 `json:"version,omitempty"`
	// Ancestry holds the deleted record's history including the deleted state itself.
	Ancestry *Ancestry `json:"ancestry,omitempty"`
}

// Supersedes reports whether the tombstone outranks record r of the same ID.
// Versioned tombstones compare record versions; legacy ones compare revisions.
func (t Tombstone) Supersedes(r Record) bool {
	if t.Version > 0 {
		return r.Version <= t.Version
	}
	return t.Revision >= r.Revision
}

// NewerThan reports whether t is a later deletion than other.
func (t Tombstone) NewerThan(other Tombstone) bool {
	if t.Version > 0 && other.Version > 0 {
		return t.Version > other.Version
	}
	return t.Revision > other.Revision
}

// NextVersion is the first version of a record re-created after t.
func (t Tombstone) NextVersion() int64 {
	if t.Version > 0 {
		return t.Version + 1
	}
	return t.Revision + 1
}

func (t Tombstone) Validate() error {
	if !slugRe.MatchString(t.Collection) || strings.TrimSpace(t.ID) == "" {
		return fmt.Errorf("%w: invalid tombstone", ErrValidation)
	}
	if t.Revision < 1 {
		return fmt.Errorf("%w: tombstone revision must be >= 1", ErrValidation)
	}
	return nil
}

// Snapshot is the versioned portable envelope for backup and same-dataset mirror sync.
type Snapshot struct {
	SchemaVersion     int                 `json:"schemaVersion"`
	DatasetID         string              `json:"datasetId"`
	EntityFingerprint string              `json:"entityFingerprint"`
	ExportedAt        time.Time           `json:"exportedAt"`
	Revision          int64               `json:"revision"`
	Collections       map[string][]Record `json:"collections"`
	Tombstones        []Tombstone         `json:"tombstones,omitempty"`
}

func (s Snapshot) Validate() error {
	if s.SchemaVersion != SnapshotSchemaVersion {
		return fmt.Errorf("%w: unsupported snapshot schemaVersion %d", ErrValidation, s.SchemaVersion)
	}
	if !slugRe.MatchString(s.DatasetID) {
		return fmt.Errorf("%w: invalid snapshot datasetId %q", ErrValidation, s.DatasetID)
	}
	if !strings.HasPrefix(s.EntityFingerprint, "3:") || len(s.EntityFingerprint) < 10 {
		return fmt.Errorf("%w: invalid entityFingerprint %q", ErrValidation, s.EntityFingerprint)
	}
	for col, rows := range s.Collections {
		if !slugRe.MatchString(col) {
			return fmt.Errorf("%w: invalid collection %q", ErrValidation, col)
		}
		for _, rec := range rows {
			if err := rec.Validate(); err != nil {
				return err
			}
			if rec.DatasetID != s.DatasetID || rec.Collection != col {
				return fmt.Errorf("%w: record %q mismatches snapshot dataset/collection", ErrValidation, rec.ID)
			}
		}
	}
	for _, tb := range s.Tombstones {
		if err := tb.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// MutationBinding declares a schema-validated intake endpoint for site forms or webhooks.
type MutationBinding struct {
	Name          string   `json:"name"`
	Collection    string   `json:"collection"`
	HoneypotField string   `json:"honeypotField,omitempty"`
	AllowedFields []string `json:"allowedFields,omitempty"`
}

func (m MutationBinding) Validate() error {
	if !slugRe.MatchString(m.Name) {
		return fmt.Errorf("%w: invalid binding name %q", ErrValidation, m.Name)
	}
	if !slugRe.MatchString(m.Collection) {
		return fmt.Errorf("%w: invalid binding collection %q", ErrValidation, m.Collection)
	}
	return nil
}

// IntakeEnvelope projects a record from a heterogeneous source dataset into a target dataset.
type IntakeEnvelope struct {
	SourceDatasetID  string         `json:"sourceDatasetId"`
	SourceCollection string         `json:"sourceCollection,omitempty"`
	IdempotencyKey   string         `json:"idempotencyKey,omitempty"`
	Payload          map[string]any `json:"payload"`
}

func (e IntakeEnvelope) Validate() error {
	if strings.TrimSpace(e.SourceDatasetID) == "" {
		return fmt.Errorf("%w: sourceDatasetId is required", ErrValidation)
	}
	if len(e.Payload) == 0 {
		return fmt.Errorf("%w: intake payload cannot be empty", ErrValidation)
	}
	return CheckDataDepth(e.Payload)
}

// Job represents an asynchronous task enqueued onto the server JobQueue port.
type Job struct {
	ID        string          `json:"id"`
	DatasetID string          `json:"datasetId"`
	Topic     string          `json:"topic"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"createdAt"`
	// IdempotencyKey suppresses duplicate enqueues within a dataset while the job is queued.
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
	Attempts       int    `json:"attempts,omitempty"`
	LastError      string `json:"lastError,omitempty"`
	Dead           bool   `json:"dead,omitempty"`
	// LeaseToken identifies the current claim.
	LeaseToken string `json:"-"`
}

func (j Job) Validate() error {
	if strings.TrimSpace(j.Topic) == "" {
		return fmt.Errorf("%w: job topic is required", ErrValidation)
	}
	return nil
}
