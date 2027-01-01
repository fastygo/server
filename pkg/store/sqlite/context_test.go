package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestSQLitePropagatesContextErrors(t *testing.T) {
	bg := context.Background()
	st, err := sqlite.Open(bg, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveDataset(bg, domain.Dataset{ID: "ctx", Name: "Context"}); err != nil {
		t.Fatal(err)
	}

	canceled, cancel := context.WithCancel(bg)
	cancel()
	expired, stop := context.WithDeadline(bg, time.Now().Add(-time.Second))
	defer stop()
	for _, ctx := range []context.Context{canceled, expired} {
		_, listErr := st.ListDatasets(ctx)
		_, getErr := st.GetDataset(ctx, "ctx")
		saveErr := st.SaveDataset(ctx, domain.Dataset{ID: "other", Name: "Other"})
		for i, err := range []error{listErr, getErr, saveErr} {
			if !errors.Is(err, ctx.Err()) {
				t.Errorf("operation %d: error = %v, want %v", i, err, ctx.Err())
			}
		}
	}

	for _, cause := range []error{
		errors.New("driver interrupted the query"),
		sql.ErrTxDone,
	} {
		ctx, cancel := context.WithCancel(bg)
		err := st.WithinTx(ctx, func(context.Context) error {
			cancel()
			return cause
		})
		cancel()
		if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) {
			t.Errorf("interrupted transaction: error = %v, want canceled context wrapping %v", err, cause)
		}
	}

	failure := errors.New("independent failure")
	if err := st.WithinTx(bg, func(context.Context) error { return failure }); err != failure {
		t.Errorf("active context error = %v, want unchanged %v", err, failure)
	}
	if err := st.WithinTx(bg, func(context.Context) error { return nil }); err != nil {
		t.Errorf("active transaction: %v", err)
	}
}
