package service

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func findTransactor(v any) ports.Transactor {
	for depth := 0; v != nil && depth < 8; depth++ {
		if tx, ok := v.(ports.Transactor); ok {
			return tx
		}
		u, ok := v.(ports.Unwrapper)
		if !ok {
			return nil
		}
		v = u.Unwrap()
	}
	return nil
}

func (s *CoreService) transactor() ports.Transactor {
	for _, port := range []any{s.records, s.datasets, s.snapshots, s.jobs, s.media} {
		if tx := findTransactor(port); tx != nil {
			return tx
		}
	}
	return nil
}

// Atomic runs fn in a store transaction and refuses to run when the store offers none.
func (s *CoreService) Atomic(ctx context.Context, fn func(txCtx context.Context) error) error {
	tx := s.transactor()
	if tx == nil {
		return fmt.Errorf("%w: expose ports.Transactor or ports.Unwrapper on the store adapter", domain.ErrTransactionRequired)
	}
	return tx.WithinTx(ctx, fn)
}
