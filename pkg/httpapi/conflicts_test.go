package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

const conflictSchema = `{"$schema":"urn:smarty-cab:entity:3","name":"c","version":3,"collections":[{"name":"notes","fields":[{"name":"title","type":"string"}]}]}`

func TestSyncConflictEndpoints(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	p := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "a", Name: "A", EntityModel: json.RawMessage(conflictSchema)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, p, "a", "notes", "n1", map[string]any{"title": "local"}); err != nil {
		t.Fatal(err)
	}
	snap, _ := svc.ExportSnapshot(ctx, p, "a", 0)
	snap.Collections["notes"][0].Data = map[string]any{"title": "remote"}
	body, _ := json.Marshal(snap)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{BearerToken: "r", BearerGrants: []domain.Grant{{Dataset: "a", Role: domain.RoleRead}},
		Credentials: []httpapi.Credential{{Token: "adm", ID: "adm", Grants: []domain.Grant{{Dataset: "a", Role: domain.RoleAdmin}}}}}))
	if got := call(h, "POST", "/api/v1/datasets/a/snapshot", "adm", string(body)); got.Code != 409 || !strings.Contains(got.Body.String(), "remote") {
		t.Fatalf("apply: %d %s", got.Code, got.Body)
	}
	if got := call(h, "GET", "/api/v1/datasets/a/conflicts", "adm", ""); got.Code != 200 || !strings.Contains(got.Body.String(), "local") {
		t.Fatalf("list: %d %s", got.Code, got.Body)
	}
	if got := call(h, "GET", "/api/v1/datasets/a/conflicts", "r", ""); got.Code != 403 {
		t.Fatalf("reader: %d", got.Code)
	}
	if got := call(h, "DELETE", "/api/v1/datasets/a/conflicts/notes/n1", "r", ""); got.Code != 403 {
		t.Fatalf("reader resolve: %d", got.Code)
	}
	if got := call(h, "DELETE", "/api/v1/datasets/a/conflicts/notes/n1", "adm", ""); got.Code != 200 {
		t.Fatalf("resolve: %d", got.Code)
	}
	if got := call(h, "DELETE", "/api/v1/datasets/a/conflicts/notes/n1", "adm", ""); got.Code != 404 {
		t.Fatalf("resolve again: %d", got.Code)
	}
	plain := service.NewCoreService(st, st, struct{ ports.SnapshotStore }{st}, st, st)
	if _, err := plain.SyncConflicts(ctx, p, "a"); err == nil {
		t.Fatal("expected error without ConflictStore")
	}
}
