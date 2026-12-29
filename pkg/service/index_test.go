package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func rbacService(t *testing.T) *service.CoreService {
	t.Helper()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	if _, err := svc.CreateDataset(context.Background(), domain.OfflinePrincipal{}, domain.Dataset{ID: "a", Name: "a", EntityModel: json.RawMessage(rbacSchema)}); err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestServiceIndexes(t *testing.T) {
	ctx := context.Background()
	svc := rbacService(t)
	admin := domain.OfflinePrincipal{}
	agent := domain.DefaultAgentPrincipal("agent")
	if m, err := svc.DatasetModel(ctx, admin, "a"); err != nil || m.Name != "rbac" {
		t.Fatalf("model: %v", err)
	}
	if _, err := svc.DatasetModel(ctx, nil, "a"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("nil principal: %v", err)
	}
	byName := domain.IndexSpec{Name: "name", Collection: "people", Fields: []string{"name"}}
	byMail := domain.IndexSpec{Name: "mail", Collection: "people", Fields: []string{"email"}, Unique: true}
	if err := svc.EnsureIndex(ctx, agent, "a", byName); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("agent ensure: %v", err)
	}
	for _, bad := range []domain.IndexSpec{{Name: "x", Collection: "zz", Fields: []string{"a"}}, {Name: "x", Collection: "people", Fields: []string{"zz"}}} {
		if err := svc.EnsureIndex(ctx, admin, "a", bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	for _, s := range []domain.IndexSpec{byName, byMail} {
		if err := svc.EnsureIndex(ctx, admin, "a", s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateRecord(ctx, admin, "a", "people", "p", map[string]any{"name": "Ann", "email": "a@b.c"}); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.LookupIndex(ctx, agent, "a", "people", "name", "Ann")
	if err != nil || len(rows) != 1 || rows[0].Data["email"] != nil {
		t.Fatalf("lookup: %+v %v", rows, err)
	}
	if rows, err := svc.LookupIndex(ctx, admin, "a", "people", "name", ""); err != nil || len(rows) != 0 {
		t.Fatalf("empty: %v %v", rows, err)
	}
	if _, err := svc.LookupIndex(ctx, agent, "a", "people", "mail", "a@b.c"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("pii index: %v", err)
	}
	if _, err := svc.LookupIndex(ctx, admin, "a", "people", "name"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("arity: %v", err)
	}
	if _, err := svc.LookupIndex(ctx, admin, "a", "people", "none", "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	for _, c := range []struct {
		p      domain.Principal
		ds, cl string
	}{{nil, "a", "people"}, {admin, "zz", "people"}, {admin, "a", "zz"}, {agent, "a", "vault"}} {
		if _, err := svc.LookupIndex(ctx, c.p, c.ds, c.cl, "name", "x"); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}
