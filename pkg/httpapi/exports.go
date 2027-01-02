package httpapi

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/fastygo/server/internal/requestbody"
)

const defaultSnapshotExports = 1

// DefaultSnapshotExportWait is the default maximum time a full snapshot export
// waits for a free export slot.
const DefaultSnapshotExportWait = 5 * time.Second

var errSnapshotExportBusy = errors.New("snapshot export busy")

func exportSlots(n int) chan struct{} {
	switch {
	case n < 0:
		return nil
	case n == 0:
		n = defaultSnapshotExports
	}
	return make(chan struct{}, n)
}

// acquireExport waits for a full snapshot export slot.
func (h *Handler) acquireExport(ctx context.Context) (func(), bool) {
	release, err := h.waitExport(ctx)
	return release, err == nil
}

func (h *Handler) waitExport(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.exports == nil {
		return func() {}, nil
	}
	acquired := func() (func(), error) {
		release := slotRelease(h.exports)
		// The slot and the context may become ready at the same time.
		// A request that has ended must not keep the slot.
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
		return release, nil
	}
	select {
	case h.exports <- struct{}{}:
		return acquired()
	default:
	}

	wait := h.cfg.SnapshotExportWait
	if wait == 0 {
		wait = DefaultSnapshotExportWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	if h.onExportWaiting != nil {
		h.onExportWaiting()
	}
	select {
	case h.exports <- struct{}{}:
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

func slotRelease(slots chan struct{}) func() {
	var once sync.Once
	return func() { once.Do(func() { <-slots }) }
}

// acquireImport takes a snapshot import slot without waiting.
func (h *Handler) acquireImport() (func(), bool) {
	if h.imports == nil {
		return func() {}, true
	}
	select {
	case h.imports <- struct{}{}:
		release := slotRelease(h.imports)
		if h.onImportReleased != nil {
			var once sync.Once
			return func() {
				once.Do(func() {
					release()
					h.onImportReleased()
				})
			}, true
		}
		return release, true
	default:
		return nil, false
	}
}

func validateWait(d time.Duration) error {
	return requestbody.Validate("SnapshotExportWait", int64(d))
}
