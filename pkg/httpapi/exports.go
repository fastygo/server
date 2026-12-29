package httpapi

import "context"

const defaultSnapshotExports = 1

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
	if h.exports == nil {
		return func() {}, true
	}
	select {
	case h.exports <- struct{}{}:
		return func() { <-h.exports }, true
	case <-ctx.Done():
		return nil, false
	}
}
