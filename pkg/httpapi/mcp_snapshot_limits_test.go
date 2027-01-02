package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func snapshotFixture(t *testing.T) (*service.CoreService, domain.Snapshot) {
	t.Helper()
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"app","collections":[{"name":"notes","fields":[{"name":"title","type":"string"}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "app", Name: "App", EntityModel: model}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "app", "notes", "n1", map[string]any{"title": "a"}); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.ExportSnapshot(ctx, admin, "app", 0)
	if err != nil {
		t.Fatal(err)
	}
	return svc, snap
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func applyCall(t *testing.T, snap domain.Snapshot) string {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"datasetId": "app", "snapshot": snap})
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"snapshots.apply","arguments":` + string(args) + `}}`
}

func TestMCPSnapshotApplySharesImportSlotsWithREST(t *testing.T) {
	svc, snap := snapshotFixture(t)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{BearerToken: "root", BearerGrants: []domain.Grant{{Dataset: "*", Role: domain.RoleAdmin, PII: true}}, Credentials: []httpapi.Credential{{Token: "root", ID: "root", MCPAccess: true, Grants: []domain.Grant{{Dataset: "*", Role: domain.RoleAdmin, PII: true}}}}, MaxSnapshotImports: 1}))
	apply := applyCall(t, snap)

	if got := call(h, "POST", "/mcp", "root", apply); !strings.Contains(got.Body.String(), "applied") {
		t.Fatalf("apply: %s", got.Body)
	}

	// Hold the only import slot the way a REST import does.
	release := httpapi.HoldImport(h)
	got := call(h, "POST", "/mcp", "root", apply)
	if !strings.Contains(got.Body.String(), "snapshot_import_busy") || got.Header().Get("Retry-After") != "1" {
		t.Fatalf("busy apply: %d %s %v", got.Code, got.Body, got.Header())
	}
	if rest := call(h, "POST", "/api/v1/datasets/app/snapshot", "root", string(mustJSON(t, snap))); rest.Code != http.StatusServiceUnavailable {
		t.Fatalf("rest busy: %d", rest.Code)
	}
	release()
	if got := call(h, "POST", "/mcp", "root", apply); !strings.Contains(got.Body.String(), "applied") {
		t.Fatalf("apply after release: %s", got.Body)
	}
}

func TestMCPSnapshotApplySizeLimit(t *testing.T) {
	svc, snap := snapshotFixture(t)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{BearerToken: "root", BearerGrants: []domain.Grant{{Dataset: "*", Role: domain.RoleAdmin, PII: true}}, Credentials: []httpapi.Credential{{Token: "root", ID: "root", MCPAccess: true, Grants: []domain.Grant{{Dataset: "*", Role: domain.RoleAdmin, PII: true}}}}, MaxSnapshotBytes: 64, MaxRequestBytes: 1 << 20}))
	got := call(h, "POST", "/mcp", "root", applyCall(t, snap))
	if !strings.Contains(got.Body.String(), "payload_too_large") || !strings.Contains(got.Body.String(), "-32013") {
		t.Fatalf("size limit: %s", got.Body)
	}
}

func TestMCPSnapshotExportSharesExportSlotsWithREST(t *testing.T) {
	svc, _ := snapshotFixture(t)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{BearerToken: "root", BearerGrants: []domain.Grant{{Dataset: "*", Role: domain.RoleAdmin, PII: true}}, Credentials: []httpapi.Credential{{Token: "root", ID: "root", MCPAccess: true, Grants: []domain.Grant{{Dataset: "*", Role: domain.RoleAdmin, PII: true}}}}, MaxSnapshotExports: 1, SnapshotExportWait: 1}))
	export := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"snapshots.export","arguments":{"datasetId":"app"}}}`
	if got := call(h, "POST", "/mcp", "root", export); !strings.Contains(got.Body.String(), "app") || strings.Contains(got.Body.String(), "error") {
		t.Fatalf("export: %s", got.Body)
	}
	release := httpapi.HoldExport(h)
	got := call(h, "POST", "/mcp", "root", export)
	if !strings.Contains(got.Body.String(), "snapshot_export_busy") || got.Header().Get("Retry-After") != "1" {
		t.Fatalf("busy export: %s %v", got.Body, got.Header())
	}
	delta := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"snapshots.export","arguments":{"datasetId":"app","since":1}}}`
	if got := call(h, "POST", "/mcp", "root", delta); strings.Contains(got.Body.String(), "snapshot_export_busy") || strings.Contains(got.Body.String(), "error") {
		t.Fatalf("delta export waited for a slot: %s", got.Body)
	}
	release()
}
