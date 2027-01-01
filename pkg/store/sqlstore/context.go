package sqlstore

import (
	"context"
	"errors"
	"fmt"
)

// preserveContextError attaches the context error to a failure that occurred after
// the context ended. Drivers may otherwise report an interrupted query or a
// rolled-back transaction (sql.ErrTxDone) without identifying the context.
func preserveContextError(ctx context.Context, err error) error {
	if err == nil || ctx == nil {
		return err
	}
	ctxErr := ctx.Err()
	if ctxErr == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %w", ctxErr, err)
}
