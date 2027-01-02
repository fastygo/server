package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func FuzzRESTListQuery(f *testing.F) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"m","collections":[{"name":"items","fields":[{"name":"k","type":"string"},{"name":"e","type":"email"}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "a", Name: "a", EntityModel: model}); err != nil {
		f.Fatal(err)
	}
	for _, id := range []string{"1", "2", "3"} {
		if _, err := svc.CreateRecord(ctx, admin, "a", "items", id, map[string]any{"k": "v", "e": "x@y.z"}); err != nil {
			f.Fatal(err)
		}
	}
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}))
	if got := call(h, "POST", "/api/v1/datasets/a/indexes", "", `{"name":"field_k","collection":"items","fields":["k"]}`); got.Code != 201 {
		f.Fatalf("index: %d %s", got.Code, got.Body)
	}

	for _, seed := range []string{
		"", "limit=2&filter.k=v", "limit=2&cursor=Mg", "limit=x", "filter.zz=1",
		"limit=-1", "cursor=!!", "limit=1001", "filter.=1", "limit=%", "unknown=1",
	} {
		f.Add(seed, "v")
	}
	f.Fuzz(func(t *testing.T, query, value string) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/datasets/a/collections/items/records", nil)
		req.URL.RawQuery = query
		rec := httptest.NewRecorder()
		h.ServeHTTP(testutil.WithDeadlines(rec), req)
		switch rec.Code {
		case http.StatusOK:
			if !json.Valid(rec.Body.Bytes()) {
				t.Fatalf("invalid JSON response: %s", rec.Body)
			}
		case http.StatusBadRequest, http.StatusForbidden:
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
				t.Fatalf("invalid error response (%d): %s", rec.Code, rec.Body)
			}
		default:
			t.Fatalf("query %q: status %d: %s", query, rec.Code, rec.Body)
		}

		params := url.Values{"filter.k": {value}, "limit": {"2"}}
		decoded, err := url.ParseQuery(params.Encode())
		if err != nil || !reflect.DeepEqual(params, decoded) {
			t.Fatalf("query round trip: %v != %v (%v)", params, decoded, err)
		}
	})
}
