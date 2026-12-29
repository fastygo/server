package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
)

func TestMissingMountsAndRequiredMounts(t *testing.T) {
	ctx := context.Background()
	svc := rbacService(t)
	admin := domain.OfflinePrincipal{}
	if m, err := svc.MissingMounts(ctx); err != nil || len(m) != 0 {
		t.Fatalf("no modules: %v %v", m, err)
	}
	_ = svc.RegisterModule(flowModule{svc})
	_ = svc.RegisterModule(stubModule{})
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "empty", Name: "empty"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "c", Name: "c", EntityModel: json.RawMessage(rbacSchema)}); err != nil {
		t.Fatal(err)
	}
	m, err := svc.MissingMounts(ctx)
	if err != nil || len(m) != 2 || m[0].DatasetID != "a" || m[1].DatasetID != "c" || m[0].Module != "flow" {
		t.Fatalf("missing: %+v %v", m, err)
	}
	svc.RequireMounts()
	if _, err := svc.ExecuteAction(ctx, admin, "a", "flow.go", nil); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unmounted action ran: %v", err)
	}
	for _, id := range []string{"a", "c"} {
		if err := svc.MountModule(ctx, admin, id, "flow"); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := svc.MissingMounts(ctx); len(m) != 0 || !svc.IsMounted("a", "flow") {
		t.Fatalf("still missing: %+v", m)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "a", "flow.go", nil); errors.Is(err, domain.ErrValidation) {
		t.Fatalf("mounted action refused: %v", err)
	}
}
