package httpapi

func SetImportReleaseHook(h *Handler, f func()) { h.onImportReleased = f }
func SetExportWaitingHook(h *Handler, f func()) { h.onExportWaiting = f }

func ExportSlotsInUse(h *Handler) int { return len(h.exports) }
func ImportSlotsInUse(h *Handler) int { return len(h.imports) }

func HoldExport(h *Handler) func() {
	h.exports <- struct{}{}
	return slotRelease(h.exports)
}

// HoldImport occupies one snapshot import slot until the returned function runs.
func HoldImport(h *Handler) func() {
	h.imports <- struct{}{}
	return slotRelease(h.imports)
}
