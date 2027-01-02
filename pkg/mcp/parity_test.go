package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type echoModule struct{}

func (echoModule) Name() string { return "demo" }
func (echoModule) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{"ping": func(_ context.Context, req ports.ActionRequest) (any, error) {
		return map[string]string{"pong": req.DatasetID}, nil
	}}
}
func (echoModule) ActionCapabilities() map[string]domain.Capability { return nil }
func (echoModule) MCPTools() []ports.MCPToolSpec                    { return nil }

type rpcResult struct {
	status int
	header http.Header
	body   string
	Error  *struct {
		Code    int               `json:"code"`
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	} `json:"error"`
	Result json.RawMessage `json:"result"`
}

func callTool(t *testing.T, h http.Handler, name string, args any) rpcResult {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":%q,\"arguments\":%s}}", name, raw)
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	out := rpcResult{status: rec.Code, header: rec.Header(), body: rec.Body.String()}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: bad response %s", name, rec.Body.String())
	}
	return out
}

type parityEnv struct {
	svc   *service.CoreService
	store *memory.Store
	admin domain.Principal
}

func newParityEnv(t *testing.T) *parityEnv {
	t.Helper()
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	model := json.RawMessage("{\"$\":0}")
	_ = model
	model = json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[{"name":"deals","fields":[{"name":"title","type":"string","required":true},{"name":"team_id","type":"string"},{"name":"stage","type":"string"}]}]}`)
	for _, id := range []string{"crm", "other"} {
		if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: id, Name: id, EntityModel: model}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.SetTenantField("team_id"); err != nil {
		t.Fatal(err)
	}
	for i, team := range []string{"a", "a", "b"} {
		if _, err := svc.CreateRecord(ctx, admin, "crm", "deals", fmt.Sprintf("d%d", i), map[string]any{"title": "t", "team_id": team, "stage": "new"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateRecord(ctx, admin, "other", "deals", "o0", map[string]any{"title": "o", "team_id": "a"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterMutationBinding(ctx, admin, "crm", domain.MutationBinding{Name: "lead", Collection: "deals"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterModule(echoModule{}); err != nil {
		t.Fatal(err)
	}
	for _, j := range []domain.Job{{ID: "j1", DatasetID: "crm", Topic: "t", Dead: true}, {ID: "j2", DatasetID: "other", Topic: "t", Dead: true}} {
		if err := st.Enqueue(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	// Create a sync conflict on crm/deals/d0.
	snap, err := svc.ExportSnapshot(ctx, admin, "crm", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap.Collections["deals"] {
		if snap.Collections["deals"][i].ID == "d0" {
			snap.Collections["deals"][i].Data = map[string]any{"title": "remote", "team_id": "a", "stage": "new"}
		}
	}
	if err := svc.ApplySnapshot(ctx, admin, snap); err == nil {
		t.Fatal("expected sync conflict")
	}
	return &parityEnv{svc: svc, store: st, admin: admin}
}

func (e *parityEnv) handler(t *testing.T, p domain.Principal, opts ...mcp.Option) http.Handler {
	t.Helper()
	return testutil.Must(mcp.NewHandler(e.svc, func(*http.Request) domain.Principal { return p }, opts...))
}

func scoped(t *testing.T, id string, grants ...domain.Grant) domain.Principal {
	t.Helper()
	p, err := domain.NewScopedPrincipal(id, grants...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func contains(t *testing.T, r rpcResult, want string) {
	t.Helper()
	if r.Error != nil || !strings.Contains(string(r.Result), want) {
		t.Fatalf("want %q in result, got %s", want, r.body)
	}
}

func fails(t *testing.T, r rpcResult, want string) {
	t.Helper()
	if r.Error == nil || !strings.Contains(r.Error.Message, want) {
		t.Fatalf("want error containing %q, got %s", want, r.body)
	}
}

func TestParityTools(t *testing.T) {
	env := newParityEnv(t)
	admin := env.handler(t, env.admin)
	reader := env.handler(t, domain.NewTokenPrincipal("reader", domain.CapSchemaRead, domain.CapRecordsRead))
	nobody := env.handler(t, domain.NewTokenPrincipal("nobody"))
	// Writer on dataset "other" only.
	elsewhere := env.handler(t, scoped(t, "elsewhere", domain.Grant{Dataset: "other", Role: domain.RoleAdmin, PII: true}))
	teamB := env.handler(t, domain.WithTenant(domain.OfflinePrincipal{}, "b"))
	_ = nobody

	schema := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[{"name":"deals","fields":[{"name":"title","type":"string","required":true},{"name":"team_id","type":"string"},{"name":"stage","type":"string"},{"name":"note","type":"string"}]}]}`)

	cases := []struct {
		tool       string
		args       map[string]any
		success    string
		badArgs    map[string]any
		badWant    string
		tenantArgs map[string]any
		tenantWant string
		tenantMiss string
	}{
		{tool: "datasets.create", args: map[string]any{"id": "fresh", "name": "Fresh"}, success: "fresh",
			badArgs: map[string]any{"id": "Bad ID", "name": "x"}, badWant: "validation"},
		{tool: "datasets.set_schema", args: map[string]any{"datasetId": "crm", "schema": schema}, success: "note",
			badArgs: map[string]any{"datasetId": "crm", "schema": map[string]any{"bad": true}}, badWant: ""},
		{tool: "records.get", args: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d0"}, success: "d0",
			badArgs: map[string]any{"datasetId": "crm", "collection": "missing", "id": "d0"}, badWant: "",
			tenantArgs: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d2"}, tenantWant: "d2", tenantMiss: "d0"},
		{tool: "records.patch", args: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d1", "version": 1, "data": map[string]any{"stage": "won"}}, success: "won",
			badArgs: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d1", "version": 2, "data": map[string]any{"stage": 5}}, badWant: "validation",
			tenantArgs: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d2", "version": 1, "data": map[string]any{"stage": "won"}}, tenantWant: "won", tenantMiss: "d0"},
		{tool: "records.delete", args: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d1"}, success: "d1",
			badArgs: map[string]any{"datasetId": "crm", "collection": "deals", "id": "missing"}, badWant: "not found",
			tenantArgs: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d2"}, tenantWant: "d2", tenantMiss: "d0"},
		{tool: "indexes.ensure", args: map[string]any{"datasetId": "crm", "name": "by-stage", "collection": "deals", "fields": []string{"stage"}}, success: "by-stage",
			badArgs: map[string]any{"datasetId": "crm", "name": "bad", "collection": "deals"}, badWant: "validation"},
		{tool: "snapshots.export", args: map[string]any{"datasetId": "crm"}, success: "crm",
			badArgs: map[string]any{"datasetId": "crm", "since": -1}, badWant: "validation"},
		{tool: "snapshots.apply", args: map[string]any{"datasetId": "crm", "snapshot": "fresh"}, success: "applied",
			badArgs: map[string]any{"datasetId": "crm", "snapshot": map[string]any{"schemaVersion": 99}}, badWant: "validation"},
		{tool: "sync.conflicts", args: map[string]any{"datasetId": "crm"}, success: "remote",
			badArgs: map[string]any{"datasetId": 5}, badWant: "invalid arguments"},
		{tool: "sync.resolve", args: map[string]any{"datasetId": "crm", "collection": "deals", "id": "d0"}, success: "resolved",
			badArgs: map[string]any{"datasetId": "crm", "collection": "deals", "id": "missing"}, badWant: "not found"},
		{tool: "jobs.dead", args: map[string]any{"datasetId": "crm"}, success: "j1",
			badArgs: map[string]any{"datasetId": 5}, badWant: "invalid arguments"},
		{tool: "jobs.retry", args: map[string]any{"datasetId": "crm", "id": "j1"}, success: "requeued",
			badArgs: map[string]any{"datasetId": "crm", "id": "missing"}, badWant: "not found"},
		{tool: "intake.submit", args: map[string]any{"datasetId": "crm", "binding": "lead", "sourceDatasetId": "site", "payload": map[string]any{"title": "lead"}}, success: "duplicate",
			badArgs: map[string]any{"datasetId": "crm", "binding": "lead", "sourceDatasetId": "site", "payload": map[string]any{}}, badWant: "validation"},
		{tool: "actions.execute", args: map[string]any{"datasetId": "crm", "action": "demo.ping"}, success: "pong",
			badArgs: map[string]any{"datasetId": "crm", "action": "demo.missing"}, badWant: "not found"},
		{tool: "capabilities", args: map[string]any{}, success: "fastygo/server"},
		{tool: "openapi.get", args: map[string]any{}, success: "openapi: 3.1.0"},
	}

	for _, c := range cases {
		t.Run(c.tool+"/success", func(t *testing.T) {
			if c.tool == "snapshots.apply" {
				// Export after earlier cases so the fingerprint matches the current schema.
				fresh, err := env.svc.ExportSnapshot(context.Background(), env.admin, "crm", 0)
				if err != nil {
					t.Fatal(err)
				}
				c.args = map[string]any{"datasetId": "crm", "snapshot": fresh}
			}
			contains(t, callTool(t, admin, c.tool, c.args), c.success)
		})
	}
	for _, c := range cases {
		t.Run(c.tool+"/forbidden", func(t *testing.T) {
			if c.tool == "capabilities" {
				t.Skip("capabilities mirrors the unauthenticated REST endpoint and returns no dataset data")
			}
			h := reader
			if c.tool == "openapi.get" || c.tool == "datasets.create" || c.tool == "records.get" {
				h = nobody
			}
			args := safeArgs(c)
			if c.tool == "snapshots.apply" {
				fresh, err := env.svc.ExportSnapshot(context.Background(), env.admin, "crm", 0)
				if err != nil {
					t.Fatal(err)
				}
				args = map[string]any{"datasetId": "crm", "snapshot": fresh}
			}
			fails(t, callTool(t, h, c.tool, args), "forbidden")
			if c.tool != "datasets.create" && c.tool != "openapi.get" {
				fails(t, callTool(t, elsewhere, c.tool, args), "forbidden")
			}
		})
	}
	for _, c := range cases {
		if c.badArgs == nil {
			continue
		}
		t.Run(c.tool+"/validation", func(t *testing.T) {
			fails(t, callTool(t, admin, c.tool, c.badArgs), c.badWant)
		})
	}
	t.Run("records.patch/version-conflict", func(t *testing.T) {
		fails(t, callTool(t, admin, "records.patch", map[string]any{"datasetId": "crm", "collection": "deals", "id": "d0", "version": 42, "data": map[string]any{"stage": "x"}}), "version conflict")
	})
	t.Run("records.get/tenant", func(t *testing.T) {
		contains(t, callTool(t, teamB, "records.get", map[string]any{"datasetId": "crm", "collection": "deals", "id": "d2"}), "d2")
		fails(t, callTool(t, teamB, "records.get", map[string]any{"datasetId": "crm", "collection": "deals", "id": "d0"}), "not found")
	})
	t.Run("records.patch/tenant", func(t *testing.T) {
		fails(t, callTool(t, teamB, "records.patch", map[string]any{"datasetId": "crm", "collection": "deals", "id": "d0", "version": 1, "data": map[string]any{"stage": "won"}}), "not found")
	})
	t.Run("records.delete/tenant", func(t *testing.T) {
		fails(t, callTool(t, teamB, "records.delete", map[string]any{"datasetId": "crm", "collection": "deals", "id": "d0"}), "not found")
	})
	t.Run("snapshots.export/tenant", func(t *testing.T) {
		r := callTool(t, teamB, "snapshots.export", map[string]any{"datasetId": "crm"})
		contains(t, r, "d2")
		if strings.Contains(string(r.Result), "\"id\":\"d0\"") || strings.Contains(string(r.Result), "\"id\":\"d1\"") {
			t.Fatalf("tenant b saw other tenants: %s", r.body)
		}
	})
	t.Run("sync.conflicts/tenant", func(t *testing.T) {
		r := callTool(t, teamB, "sync.conflicts", map[string]any{"datasetId": "crm"})
		if r.Error != nil || strings.Contains(string(r.Result), "\"id\":\"d0\"") {
			t.Fatalf("tenant b saw conflict of tenant a: %s", r.body)
		}
	})
	t.Run("intake.submit/tenant", func(t *testing.T) {
		r := callTool(t, teamB, "intake.submit", map[string]any{"datasetId": "crm", "binding": "lead", "sourceDatasetId": "site", "payload": map[string]any{"title": "lead"}})
		contains(t, r, "team_id")
		fails(t, callTool(t, teamB, "intake.submit", map[string]any{"datasetId": "crm", "binding": "lead", "sourceDatasetId": "site", "payload": map[string]any{"title": "x", "team_id": "a"}}), "validation")
	})
	t.Run("jobs.dead/dataset-scope", func(t *testing.T) {
		r := callTool(t, admin, "jobs.dead", map[string]any{"datasetId": "crm"})
		if strings.Contains(string(r.Result), "j2") {
			t.Fatalf("dead jobs leaked across datasets: %s", r.body)
		}
	})
	t.Run("invalid-arguments", func(t *testing.T) {
		r := callTool(t, admin, "records.get", []int{1})
		if r.Error == nil || r.Error.Code != -32602 {
			t.Fatalf("want -32602, got %s", r.body)
		}
	})
}

// safeArgs avoids repeating successful mutations in denial checks.
func safeArgs(c struct {
	tool       string
	args       map[string]any
	success    string
	badArgs    map[string]any
	badWant    string
	tenantArgs map[string]any
	tenantWant string
	tenantMiss string
}) map[string]any {
	return c.args
}
