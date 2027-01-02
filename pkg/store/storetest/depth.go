package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func runDepthSuite(t *testing.T, newStore Factory) {
	t.Run("NestingLimits", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "depth", Name: "depth"}))
		rec, err := st.CreateRecord(ctx, domain.Record{ID: "1", DatasetID: "depth", Collection: "items", Data: map[string]any{"owner": "u1"}})
		must(t, err)

		ls := st.(ports.RecordLister)
		agg := st.(ports.RecordAggregator)
		for _, kind := range []string{domain.OpAnd, domain.OpOr, domain.OpNot} {
			f := domain.FilterEq("owner", "u1")
			for i := 1; i <= domain.MaxFilterDepth+1; i++ {
				switch kind {
				case domain.OpAnd:
					f = domain.FilterAnd(f)
				case domain.OpOr:
					f = domain.FilterOr(f)
				case domain.OpNot:
					f = domain.FilterNot(f)
				}
				if i < domain.MaxFilterDepth {
					continue
				}
				_, listErr := ls.ListRecordsQuery(ctx, "depth", "items", domain.ListQuery{Predicates: []domain.Filter{f}})
				where := f
				_, aggErr := agg.Aggregate(ctx, "depth", "items", domain.AggregateSpec{Where: &where, Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}}})
				for name, err := range map[string]error{"list": listErr, "aggregate": aggErr} {
					if i <= domain.MaxFilterDepth && err != nil {
						t.Errorf("%s depth %d %s: %v", kind, i, name, err)
					}
					if i > domain.MaxFilterDepth && !errors.Is(err, domain.ErrValidation) {
						t.Errorf("%s depth %d %s: got %v, want ErrValidation", kind, i, name, err)
					}
				}
			}
		}

		cycle := map[string]any{}
		cycle["self"] = cycle
		bad := domain.Record{ID: "2", DatasetID: "depth", Collection: "items", Version: 2, Data: cycle}
		if _, err := st.CreateRecord(ctx, bad); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("create cyclic record: %v", err)
		}
		update := rec
		update.Data = cycle
		if _, err := st.UpdateRecord(ctx, update, rec.Version); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("update cyclic record: %v", err)
		}
		snap := domain.Snapshot{SchemaVersion: domain.SnapshotSchemaVersion, DatasetID: "depth", EntityFingerprint: "3:0123456789", Collections: map[string][]domain.Record{"items": {bad}}}
		if err := st.ApplySnapshot(ctx, snap); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("snapshot cyclic record: %v", err)
		}
		got, err := st.GetRecord(ctx, "depth", "items", "1")
		must(t, err)
		if got.Data["owner"] != "u1" {
			t.Errorf("rejected update changed record: %v", got.Data)
		}
	})
}
