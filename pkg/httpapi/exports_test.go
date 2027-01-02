package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestSnapshotExportLimit(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	if h := testutil.Must(NewHandler(svc, Config{})); cap(h.exports) != defaultSnapshotExports {
		t.Fatal("default limit")
	}
	if release, ok := testutil.Must(NewHandler(svc, Config{MaxSnapshotExports: -1})).acquireExport(context.Background()); !ok {
		t.Fatal("disabled limit")
	} else {
		release()
	}
	h := testutil.Must(NewHandler(svc, Config{OfflineMode: true, MaxSnapshotExports: 1}))
	release, ok := h.acquireExport(context.Background())
	if !ok {
		t.Fatal("first slot")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := httptest.NewRecorder()
	watched := &watchedContext{Context: ctx, cancel: cancel}
	h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest("GET", "/api/v1/datasets/a/snapshot", nil).WithContext(watched))
	if rec.Code != StatusClientClosedRequest || rec.Body.Len() != 0 {
		t.Fatalf("queued export: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest("GET", "/api/v1/datasets/a/snapshot?since=1", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delta export was limited: %d", rec.Code)
	}
	release()
	rec = httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest("GET", "/api/v1/datasets/a/snapshot", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("after release: %d", rec.Code)
	}
}

// watchedContext cancels a queued export when the snapshot slot is awaited.
type watchedContext struct {
	context.Context
	cancel context.CancelFunc
}

func (c *watchedContext) Done() <-chan struct{} {
	c.cancel()
	return c.Context.Done()
}
