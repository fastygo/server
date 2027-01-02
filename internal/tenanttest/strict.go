package tenanttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

const strictModel = `{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"crm","collections":[
{"name":"unknown","fields":[{"name":"title","type":"string"},{"name":"tenant_id","type":"string"}]},
{"name":"empty","fields":[{"name":"title","type":"string"}]},
{"name":"deals","fields":[{"name":"title","type":"string"},{"name":"tenant_id","type":"string"}]},
{"name":"contacts","fields":[{"name":"title","type":"string"}]},
{"name":"audit_log","fields":[{"name":"title","type":"string"}]}]}`

type strictModule struct {
	svc *service.CoreService
	st  ports.Store
}

func (strictModule) Name() string { return "strict" }
func (m strictModule) Actions() map[string]ports.ActionHandler {
	read := func(direct bool) ports.ActionHandler {
		return func(ctx context.Context, req ports.ActionRequest) (any, error) {
			var in struct {
				Collection string `json:"collection"`
			}
			if err := json.Unmarshal(req.Input, &in); err != nil {
				return nil, err
			}
			if direct {
				return m.st.ListRecords(ctx, req.DatasetID, in.Collection)
			}
			return m.svc.ListRecords(ctx, domain.OfflinePrincipal{}, req.DatasetID, in.Collection)
		}
	}
	return map[string]ports.ActionHandler{"read": read(false), "direct": read(true)}
}
func (strictModule) ActionCapabilities() map[string]domain.Capability { return nil }
func (strictModule) MCPTools() []ports.MCPToolSpec {
	return []ports.MCPToolSpec{{Name: "strict.read", Action: "strict.read", RequiredCap: domain.CapActionsExecute}}
}

