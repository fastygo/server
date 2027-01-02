package mcp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/fastygo/server/pkg/domain"
)

// Snapshot limit defaults shared with the REST transport.
const (
	DefaultMaxSnapshotBytes    int64 = 256 << 20
	DefaultSnapshotExportWait        = 5 * time.Second
	defaultSnapshotConcurrency       = 1
)

// Error reasons for snapshot tools that cannot obtain a concurrency slot.
// They match the REST error values snapshot_import_busy and snapshot_export_busy.
const (
	ReasonSnapshotImportBusy = "snapshot_import_busy"
	ReasonSnapshotExportBusy = "snapshot_export_busy"
)

var (
	errSnapshotImportBusy = errors.New(ReasonSnapshotImportBusy)
	errSnapshotExportBusy = errors.New(ReasonSnapshotExportBusy)
)

// SnapshotLimits configures snapshot tools of a standalone MCP handler.
// Zero concurrency values use 1; a negative MaxSnapshotExports disables the export limit.
type SnapshotLimits struct {
	MaxSnapshotBytes   int64
	MaxSnapshotImports int
	MaxSnapshotExports int
	SnapshotExportWait time.Duration
}

// SnapshotSlots shares the snapshot import and export concurrency slots of the
// REST transport with the embedded MCP handler.
type SnapshotSlots struct {
	imports chan struct{}
	exports chan struct{}
	wait    time.Duration
	maxSize int64

	mu             sync.Mutex
	onImportDone   func()
	onExportWaited func()
}

// NewSnapshotSlots creates slots with the same rules as httpapi.Config:
// zero concurrency uses 1, and a negative maxExports disables the export limit.
func NewSnapshotSlots(maxImports, maxExports int, exportWait time.Duration, maxSnapshotBytes int64) *SnapshotSlots {
	if maxSnapshotBytes <= 0 {
		maxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	if exportWait <= 0 {
		exportWait = DefaultSnapshotExportWait
	}
	return &SnapshotSlots{
		imports: snapshotSlots(maxImports),
		exports: snapshotSlots(maxExports),
		wait:    exportWait,
		maxSize: maxSnapshotBytes,
	}
}

func snapshotSlots(n int) chan struct{} {
	switch {
	case n < 0:
		return nil
	case n == 0:
		n = defaultSnapshotConcurrency
	}
	return make(chan struct{}, n)
}

// ShareSnapshotSlots uses slots owned by the REST transport, which may be nil
// when the corresponding limit is disabled.
func ShareSnapshotSlots(imports, exports chan struct{}, exportWait time.Duration, maxSnapshotBytes int64) *SnapshotSlots {
	if maxSnapshotBytes <= 0 {
		maxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	if exportWait <= 0 {
		exportWait = DefaultSnapshotExportWait
	}
	return &SnapshotSlots{imports: imports, exports: exports, wait: exportWait, maxSize: maxSnapshotBytes}
}

// SetHooks installs hooks called after an import slot is released and before a
// full export waits for a slot.
func (s *SnapshotSlots) SetHooks(onImportReleased, onExportWaiting func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onImportDone = onImportReleased
	s.onExportWaited = onExportWaiting
}

func slotRelease(slots chan struct{}) func() {
	var once sync.Once
	return func() { once.Do(func() { <-slots }) }
}

func (s *SnapshotSlots) acquireImport() (func(), bool) {
	if s.imports == nil {
		return func() {}, true
	}
	select {
	case s.imports <- struct{}{}:
		release := slotRelease(s.imports)
		return func() {
			release()
			s.mu.Lock()
			hook := s.onImportDone
			s.mu.Unlock()
			if hook != nil {
				hook()
			}
		}, true
	default:
		return nil, false
	}
}

func (s *SnapshotSlots) waitExport(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.exports == nil {
		return func() {}, nil
	}
	acquired := func() (func(), error) {
		release := slotRelease(s.exports)
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
		return release, nil
	}
	select {
	case s.exports <- struct{}{}:
		return acquired()
	default:
	}
	timer := time.NewTimer(s.wait)
	defer timer.Stop()
	s.mu.Lock()
	hook := s.onExportWaited
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	select {
	case s.exports <- struct{}{}:
		return acquired()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errSnapshotExportBusy
	}
}

// WithSnapshotSlots makes the snapshot tools use slots shared with REST.
func WithSnapshotSlots(s *SnapshotSlots) Option {
	return func(h *Handler) error {
		if s == nil {
			return fmt.Errorf("%w: nil snapshot slots", domain.ErrValidation)
		}
		h.snapshots = s
		return nil
	}
}

// WithSnapshotLimits sets snapshot limits of a standalone MCP handler.
func WithSnapshotLimits(l SnapshotLimits) Option {
	return func(h *Handler) error {
		if l.MaxSnapshotBytes < 0 || l.MaxSnapshotImports < 0 || l.SnapshotExportWait < 0 {
			return fmt.Errorf("%w: negative snapshot limit", domain.ErrValidation)
		}
		h.snapshots = NewSnapshotSlots(l.MaxSnapshotImports, l.MaxSnapshotExports, l.SnapshotExportWait, l.MaxSnapshotBytes)
		return nil
	}
}

func busyError(err error, reason string) *rpcError {
	return &rpcError{Code: -32000, Message: reason, Data: map[string]string{"reason": reason}, cause: err}
}
