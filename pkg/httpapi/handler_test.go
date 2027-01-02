package httpapi_test

import (
	"bytes"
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

func TestHTTPHandlerFrameworkIsolatedEndToEnd(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{
		BasePath:     "/api/v1",
		BearerToken:  "secret-tok",
		BearerGrants: []domain.Grant{{Dataset: domain.AllDatasets, Role: domain.RoleAdmin, PII: true}},
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/datasets", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	createBody := `{
		"id":"shop_eu",
		"name":"Shop EU",
		"entityModel":{
			"$schema":"urn:smarty-cab:entity:3",
			"version":3,
			"name":"shop",
			"collections":[{"name":"products","fields":[{"name":"title","type":"string","required":true}]}]
		}
	}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/datasets", bytes.NewBufferString(createBody))
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 create dataset, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/datasets/shop_eu/collections/products/records", bytes.NewBufferString(`{"id":"p1","data":{"title":"Widget"}}`))
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 create record, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/datasets/shop_eu/collections/products/records/p1", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 delete record, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/datasets/shop_eu/snapshot?since=1", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	var snap domain.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil || len(snap.Tombstones) != 1 {
		t.Fatalf("expected 1 tombstone in delta snapshot, got %+v err=%v", snap, err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/openapi.yaml", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/api/v1/datasets/shop_eu/collections/products/records") {
		t.Fatalf("expected dynamic OpenAPI route, got %d: %s", rec.Code, rec.Body.String())
	}
}
