package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func call(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	return rec
}

func TestOnlineDatasetRBACOverRESTAndMCP(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"m","collections":[{"name":"items","fields":[{"name":"t","type":"string"}]}]}`)
	for _, id := range []string{"a", "b"} {
		if _, err := svc.CreateDataset(context.Background(), domain.OfflinePrincipal{}, domain.Dataset{ID: id, Name: id, EntityModel: model}); err != nil {
			t.Fatal(err)
		}
	}
	creds, err := httpapi.ParseCredentials([]byte(`[{"token":"reader","id":"r","grants":[{"dataset":"a","role":"read"}]},
		{"token":"root","id":"root","mcpFullAccess":true,"grants":[{"dataset":"*","role":"admin","pii":true}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{BearerToken: "bare", Credentials: append(creds, httpapi.Credential{ID: "invalid"})}))

	cases := []struct {
		method, path, token, body string
		want                      int
	}{
		{"GET", "/api/v1/datasets", "bare", "", 403},
		{"GET", "/api/v1/datasets/a/collections/items/records", "reader", "", 200},
		{"GET", "/api/v1/datasets/b/collections/items/records", "reader", "", 403},
		{"POST", "/api/v1/datasets/a/collections/items/records", "reader", `{"data":{"t":"x"}}`, 403},
		{"POST", "/api/v1/datasets/a/collections/items/records", "root", `{"data":{"t":"x"}}`, 201},
		{"POST", "/api/v1/datasets/a/snapshot", "root", `{"datasetId":"b"}`, 400},
		{"GET", "/api/v1/datasets", "nope", "", 401},
	}
	for _, c := range cases {
		if got := call(h, c.method, c.path, c.token, c.body); got.Code != c.want {
			t.Fatalf("%s %s as %s: got %d %s", c.method, c.path, c.token, got.Code, got.Body)
		}
	}
	mcpList := func(ds string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"` + ds + `","collection":"items"}}}`
	}
	if got := call(h, "POST", "/mcp", "reader", mcpList("a")); strings.Contains(got.Body.String(), "error") {
		t.Fatalf("mcp a: %s", got.Body)
	}
	if got := call(h, "POST", "/mcp", "reader", mcpList("b")); !strings.Contains(got.Body.String(), "forbidden") {
		t.Fatalf("mcp b: %s", got.Body)
	}
	if got := call(h, "POST", "/mcp", "root", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x.y","arguments":{}}}`); !strings.Contains(got.Body.String(), "unknown tool") {
		t.Fatalf("unknown tool: %s", got.Body)
	}
	for _, bad := range []string{"{", `[{"id":"x"}]`, `[{"token":"t","id":"x","grants":[{"dataset":"a","role":"?"}]}]`} {
		if _, err := httpapi.ParseCredentials([]byte(bad)); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}
}
