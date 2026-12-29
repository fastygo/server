package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestSnapshotExportLimit(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	if h := NewHandler(svc, Config{}); cap(h.exports) != defaultSnapshotExports {
		t.Fatal("default limit")
	}
	if release, ok := NewHandler(svc, Config{MaxSnapshotExports: -1}).acquireExport(context.Background()); !ok {
		t.Fatal("disabled limit")
	} else {
		release()
	}
	h := NewHandler(svc, Config{OfflineMode: true, MaxSnapshotExports: 1})
	release, ok := h.acquireExport(context.Background())
	if !ok {
		t.Fatal("first slot")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/datasets/a/snapshot", nil).WithContext(ctx))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("queued export: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/datasets/a/snapshot?since=1", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delta export was limited: %d", rec.Code)
	}
	release()
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/datasets/a/snapshot", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("after release: %d", rec.Code)
	}
}
