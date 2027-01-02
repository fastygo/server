package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestAuditOnlineModeFailsClosedWithoutBearerToken(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{
		BasePath:    "/api/v1",
		OfflineMode: false,
		BearerToken: "",
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/datasets", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 in online mode without bearer token, got %d", rec.Code)
	}

	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"datasets.list","arguments":{}}}`))
	mcpRec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(mcpRec), mcpReq)
	if !strings.Contains(mcpRec.Body.String(), "unauthorized") && mcpRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected MCP call in online mode without bearer token to fail unauthorized, got status=%d body=%s", mcpRec.Code, mcpRec.Body.String())
	}
}
