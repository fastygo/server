// Package requesterr classifies errors shared by the REST and MCP transports.
package requesterr

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/fastygo/server/pkg/domain"
)

const (
	ClientClosed            = 499
	GatewayTimeout          = "gateway_timeout"
	PayloadTooLarge         = "payload_too_large"
	RequestBodyTimeout      = "request_body_timeout"
	BodyDeadlineUnsupported = "body_deadline_unsupported"
	WritePaused             = "write_paused"
)

// ErrBodyDeadlineUnsupported indicates that the ResponseWriter cannot set read deadlines.
var ErrBodyDeadlineUnsupported = errors.New(BodyDeadlineUnsupported)

// ErrRequestBodyTimeout indicates that a client did not send its request body
// within the idle timeout or at the minimum throughput.
var ErrRequestBodyTimeout = errors.New(RequestBodyTimeout)

func Classify(ctx context.Context, err error) int {
	if err == nil {
		return http.StatusOK
	}
	if errors.Is(err, ErrBodyDeadlineUnsupported) {
		return http.StatusInternalServerError
	}
	// net/http also cancels the request context when a body read deadline
	// expires. The body timeout is still reported as HTTP 408 while the
	// connection remains writable.
	if errors.Is(err, ErrRequestBodyTimeout) {
		return http.StatusRequestTimeout
	}
	var ctxErr error
	if ctx != nil {
		ctxErr = ctx.Err()
	}
	// The client disconnected; do not write an error body.
	if errors.Is(ctxErr, context.Canceled) {
		return ClientClosed
	}
	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, domain.ErrForbidden), errors.Is(err, domain.ErrTenantUnconfigured):
		return http.StatusForbidden
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrVersionConflict), errors.Is(err, domain.ErrFingerprintMismatch), errors.Is(err, domain.ErrDuplicate):
		return http.StatusConflict
	case errors.Is(err, domain.ErrTransactionRequired):
		return http.StatusServiceUnavailable
	case tooLarge(err):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, domain.ErrValidation):
		return http.StatusBadRequest
	case errors.Is(err, context.Canceled):
		return ClientClosed
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctxErr, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case errors.Is(err, domain.ErrWritePaused):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// Context reports whether status represents cancellation or a deadline.
func Context(status int) bool {
	return status == ClientClosed || status == http.StatusGatewayTimeout
}

func Log(ctx context.Context, logger *slog.Logger, transport string, status int, err error) {
	if logger == nil {
		logger = slog.Default()
	}
	switch status {
	case ClientClosed:
		logger.DebugContext(ctx, "fastygo: client closed request", "transport", transport, "error", err)
	case http.StatusRequestTimeout:
		logger.InfoContext(ctx, "fastygo: request body timeout", "transport", transport, "error", err)
	case http.StatusGatewayTimeout:
		logger.InfoContext(ctx, "fastygo: request deadline exceeded", "transport", transport, "error", err)
	case http.StatusInternalServerError:
		if errors.Is(err, ErrBodyDeadlineUnsupported) {
			// The decoder already logged this error with the request details.
			return
		}
		logger.ErrorContext(ctx, "fastygo: internal request error", "transport", transport, "error", err)
	}
}

func tooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}
