package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type countingLister struct {
	ports.Store
	limits []int
}

func (c *countingLister) ListRecordsQuery(ctx context.Context, datasetID, collection string, lq domain.ListQuery) (domain.Page, error) {
	c.limits = append(c.limits, lq.Limit)
	return c.Store.(ports.RecordLister).ListRecordsQuery(ctx, datasetID, collection, lq)
}

func TestStreamRecordsUsesBoundedBatches(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	defer st.Close()
	counted := &countingLister{Store: st}
	svc := service.NewCoreService(counted, counted, counted, counted, counted)
	admin := domain.OfflinePrincipal{}
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"app","collections":[{"name":"notes","fields":[{"name":"title","type":"string"},{"name":"secret","type":"string","pii":true}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "app", Name: "app", EntityModel: model}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 250; i++ {
		id := string(rune('a'+i/26)) + string(rune('a'+i%26))
		if _, err := svc.CreateRecord(ctx, admin, "app", "notes", id, map[string]any{"title": "Hello", "secret": "hidden"}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	err := svc.StreamRecords(ctx, admin, "app", "notes", domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "title", Value: "hell"}}}, func(rec domain.Record) error {
		got = append(got, rec.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 250 {
		t.Fatalf("streamed %d", len(got))
	}
	if len(counted.limits) < 3 {
		t.Fatalf("expected several batches, got %v", counted.limits)
	}
	for _, n := range counted.limits {
		if n <= 0 || n > service.StreamBatchSize {
			t.Fatalf("unbounded batch %d", n)
		}
	}
	stop := errors.New("stop")
	n := 0
	err = svc.StreamRecords(ctx, admin, "app", "notes", domain.ListQuery{}, func(domain.Record) error {
		n++
		return stop
	})
	if !errors.Is(err, stop) || n != 1 {
		t.Fatalf("callback stop: %v n=%d", err, n)
	}

	reader := domain.NewTokenPrincipal("reader", domain.CapRecordsRead)
	_, err = svc.ListRecordsQuery(ctx, reader, "app", "notes", domain.ListQuery{Predicates: []domain.Filter{{Op: domain.OpContains, Field: "secret", Value: "hid"}}})
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("pii contains: %v", err)
	}
	var masked domain.Record
	err = svc.StreamRecords(ctx, reader, "app", "notes", domain.ListQuery{Limit: 1}, func(rec domain.Record) error {
		masked = rec
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := masked.Data["secret"]; ok {
		t.Fatalf("pii leaked: %+v", masked.Data)
	}
}
