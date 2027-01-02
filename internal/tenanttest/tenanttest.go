// Package tenanttest runs the shared-collection service and MCP scenario
// inside each storage driver's own test package, so live databases are not
// used concurrently by different packages.
package tenanttest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

const sharedTenantModel = `{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[
{"name":"contacts","fields":[{"name":"title","type":"string","required":true}]},
{"name":"audit_log","fields":[{"name":"title","type":"string","required":true}]},
{"name":"directory","fields":[{"name":"title","type":"string","required":true},{"name":"tenant_id","type":"string"}]},
{"name":"deals","fields":[{"name":"title","type":"string","required":true},{"name":"tenant_id","type":"string"}]},
{"name":"leads","fields":[{"name":"title","type":"string","required":true},{"name":"team_id","type":"string"}]}]}`

// RunSharedCollections checks every way to share collections across tenants.
func RunSharedCollections(t *testing.T, open func(*testing.T) ports.Store) {
	shared := []string{"contacts", "audit_log", "directory"}
	modes := []struct {
		name      string
		configure func(*service.CoreService, string, string) error
	}{
		{"SetCollectionShared", func(s *service.CoreService, ds, col string) error {
			return s.SetCollectionShared(ds, col)
		}},
		{"EmptyCollectionField", func(s *service.CoreService, ds, col string) error {
			return s.SetCollectionTenantField(ds, col, "")
		}},
		{"DisabledDefault", nil},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			t.Cleanup(func() { st.Close() })
			svc := service.NewCoreService(st, st, st, st, st)
			admin := domain.OfflinePrincipal{}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			const ds, other = "sharedtest", "sharedtest-other"
			for _, id := range []string{ds, other} {
				_, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: id, Name: id, EntityModel: json.RawMessage(sharedTenantModel)})
				must(err)
				t.Cleanup(func() { _ = st.DeleteDataset(context.Background(), id) })
				_, err = svc.CreateRecord(ctx, admin, id, "deals", "a", map[string]any{"title": "deal", "tenant_id": "a"})
				must(err)
				_, err = svc.CreateRecord(ctx, admin, id, "deals", "b", map[string]any{"title": "deal", "tenant_id": "b"})
				must(err)
				must(svc.SetCollectionTenantField(id, "deals", "tenant_id"))
			}
			must(svc.SetCollectionTenantField(ds, "leads", "team_id"))

			for i := 0; i < 5; i++ {
				title := "contact"
				for _, col := range []string{"contacts", "directory"} {
					data := map[string]any{"title": title}
					if col == "directory" && i < 2 {
						data["tenant_id"] = []string{"a", "b"}[i]
					}
					_, err := svc.CreateRecord(ctx, admin, ds, col, fmt.Sprintf("c%d", i), data)
					must(err)
				}
			}

			if mode.configure == nil {
				must(svc.SetTenantField(""))
			} else {
				for _, col := range shared {
					// Configuring a tenant field first also verifies that sharing overrides it.
					must(svc.SetCollectionTenantField(ds, col, "tenant_id"))
					must(mode.configure(svc, ds, col))
				}
			}
			pa := domain.WithTenant(domain.NewTokenPrincipal("a", domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapMutationIntake, domain.CapActionsExecute), "a")
			pb := domain.WithTenant(domain.NewTokenPrincipal("b", domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapMutationIntake, domain.CapActionsExecute), "b")
			count := func(what string, rows []domain.Record, err error, want int) {
				t.Helper()
				if err != nil || len(rows) != want {
					t.Fatalf("%s: got %d records, want %d, err %v", what, len(rows), want, err)
				}
			}
			expect := func(what string, err, want error) {
				t.Helper()
				if !errors.Is(err, want) {
					t.Fatalf("%s: got %v, want %v", what, err, want)
				}
			}

			for _, col := range []string{"contacts", "directory"} {
				for _, p := range []domain.Principal{pa, pb} {
					rows, err := svc.ListRecords(ctx, p, ds, col)
					count("list "+col, rows, err, 5)
					page, err := svc.ListRecordsQuery(ctx, p, ds, col, domain.ListQuery{Filters: []domain.Eq{{Field: "title", Value: "contact"}}})
					count("list query "+col, page.Records, err, 5)
					page, err = svc.ListRecordsQuery(ctx, p, ds, col, domain.ListQuery{Limit: 2})
					count("list query page "+col, page.Records, err, 2)
					if page.NextCursor == "" {
						t.Fatalf("list query %s: missing next cursor", col)
					}
					page, err = svc.QueryRecords(ctx, p, ds, col, domain.Query{})
					count("query "+col, page.Records, err, 5)
					for i := 0; i < 5; i++ {
						_, err := svc.GetRecord(ctx, p, ds, col, fmt.Sprintf("c%d", i))
						must(err)
					}
				}
			}

			audit, err := svc.CreateRecord(ctx, pa, ds, "audit_log", "audit1", map[string]any{"title": "created"})
			must(err)
			if _, present := audit.Data["tenant_id"]; present {
				t.Fatalf("audit log was stamped: %+v", audit.Data)
			}
			_, err = svc.GetRecord(ctx, pb, ds, "audit_log", "audit1")
			must(err)

			must(svc.RegisterMutationBinding(ctx, admin, ds, domain.MutationBinding{Name: "audit", Collection: "audit_log"}))
			in, _, err := svc.SubmitIntake(ctx, pb, ds, "audit", domain.IntakeEnvelope{SourceDatasetID: "site", Payload: map[string]any{"title": "intake"}})
			must(err)
			if _, present := in.Data["tenant_id"]; present {
				t.Fatalf("shared intake was stamped: %+v", in.Data)
			}

			// A shared collection ignores tenant rules even when it has a field named tenant_id.
			d, err := svc.CreateRecord(ctx, pa, ds, "directory", "new", map[string]any{"title": "new"})
			must(err)
			if _, present := d.Data["tenant_id"]; present {
				t.Fatalf("shared record was stamped: %+v", d.Data)
			}
			d, err = svc.CreateRecord(ctx, pa, ds, "directory", "explicit", map[string]any{"title": "explicit", "tenant_id": "b"})
			must(err)
			if d.Data["tenant_id"] != "b" {
				t.Fatalf("shared record value changed: %+v", d.Data)
			}
			d, err = svc.PatchRecord(ctx, pa, ds, "directory", "c1", map[string]any{"tenant_id": "c"}, 1)
			must(err)
			if d.Data["tenant_id"] != "c" {
				t.Fatalf("shared patch: %+v", d.Data)
			}
			d.Data = map[string]any{"title": "direct", "tenant_id": "z"}
			scope := domain.TenantScope{ID: "a", Fields: map[string]string{ds + "/directory": ""}}
			_, err = st.UpdateRecord(domain.WithTenantScope(ctx, scope), d, d.Version)
			must(err)
			_, err = svc.DeleteRecord(ctx, pb, ds, "directory", "new")
			must(err)

			// MCP uses the same rules.
			h := testutil.Must(mcp.NewHandler(svc, func(*http.Request) domain.Principal { return pa }))
			call := func(name string, args map[string]any) json.RawMessage {
				t.Helper()
				args["datasetId"] = ds
				req, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
				must(err)
				out := rpc(t, h, string(req))
				var resp struct {
					Result json.RawMessage `json:"result"`
					Error  json.RawMessage `json:"error"`
				}
				must(json.Unmarshal([]byte(out), &resp))
				if len(resp.Error) > 0 && string(resp.Error) != "null" {
					t.Fatalf("MCP %s: %s", name, out)
				}
				return resp.Result
			}
			mcpCount := func(name string, args map[string]any, want int) {
				t.Helper()
				var res struct {
					Records []domain.Record `json:"records"`
				}
				must(json.Unmarshal(call(name, args), &res))
				count("MCP "+name, res.Records, nil, want)
			}
			mcpCount("records.list", map[string]any{"collection": "contacts"}, 5)
			mcpCount("records.list", map[string]any{"collection": "contacts", "limit": 10}, 5)
			mcpCount("records.query", map[string]any{"collection": "directory"}, 6)
			mcpCount("records.list", map[string]any{"collection": "deals"}, 1)
			mcpCount("records.list", map[string]any{"collection": "deals", "limit": 10}, 1)
			mcpCount("records.query", map[string]any{"collection": "deals"}, 1)
			call("records.create", map[string]any{"collection": "audit_log", "id": "mcp-audit", "data": map[string]any{"title": "mcp"}})
			mc, err := st.GetRecord(ctx, ds, "audit_log", "mcp-audit")
			must(err)
			if _, present := mc.Data["tenant_id"]; present {
				t.Fatalf("MCP shared create was stamped: %+v", mc.Data)
			}
			call("records.create", map[string]any{"collection": "deals", "id": "mcp-deal", "data": map[string]any{"title": "mcp"}})
			mc, err = st.GetRecord(ctx, ds, "deals", "mcp-deal")
			must(err)
			if mc.Data["tenant_id"] != "a" {
				t.Fatalf("MCP scoped create: %+v", mc.Data)
			}

			// Scoped collections stay isolated, including module actions that use the action context.
			rows, err := svc.ListRecords(ctx, pb, ds, "deals")
			count("tenant b deals", rows, err, 1)
			if rows[0].ID != "b" {
				t.Fatalf("tenant b deal: %+v", rows[0])
			}
			_, err = svc.GetRecord(ctx, pa, ds, "deals", "b")
			expect("get foreign deal", err, domain.ErrNotFound)
			_, err = svc.PatchRecord(ctx, pa, ds, "deals", "b", map[string]any{"title": "x"}, 1)
			expect("patch foreign deal", err, domain.ErrNotFound)
			_, err = svc.DeleteRecord(ctx, pa, ds, "deals", "b")
			expect("delete foreign deal", err, domain.ErrNotFound)
			_, err = svc.PatchRecord(ctx, pa, ds, "deals", "a", map[string]any{"tenant_id": "b"}, 1)
			expect("patch scoped tenant", err, domain.ErrValidation)
			_, err = svc.CreateRecord(ctx, pa, ds, "deals", "foreign", map[string]any{"title": "x", "tenant_id": "b"})
			expect("create foreign deal", err, domain.ErrValidation)
			lead, err := svc.CreateRecord(ctx, pa, ds, "leads", "l1", map[string]any{"title": "lead"})
			must(err)
			if lead.Data["team_id"] != "a" {
				t.Fatalf("custom tenant field: %+v", lead.Data)
			}

			must(svc.RegisterModule(actionModule{svc: svc}))
			action := func(col, id string) error {
				input, err := json.Marshal(map[string]string{"collection": col, "id": id})
				must(err)
				_, err = svc.ExecuteAction(ctx, pa, ds, "shared.read", input)
				return err
			}
			must(action("contacts", "c0"))
			expect("action foreign deal", action("deals", "b"), domain.ErrNotFound)

			// Configuration is per dataset.
			_, err = svc.CreateRecord(ctx, admin, other, "contacts", "c0", map[string]any{"title": "other"})
			must(err)
			rows, err = svc.ListRecords(ctx, pa, other, "contacts")
			if mode.configure == nil {
				count("other dataset shared by disabled default", rows, err, 1)
			} else {
				count("other dataset still scoped by default", rows, err, 0)
			}

			// The last configuration call wins, and re-enabling the default restores it.
			must(svc.SetCollectionTenantField(ds, "deals", ""))
			_, err = svc.GetRecord(ctx, pa, ds, "deals", "b")
			must(err)
			must(svc.SetCollectionShared(ds, "deals"))
			must(svc.SetCollectionTenantField(ds, "deals", "tenant_id"))
			_, err = svc.GetRecord(ctx, pa, ds, "deals", "b")
			expect("deal scoped again", err, domain.ErrNotFound)

			must(svc.SetCollectionShared(ds, "contacts"))
			must(svc.SetTenantField(""))
			must(svc.SetTenantField("tenant_id"))
			rows, err = svc.ListRecords(ctx, pa, other, "contacts")
			count("default restored", rows, err, 0)
			rows, err = svc.ListRecords(ctx, pa, ds, "contacts")
			count("explicit shared after default restored", rows, err, 5)

			expect("invalid default", svc.SetTenantField("bad field"), domain.ErrValidation)
			expect("invalid collection field", svc.SetCollectionTenantField(ds, "deals", "bad field"), domain.ErrValidation)
			_, err = svc.GetRecord(ctx, pa, ds, "deals", "b")
			expect("invalid configuration changed nothing", err, domain.ErrNotFound)

			reader := domain.WithTenant(domain.NewTokenPrincipal("reader", domain.CapRecordsRead), "a")
			_, err = svc.CreateRecord(ctx, reader, ds, "audit_log", "denied", map[string]any{"title": "denied"})
			expect("shared collection still needs write capability", err, domain.ErrForbidden)
		})
	}
}

type actionModule struct{ svc *service.CoreService }

func (actionModule) Name() string { return "shared" }
func (m actionModule) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{
		"read": func(ctx context.Context, req ports.ActionRequest) (any, error) {
			var in struct {
				Collection string `json:"collection"`
				ID         string `json:"id"`
			}
			if err := json.Unmarshal(req.Input, &in); err != nil {
				return nil, err
			}
			return m.svc.GetRecord(ctx, domain.OfflinePrincipal{}, req.DatasetID, in.Collection, in.ID)
		},
	}
}
func (actionModule) ActionCapabilities() map[string]domain.Capability { return nil }
func (actionModule) MCPTools() []ports.MCPToolSpec                    { return nil }

func rpc(t *testing.T, h http.Handler, body string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	return rec.Body.String()
}
