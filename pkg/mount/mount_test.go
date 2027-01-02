package mount_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mount"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestMount(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	mux := http.NewServeMux()
	testutil.Must(mount.Mount(mux, svc, httpapi.Config{OfflineMode: true}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if err := mount.MountModules(context.Background(), svc, map[string][]string{"a": {"none"}}); err == nil {
		t.Fatal("expected error")
	}
}
