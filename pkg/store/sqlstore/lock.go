package sqlstore

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

type lockScopeKey struct{}

func inTx(ctx context.Context) bool {
	tx, ok := ctx.Value(txKey{}).(*sql.Tx)
	return ok && tx != nil
}

// datasetTx runs fn in a transaction that locks only the given datasets.
func (s *Store) datasetTx(ctx context.Context, fn func(context.Context) error, datasetIDs ...string) error {
	if inTx(ctx) {
		held, scoped := ctx.Value(lockScopeKey{}).([]string)
		if scoped {
			for _, id := range datasetIDs {
				if !slices.Contains(held, id) {
					return fmt.Errorf("%w: dataset %q is outside the transaction scope %v", domain.ErrValidation, id, held)
				}
			}
		}
		return fn(ctx)
	}
	return s.WithinTx(ports.WithDatasets(ctx, datasetIDs...), fn)
}

// lockWriters serializes writers. Unscoped transactions lock the whole database;
// scoped ones share the global gate and lock their datasets in sorted order.
func (s *Store) lockWriters(ctx context.Context, tx *sql.Tx, scope []string) error {
	name := s.dialect.Name()
	switch name {
	case "sqlite":
		_, err := tx.ExecContext(ctx, "UPDATE fastygo_transaction_lock SET id = id WHERE id = 1")
		return err
	case "postgres", "mariadb":
	default:
		return nil
	}
	var id int
	if len(scope) == 0 {
		return tx.QueryRowContext(ctx, "SELECT id FROM fastygo_transaction_lock WHERE id = 1 FOR UPDATE").Scan(&id)
	}
	share := "SELECT id FROM fastygo_transaction_lock WHERE id = 1 FOR SHARE"
	lock := "INSERT INTO fastygo_dataset_locks (dataset_id) VALUES (?) ON CONFLICT (dataset_id) DO UPDATE SET dataset_id = EXCLUDED.dataset_id"
	if name == "mariadb" {
		share = "SELECT id FROM fastygo_transaction_lock WHERE id = 1 LOCK IN SHARE MODE"
		lock = "INSERT INTO fastygo_dataset_locks (dataset_id) VALUES (?) ON DUPLICATE KEY UPDATE dataset_id = dataset_id"
	}
	if err := tx.QueryRowContext(ctx, share).Scan(&id); err != nil {
		return err
	}
	for _, ds := range scope {
		if _, err := tx.ExecContext(ctx, s.q(lock), ds); err != nil {
			return err
		}
	}
	return nil
}
