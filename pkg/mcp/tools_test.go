package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type provider struct {
	tools  []mcp.ToolDescriptor
	called int
}

func (p *provider) Tools() []mcp.ToolDescriptor { return p.tools }
func (p *provider) Call(_ context.Context, pr domain.Principal, name string, args json.RawMessage) (any, error) {
	p.called++
	return map[string]any{"tool": name, "by": pr.ID(), "tenant": domain.PrincipalTenant(pr), "args": string(args)}, nil
}

func rpc(t *testing.T, h http.Handler, body string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String()
}

func newSvc() *service.CoreService {
	st := memory.NewStore()
	return service.NewCoreService(st, st, st, st, st)
}

func TestToolProviderListingCallingAndCaps(t *testing.T) {
	p := &provider{tools: []mcp.ToolDescriptor{
		{Name: "trash.list", Description: "List trash", RequiredCaps: []domain.Capability{domain.CapRecordsRead}},
		{Name: "media.list", Description: "List media"},
	}}
	reader := domain.NewTokenPrincipal("reader", domain.CapRecordsRead)
	h, err := mcp.NewHandlerWithTools(newSvc(), func(*http.Request) domain.Principal { return reader }, mcp.WithTools(p))
	if err != nil {
		t.Fatal(err)
	}
	list := rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, name := range []string{"records.list", "trash.list", "media.list"} {
		if !strings.Contains(list, `"`+name+`"`) {
			t.Fatalf("tools/list missing %s: %s", name, list)
		}
	}
	out := rpc(t, h, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"trash.list","arguments":{"x":1}}}`)
	if !strings.Contains(out, `"by":"reader"`) || p.called != 1 {
		t.Fatalf("call: %s", out)
	}
	// media.list declares no caps, so it requires actions.execute, which reader lacks.
	out = rpc(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"media.list","arguments":{}}}`)
	if !strings.Contains(out, "forbidden") || p.called != 1 {
		t.Fatalf("cap denial: %s called=%d", out, p.called)
	}
}

func TestToolProviderCollisions(t *testing.T) {
	for _, name := range []string{"records.list", "dup"} {
		a := &provider{tools: []mcp.ToolDescriptor{{Name: "dup"}}}
		b := &provider{tools: []mcp.ToolDescriptor{{Name: name}}}
		h, err := mcp.NewHandlerWithTools(newSvc(), nil, mcp.WithTools(a), mcp.WithTools(b))
		if !errors.Is(err, domain.ErrDuplicate) || h.Err() == nil {
			t.Fatalf("collision %s: %v", name, err)
		}
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("handler with collision served: %d", rec.Code)
		}
	}
	if _, err := mcp.NewHandlerWithTools(newSvc(), nil, mcp.WithTools(nil)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("nil provider: %v", err)
	}
}

func TestMCPRecordsListFilters(t *testing.T) {
	ctx := context.Background()
	svc := newSvc()
	admin := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"app","collections":[{"name":"notes","fields":[{"name":"kind","type":"string"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	for id, kind := range map[string]string{"a": "x", "b": "y", "c": "x"} {
		if _, err := svc.CreateRecord(ctx, admin, "app", "notes", id, map[string]any{"kind": kind}); err != nil {
			t.Fatal(err)
		}
	}
	h := mcp.NewHandler(svc, nil)
	out := rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"app","collection":"notes","filters":[{"field":"kind","value":"x"}],"limit":1}}}`)
	if !strings.Contains(out, `"id":"a"`) || strings.Contains(out, `"id":"b"`) || strings.Contains(out, `"id":"c"`) || !strings.Contains(out, "nextCursor") {
		t.Fatalf("filtered list: %s", out)
	}
	out = rpc(t, h, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"app","collection":"notes"}}}`)
	if !strings.Contains(out, `"id":"b"`) || strings.Contains(out, "nextCursor") {
		t.Fatalf("plain list: %s", out)
	}
}
