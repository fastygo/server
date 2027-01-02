package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestQueryOverRESTAndMCP(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"m","collections":[{"name":"items","fields":[{"name":"k","type":"string"},{"name":"e","type":"email"}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "a", Name: "a", EntityModel: model}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "2", "3"} {
		if _, err := svc.CreateRecord(ctx, admin, "a", "items", id, map[string]any{"k": "v", "e": "x@y.z"}); err != nil {
			t.Fatal(err)
		}
	}
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}))
	if got := call(h, "POST", "/api/v1/datasets/a/indexes", "", `{"name":"field_k","collection":"items","fields":["k"]}`); got.Code != 201 {
		t.Fatalf("index: %d %s", got.Code, got.Body)
	}
	if !svc.HasIndex(ctx, "a", "items", "field_k") || svc.HasIndex(ctx, "a", "items", "nope") {
		t.Fatal("HasIndex")
	}
	base := "/api/v1/datasets/a/collections/items/records"
	got := call(h, "GET", base+"?limit=2&filter.k=v", "", "")
	var page domain.Page
	if err := json.Unmarshal(got.Body.Bytes(), &page); err != nil || len(page.Records) != 2 || page.NextCursor == "" {
		t.Fatalf("page: %s", got.Body)
	}
	got = call(h, "GET", base+"?limit=2&cursor="+page.NextCursor, "", "")
	page = domain.Page{}
	_ = json.Unmarshal(got.Body.Bytes(), &page)
	if len(page.Records) != 1 || page.NextCursor != "" {
		t.Fatalf("next: %s", got.Body)
	}
	for _, c := range [][3]string{{"GET", base + "?limit=x", ""}, {"GET", base + "?filter.zz=1", ""}, {"GET", base + "?limit=-1", ""},
		{"POST", "/api/v1/datasets/a/indexes", "{"}, {"POST", "/api/v1/datasets/a/indexes", "{}"}} {
		if got := call(h, c[0], c[1], "", c[2]); got.Code != 400 {
			t.Fatalf("%v: %d", c, got.Code)
		}
	}
	mcp := func(args string) string {
		return call(h, "POST", "/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records.query","arguments":`+args+`}}`).Body.String()
	}
	out := mcp(`{"datasetId":"a","collection":"items","limit":1,"filter":{"k":"v"}}`)
	if !strings.Contains(out, "nextCursor") || strings.Contains(out, "x@y.z") {
		t.Fatalf("mcp: %s", out)
	}
	if out := mcp(`{"datasetId":"a","collection":"items","filter":{"e":"x@y.z"}}`); !strings.Contains(out, "forbidden") {
		t.Fatalf("mcp pii: %s", out)
	}
	if out := mcp(`[]`); !strings.Contains(out, "invalid arguments") {
		t.Fatalf("mcp bad: %s", out)
	}
}
