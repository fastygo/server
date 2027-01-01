package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
)

const aggServiceSchema = `{
	"$schema": "urn:smarty-cab:entity:3",
	"version": 3,
	"name": "crm",
	"collections": [
		{
			"name": "deals",
			"fields": [
				{"name": "tenant_id", "type": "string", "required": true},
				{"name": "owner_id", "type": "string"},
				{"name": "stage", "type": "string"},
				{"name": "amount", "type": "integer"},
				{"name": "contact_email", "type": "email"}
			]
		}
	]
}`

func TestServiceAggregateRBACAndPII(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "svc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.NewCoreService(st, st, st, st, st)

	admin := domain.WithTenant(scoped(t, domain.Grant{Dataset: "crm", Role: domain.RoleAdmin, PII: true}), "t1")
	readerNoPII := domain.WithTenant(scoped(t, domain.Grant{Dataset: "crm", Role: domain.RoleRead, PII: false}), "t1")
	otherTenant := domain.WithTenant(scoped(t, domain.Grant{Dataset: "crm", Role: domain.RoleAdmin, PII: true}), "t2")

	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "crm", Name: "CRM", EntityModel: json.RawMessage(aggServiceSchema)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "crm", "deals", "r1", map[string]any{"owner_id": "u1", "stage": "won", "amount": 100, "contact_email": "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, otherTenant, "crm", "deals", "r1", map[string]any{"owner_id": "u1", "stage": "won", "amount": 9000, "contact_email": "b@example.com"}); err != nil {
		t.Fatal(err)
	}

	// Non-PII reader can aggregate non-PII fields and only sees t1.
	res, err := svc.Aggregate(ctx, readerNoPII, "crm", "deals", domain.AggregateSpec{
		GroupBy: []string{"stage"},
		Metrics: []domain.AggregateMetric{
			{Alias: "cnt", Op: domain.AggCount},
			{Alias: "sum", Op: domain.AggSum, Field: "amount"},
		},
	})
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0].Metrics["cnt"] != int64(1) || res.Rows[0].Metrics["sum"] != float64(100) {
		t.Fatalf("unexpected aggregate result: %+v", res.Rows)
	}

	// Non-PII reader is forbidden from referencing PII field in Where, GroupBy, or OrderBy.
	piiPred := domain.FilterAnd(domain.FilterEq("stage", "won"), domain.FilterEq("contact_email", "a@example.com"))
	if _, err := svc.Aggregate(ctx, readerNoPII, "crm", "deals", domain.AggregateSpec{
		Where:   &piiPred,
		Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for PII in Where, got %v", err)
	}
	if _, err := svc.Aggregate(ctx, readerNoPII, "crm", "deals", domain.AggregateSpec{
		GroupBy: []string{"contact_email"},
		Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for PII in GroupBy, got %v", err)
	}
	if _, err := svc.ListRecordsQuery(ctx, readerNoPII, "crm", "deals", domain.ListQuery{
		OrderBy: []domain.SortField{{Field: "contact_email"}},
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for PII in OrderBy, got %v", err)
	}
}
