package sqlstore_test

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestScopedTransactionRejectsOtherDatasets(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, id := range []string{"a", "b"} {
		if err := st.SaveDataset(ctx, domain.Dataset{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	err = st.WithinTx(ports.WithDatasets(ctx, "a"), func(ctx context.Context) error {
		if _, err := st.CreateRecord(ctx, domain.Record{ID: "1", DatasetID: "a", Collection: "c"}); err != nil {
			return err
		}
		_, err := st.CreateRecord(ctx, domain.Record{ID: "1", DatasetID: "b", Collection: "c"})
		return err
	})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected scope violation, got %v", err)
	}
	if got := ports.DatasetScope(ports.WithDatasets(ctx, "b", "a", "b")); len(got) != 2 || got[0] != "a" {
		t.Fatalf("scope not normalized: %v", got)
	}
}
