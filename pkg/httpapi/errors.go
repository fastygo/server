package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/fastygo/server/internal/requesterr"
	"github.com/fastygo/server/pkg/domain"
)

// StatusClientClosedRequest is recorded when the client closes the request before a response.
const StatusClientClosedRequest = requesterr.ClientClosed

// ErrorCodeGatewayTimeout is the stable JSON error value returned for a deadline.
const ErrorCodeGatewayTimeout = requesterr.GatewayTimeout

// ErrorCodePayloadTooLarge is the stable JSON error value returned with HTTP 413
// when a request body exceeds its limit.
const ErrorCodePayloadTooLarge = requesterr.PayloadTooLarge

// ErrorCodeRequestBodyTimeout is the stable JSON error value returned with HTTP 408
// when a client sends its request body too slowly.
const ErrorCodeRequestBodyTimeout = requesterr.RequestBodyTimeout

// ErrorCodeBodyDeadlineUnsupported is the stable JSON error value returned with
// HTTP 500 when the ResponseWriter does not support request body read deadlines.
const ErrorCodeBodyDeadlineUnsupported = requesterr.BodyDeadlineUnsupported

// ErrorCodeSnapshotImportBusy is the stable JSON error value returned with HTTP 503
// when all snapshot import slots are occupied.
const ErrorCodeSnapshotImportBusy = "snapshot_import_busy"

// ErrorCodeSnapshotExportBusy is the stable JSON error value returned with HTTP 503
// when a full snapshot export cannot obtain a slot within SnapshotExportWait.
const ErrorCodeSnapshotExportBusy = "snapshot_export_busy"

// ErrorCodeWritePaused is the stable JSON error value returned with HTTP 503
// when a write gate rejects a write, for example during a backup.
const ErrorCodeWritePaused = requesterr.WritePaused

// ClassifyError maps a request error to an HTTP status. A canceled request takes
// precedence over the underlying error. Domain errors keep their existing mapping.
// It returns 200 when err is nil. ctx may be nil.
func ClassifyError(ctx context.Context, err error) int {
	return requesterr.Classify(ctx, err)
}

// WriteError writes err using the default slog logger. Hosts that add their own
// routes can use it to produce the same errors as the REST handler.
// Canceled requests get status 499 without a response body.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	writeRequestError(w, r, nil, err)
}

// WithLogger sets the logger for REST and the embedded MCP handler.
// The default is slog.Default(); a nil logger restores the default.
func WithLogger(logger *slog.Logger) Option {
	return func(h *Handler) {
		h.logger = logger
	}
}

func (h *Handler) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	writeRequestError(w, r, h.logger, err)
}

func writeRequestError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	ctx := r.Context()
	code := ClassifyError(ctx, err)
	requesterr.Log(ctx, logger, "rest", code, err)
	if errors.Is(err, requesterr.ErrBodyDeadlineUnsupported) {
		w.Header().Set("Connection", "close")
		writeJSON(w, code, map[string]string{"error": ErrorCodeBodyDeadlineUnsupported})
		return
	}
	switch code {
	case StatusClientClosedRequest:
		w.WriteHeader(code)
		return
	case http.StatusRequestEntityTooLarge:
		writeJSON(w, code, map[string]string{"error": ErrorCodePayloadTooLarge})
		return
	case http.StatusRequestTimeout:
		if errors.Is(err, requesterr.ErrRequestBodyTimeout) {
			w.Header().Set("Connection", "close")
			writeJSON(w, code, map[string]string{"error": ErrorCodeRequestBodyTimeout})
			return
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	case http.StatusGatewayTimeout:
		writeJSON(w, code, map[string]string{"error": ErrorCodeGatewayTimeout})
		return
	case http.StatusServiceUnavailable:
		if errors.Is(err, domain.ErrWritePaused) {
			w.Header().Set("Retry-After", "1")
			writeJSON(w, code, map[string]string{"error": ErrorCodeWritePaused})
			return
		}
	}
	var ce *domain.SyncConflictError
	if errors.As(err, &ce) {
		writeJSON(w, code, map[string]any{"error": err.Error(), "conflicts": ce.Conflicts})
		return
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