// RunStrictCollections checks fail-closed tenant mode and tenant-scoped index lookups.
func RunStrictCollections(t *testing.T, open func(*testing.T) ports.Store) {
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
	const ds = "stricttest"
	_, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: ds, Name: ds, EntityModel: json.RawMessage(strictModel)})
	must(err)
	t.Cleanup(func() { _ = st.DeleteDataset(context.Background(), ds) })

	cols := []string{"unknown", "deals", "contacts", "audit_log"}
	for _, col := range cols {
		must(svc.EnsureIndex(ctx, admin, ds, domain.FieldIndex(col, "title")))
		for _, id := range []string{"a", "b"} {
			data := map[string]any{"title": "same"}
			if col == "unknown" || col == "deals" {
				data["tenant_id"] = id
			}
			_, err := svc.CreateRecord(ctx, admin, ds, col, id, data)
			must(err)
		}
	}
	must(svc.EnsureIndex(ctx, admin, ds, domain.FieldIndex("empty", "title")))
	must(svc.RegisterMutationBinding(ctx, admin, ds, domain.MutationBinding{Name: "unknown", Collection: "unknown"}))
	must(svc.RegisterModule(strictModule{svc: svc, st: st}))

	tenant := domain.WithTenant(domain.NewTokenPrincipal("a", domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapMutationIntake, domain.CapActionsExecute), "a")
	reader := domain.NewTokenPrincipal("reader", domain.CapRecordsRead)

	// LookupIndex derives the tenant from the principal, without a pre-scoped context.
	checkIndex := func(name string, c context.Context, p domain.Principal, col string, want int) {
		t.Helper()
		rows, err := svc.LookupIndex(c, p, ds, col, domain.FieldIndexName("title"), "same")
		if err != nil || len(rows) != want {
			t.Fatalf("%s index %s: got %d records, want %d, err %v", name, col, len(rows), want, err)
		}
		if name == "tenant deals" && rows[0].ID != "a" {
			t.Fatalf("index returned another tenant's record: %+v", rows[0])
		}
	}
	checkIndex("tenant deals", ctx, tenant, "deals", 1)
	checkIndex("admin", ctx, admin, "deals", 2)
	checkIndex("reader", ctx, reader, "deals", 2)
	checkIndex("inherited context", domain.WithTenantScope(ctx, domain.TenantScope{ID: "b"}), admin, "deals", 1)

	must(svc.SetTenantField(""))
	must(svc.SetCollectionTenantField(ds, "deals", "tenant_id"))
	must(svc.SetCollectionShared(ds, "contacts"))
	must(svc.SetCollectionTenantField(ds, "audit_log", ""))

	call := func(p domain.Principal, name string, args map[string]any) (json.RawMessage, string) {
		t.Helper()
		h := testutil.Must(mcp.NewHandler(svc, func(*http.Request) domain.Principal { return p }))
		args["datasetId"] = ds
		req, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		must(err)
		out := rpc(t, h, string(req))
		var resp struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		must(json.Unmarshal([]byte(out), &resp))
		if resp.Error != nil {
			if len(resp.Result) > 0 && string(resp.Result) != "null" {
				t.Fatalf("MCP returned both error and result: %s", out)
			}
			return nil, resp.Error.Message
		}
		return resp.Result, ""
	}
	action := func(p domain.Principal, name, col string) error {
		input, err := json.Marshal(map[string]string{"collection": col})
		must(err)
		_, err = svc.ExecuteAction(ctx, p, ds, "strict."+name, input)
		return err
	}
	rejected := func(what string, err error, col string) {
		t.Helper()
		if !errors.Is(err, domain.ErrTenantUnconfigured) {
			t.Errorf("%s: got %v, want ErrTenantUnconfigured", what, err)
			return
		}
		if !strings.Contains(err.Error(), ds) || !strings.Contains(err.Error(), col) {
			t.Errorf("%s: error does not name dataset and collection: %v", what, err)
		}
	}
	listCount := func(what string, p domain.Principal, col string, want int) {
		t.Helper()
		rows, err := svc.ListRecords(ctx, p, ds, col)
		if err != nil || len(rows) != want {
			t.Fatalf("%s list %s: got %d records, want %d, err %v", what, col, len(rows), want, err)
		}
	}

	t.Run("off by default", func(t *testing.T) {
		listCount("strict off", tenant, "unknown", 2)
		checkIndex("strict off", ctx, tenant, "unknown", 2)
		must(action(tenant, "read", "unknown"))
		if _, e := call(tenant, "records.list", map[string]any{"collection": "unknown"}); e != "" {
			t.Fatal(e)
		}
	})

	svc.SetTenantStrict(true)

	t.Run("unconfigured rejected", func(t *testing.T) {
		for _, col := range []string{"unknown", "empty"} {
			rows, err := svc.ListRecords(ctx, tenant, ds, col)
			rejected("list", err, col)
			if len(rows) != 0 {
				t.Errorf("list leaked records: %+v", rows)
			}
			_, err = svc.GetRecord(ctx, tenant, ds, col, "a")
			rejected("get", err, col)
			_, err = svc.ListRecordsQuery(ctx, tenant, ds, col, domain.ListQuery{Limit: 1})
			rejected("list query", err, col)
			_, err = svc.QueryRecords(ctx, tenant, ds, col, domain.Query{})
			rejected("query", err, col)
			_, err = svc.LookupIndex(ctx, tenant, ds, col, domain.FieldIndexName("title"), "same")
			rejected("index", err, col)
			_, err = svc.LookupIndex(ctx, tenant, ds, col, domain.FieldIndexName("title"), "")
			rejected("index with empty key", err, col)
			_, err = svc.CreateRecord(ctx, tenant, ds, col, "new", map[string]any{"title": "same"})
			rejected("create", err, col)
			_, err = svc.PatchRecord(ctx, tenant, ds, col, "a", map[string]any{"title": "changed"}, 1)
			rejected("patch", err, col)
			_, err = svc.DeleteRecord(ctx, tenant, ds, col, "a")
			rejected("delete", err, col)
			rejected("action", action(tenant, "read", col), col)
			rejected("direct store action", action(tenant, "direct", col), col)

			for _, req := range []struct {
				name string
				args map[string]any
			}{
				{"records.list", map[string]any{"collection": col}},
				{"records.list", map[string]any{"collection": col, "limit": 1}},
				{"records.query", map[string]any{"collection": col}},
				{"records.create", map[string]any{"collection": col, "id": "mcp", "data": map[string]any{"title": "same"}}},
				{"strict.read", map[string]any{"input": map[string]any{"collection": col}}},
			} {
				res, e := call(tenant, req.name, req.args)
				if !strings.Contains(e, domain.ErrTenantUnconfigured.Error()) || !strings.Contains(e, ds) || !strings.Contains(e, col) {
					t.Errorf("MCP %s %s: error %q, result %s", req.name, col, e, res)
				}
			}

			direct := domain.WithTenantScope(ctx, domain.TenantScope{ID: "a", DisableDefaultField: true, Strict: true})
			_, err = st.ListRecords(direct, ds, col)
			rejected("store list", err, col)
			_, err = st.GetRecord(direct, ds, col, "a")
			rejected("store get", err, col)
			_, err = st.CreateRecord(direct, dsRecord(ds, col, "store", 0))
			rejected("store create", err, col)
			_, err = st.UpdateRecord(direct, dsRecord(ds, col, "a", 1), 1)
			rejected("store update", err, col)
			_, err = st.DeleteRecord(direct, ds, col, "a")
			rejected("store delete", err, col)
			_, err = st.(ports.QueryStore).QueryRecords(direct, ds, col, domain.Query{})
			rejected("store query", err, col)
			key, _ := domain.FieldIndex(col, "title").LookupKey("same")
			_, err = st.(ports.IndexStore).LookupIndex(direct, ds, col, domain.FieldIndexName("title"), key)
			rejected("store index", err, col)
		}
		_, _, err := svc.SubmitIntake(ctx, tenant, ds, "unknown", domain.IntakeEnvelope{SourceDatasetID: "site", IdempotencyKey: "k", Payload: map[string]any{"title": "same"}})
		rejected("intake", err, "unknown")

		rows, err := st.ListRecords(ctx, ds, "unknown")
		must(err)
		if len(rows) != 2 {
			t.Fatalf("rejected writes changed stored records: %+v", rows)
		}
		for _, r := range rows {
			if r.Version != 1 || r.Data["title"] != "same" {
				t.Fatalf("rejected write changed record: %+v", r)
			}
		}
	})

	t.Run("configured collections work", func(t *testing.T) {
		listCount("strict tenant", tenant, "deals", 1)
		listCount("strict tenant", tenant, "contacts", 2)
		listCount("strict tenant", tenant, "audit_log", 2)
		checkIndex("tenant deals", ctx, tenant, "deals", 1)
		checkIndex("shared", ctx, tenant, "contacts", 2)
		for _, col := range []string{"deals", "contacts", "audit_log"} {
			must(action(tenant, "read", col))
			must(action(tenant, "direct", col))
			if _, e := call(tenant, "records.list", map[string]any{"collection": col}); e != "" {
				t.Fatal(e)
			}
			rec, err := svc.CreateRecord(ctx, tenant, ds, col, "own", map[string]any{"title": "new"})
			must(err)
			rec, err = svc.PatchRecord(ctx, tenant, ds, col, "own", map[string]any{"title": "edited"}, rec.Version)
			must(err)
			_, err = svc.DeleteRecord(ctx, tenant, ds, col, rec.ID)
			must(err)
		}
		_, err := svc.GetRecord(ctx, tenant, ds, "deals", "b")
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("foreign tenant record: %v", err)
		}
	})

	t.Run("non-tenant principals unaffected", func(t *testing.T) {
		listCount("admin", admin, "unknown", 2)
		listCount("reader", reader, "unknown", 2)
		must(action(admin, "read", "unknown"))
		must(action(admin, "direct", "unknown"))
		if _, e := call(admin, "records.list", map[string]any{"collection": "unknown"}); e != "" {
			t.Fatal(e)
		}
		rec, err := svc.CreateRecord(ctx, admin, ds, "unknown", "admin", map[string]any{"title": "admin"})
		must(err)
		_, err = svc.PatchRecord(ctx, admin, ds, "unknown", rec.ID, map[string]any{"title": "admin2"}, rec.Version)
		must(err)
		_, err = svc.DeleteRecord(ctx, admin, ds, "unknown", rec.ID)
		must(err)
	})

	t.Run("defaults and disabling", func(t *testing.T) {
		// A non-empty default field configures every collection without an override.
		must(svc.SetTenantField("tenant_id"))
		listCount("default field", tenant, "unknown", 1)
		listCount("explicitly shared", tenant, "contacts", 2)
		must(svc.SetTenantField(""))
		_, err := svc.ListRecords(ctx, tenant, ds, "unknown")
		rejected("default disabled", err, "unknown")

		// Explicitly sharing a previously unconfigured collection allows it.
		must(svc.SetCollectionShared(ds, "unknown"))
		listCount("now shared", tenant, "unknown", 2)

		svc.SetTenantStrict(false)
		listCount("strict disabled", tenant, "empty", 0)
		_, err = svc.GetRecord(ctx, tenant, ds, "deals", "b")
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(fmt.Errorf("scoped isolation after disabling strict: %v", err))
		}
	})
}

func dsRecord(ds, col, id string, version int64) domain.Record {
	return domain.Record{ID: id, DatasetID: ds, Collection: col, Version: version, Data: map[string]any{"title": "same"}}
}
