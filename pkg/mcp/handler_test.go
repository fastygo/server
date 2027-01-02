package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestMCPPIIBoundaryAndTools(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	admin := domain.OfflinePrincipal{}

	_, err := svc.CreateDataset(ctx, admin, domain.Dataset{
		ID:   "site1",
		Name: "Site 1",
		EntityModel: json.RawMessage(`{
			"$schema":"urn:smarty-cab:entity:3",
			"version":3,
			"name":"site1",
			"collections":[{"name":"contacts","fields":[
				{"name":"name","type":"string","required":true},
				{"name":"email","type":"email","pii":true}
			]}]
		}`),
	})
	if err != nil {
		t.Fatalf("create dataset: %v", err)
	}
	_, err = svc.CreateRecord(ctx, admin, "site1", "contacts", "c1", map[string]any{
		"name":  "Jane",
		"email": "jane@private.test",
	})
	if err != nil {
		t.Fatalf("create record: %v", err)
	}

	h := testutil.Must(mcp.NewHandler(svc, nil))
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"site1","collection":"contacts"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "jane@private.test") {
		t.Fatalf("PII leaked in default MCP response: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Jane") {
		t.Fatalf("expected non-PII field in MCP response: %s", rec.Body.String())
	}
}
