package ports

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/fastygo/server/pkg/domain"
)

// DatasetStore persists isolated datasets and their active Entity v3 schemas.
type DatasetStore interface {
	ListDatasets(ctx context.Context) ([]domain.Dataset, error)
	GetDataset(ctx context.Context, id string) (domain.Dataset, error)
	SaveDataset(ctx context.Context, ds domain.Dataset) error
	DeleteDataset(ctx context.Context, id string) error
}

// RecordStore persists dynamic schema-driven records with optimistic concurrency and tombstones.
type RecordStore interface {
	ListRecords(ctx context.Context, datasetID, collection string) ([]domain.Record, error)
	GetRecord(ctx context.Context, datasetID, collection, id string) (domain.Record, error)
	CreateRecord(ctx context.Context, rec domain.Record) (domain.Record, error)
	// UpdateRecord requires expectedVersion to equal the stored version; zero is a conflict.
	UpdateRecord(ctx context.Context, rec domain.Record, expectedVersion int64) (domain.Record, error)
	DeleteRecord(ctx context.Context, datasetID, collection, id string) (domain.Tombstone, error)
	RecordIdempotency(ctx context.Context, datasetID, key, recordID string) (existingRecordID string, alreadyExists bool, err error)
}

// IndexStore maintains secondary and unique indexes over record fields.
// Indexed lookups return records ordered by ID.
type IndexStore interface {
	EnsureIndex(ctx context.Context, datasetID string, spec domain.IndexSpec) error
	GetIndex(ctx context.Context, datasetID, collection, name string) (domain.IndexSpec, error)
	LookupIndex(ctx context.Context, datasetID, collection, name, key string) ([]domain.Record, error)
}

// QueryStore runs paginated, filtered record queries.
type QueryStore interface {
	QueryRecords(ctx context.Context, datasetID, collection string, q domain.Query) (domain.Page, error)
}

// SnapshotStore exports full/delta snapshots (with tombstones) and applies them atomically.
type SnapshotStore interface {
	ExportSnapshot(ctx context.Context, datasetID string, sinceRevision int64) (domain.Snapshot, error)
	ApplySnapshot(ctx context.Context, snap domain.Snapshot) error
}

// ConflictStore keeps sync conflicts detected by ApplySnapshot until the host resolves them.
type ConflictStore interface {
	RecordSyncConflicts(ctx context.Context, conflicts []domain.SyncConflict) error
	ListSyncConflicts(ctx context.Context, datasetID string) ([]domain.SyncConflict, error)
	ResolveSyncConflict(ctx context.Context, datasetID, collection, id string) error
}

// MediaStore persists content-addressed binary blobs by sha256 digest.
type MediaStore interface {
	PutBlob(ctx context.Context, data []byte) (digest string, err error)
	GetBlob(ctx context.Context, digest string) ([]byte, error)
	ListBlobs(ctx context.Context) ([]string, error)
}

// JobQueue enqueues asynchronous domain jobs (stage rules, scheduled publishing, notifications).
type JobQueue interface {
	Enqueue(ctx context.Context, job domain.Job) error
	Dequeue(ctx context.Context) (domain.Job, bool, error)
	Len() int
}

// ClaimOptions selects the next job to lease.
type ClaimOptions struct {
	Now         time.Time
	Lease       time.Duration
	MaxAttempts int      // jobs that exhausted their attempts through expired leases are dead-lettered
	Topics      []string // empty means every topic
}

// RetryOptions describes how a failed job is rescheduled.
type RetryOptions struct {
	Now         time.Time
	Delay       time.Duration
	MaxAttempts int
	Error       string
}

// LeasedQueue adds at-least-once delivery with leases, retries, and dead letters.
type LeasedQueue interface {
	JobQueue
	Claim(ctx context.Context, opts ClaimOptions) (domain.Job, bool, error)
	Ack(ctx context.Context, job domain.Job) error
	Retry(ctx context.Context, job domain.Job, opts RetryOptions) (dead bool, err error)
	DeadLetters(ctx context.Context) ([]domain.Job, error)
	Requeue(ctx context.Context, datasetID, id string) error
}

// ActionRequest passes a validated non-CRUD domain action call to a registered Module.
type ActionRequest struct {
	DatasetID string
	Action    string
	Principal domain.Principal
	Input     json.RawMessage
}

// ActionHandler executes one non-CRUD domain action.
type ActionHandler func(ctx context.Context, req ActionRequest) (any, error)

// MCPToolSpec describes an MCP tool exposed by a domain Module.
type MCPToolSpec struct {
	Name        string
	Description string
	RequiredCap domain.Capability
	Action      string
}

// Module is the Open/Closed extension point for domain packs such as fastygo/cms and fastygo/crm.
type Module interface {
	Name() string
	Actions() map[string]ActionHandler
	ActionCapabilities() map[string]domain.Capability
	MCPTools() []MCPToolSpec
}

// Transactor runs a multi-step unit of work (records, idempotency, outbox jobs) atomically.
type Transactor interface {
	WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error
}

// Unwrapper lets a store adapter expose the store it wraps, so CoreService can find its Transactor.
type Unwrapper interface {
	Unwrap() Store
}

// Store is the composite persistence contract implemented by memory, sqlite, postgres, and mariadb drivers.
type Store interface {
	DatasetStore
	RecordStore
	SnapshotStore
	MediaStore
	JobQueue
	Close() error
}

// RecordLister lists records with equality filters pushed down before pagination.
// Tenant scopes carried by ctx apply before filters and pagination.
type RecordLister interface {
	ListRecordsQuery(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (domain.Page, error)
}

// BlobStreamStore adds streaming and deletion to MediaStore.
// DeleteBlob is idempotent: deleting a missing blob returns nil.
type BlobStreamStore interface {
	MediaStore
	PutBlobStream(ctx context.Context, r io.Reader) (digest string, size int64, err error)
	OpenBlob(ctx context.Context, digest string) (io.ReadCloser, error)
	DeleteBlob(ctx context.Context, digest string) error
}

// RecordAggregator runs SQL-pushed aggregation queries over a collection.
// Tenant scopes carried by ctx apply before filtering and grouping.
type RecordAggregator interface {
	Aggregate(ctx context.Context, datasetID, collection string, spec domain.AggregateSpec) (domain.AggregateResult, error)
}
