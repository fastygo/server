package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func runContextErrorSuite(t *testing.T, newStore Factory) {
	t.Run("ContextErrors", func(t *testing.T) {
		st := newStore(t)
		bg := context.Background()
		if err := st.SaveDataset(bg, domain.Dataset{ID: "context_test", Name: "Context test"}); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"canceled", "deadline"} {
			t.Run(name, func(t *testing.T) {
				var ctx context.Context
				var cancel context.CancelFunc
				want := context.Canceled
				if name == "canceled" {
					ctx, cancel = context.WithCancel(bg)
					cancel()
				} else {
					ctx, cancel = context.WithDeadline(bg, time.Now().Add(-time.Second))
					want = context.DeadlineExceeded
				}
				defer cancel()

				tx, ok := st.(ports.Transactor)
				if !ok {
					t.Fatalf("%T does not support transactions", st)
				}
				err := tx.WithinTx(ctx, func(context.Context) error {
					t.Error("transaction started with an ended context")
					return nil
				})
				if !errors.Is(err, want) {
					t.Errorf("WithinTx error = %v, want %v", err, want)
				}
				_, err = st.GetDataset(ctx, "context_test")
				if err != nil && !errors.Is(err, want) {
					t.Errorf("GetDataset error = %v, want %v", err, want)
				}
				_, err = st.ListDatasets(ctx)
				if err != nil && !errors.Is(err, want) {
					t.Errorf("ListDatasets error = %v, want %v", err, want)
				}
				err = st.SaveDataset(ctx, domain.Dataset{ID: "context_write", Name: "Context write"})
				if err != nil && !errors.Is(err, want) {
					t.Errorf("SaveDataset error = %v, want %v", err, want)
				}
			})
		}

		tx := st.(ports.Transactor)
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		driverErr := errors.New("operation interrupted")
		err := tx.WithinTx(ctx, func(context.Context) error {
			cancel()
			return driverErr
		})
		// Memory transactions return the callback error unchanged.
		if !errors.Is(err, driverErr) && !errors.Is(err, context.Canceled) {
			t.Errorf("interrupted transaction error = %v", err)
		}
		if _, err := st.GetDataset(bg, "missing_context_dataset"); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("active context: missing dataset error = %v", err)
		}
	})
}
