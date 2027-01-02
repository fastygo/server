package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
)

func TestMCPRecordsListOperatorFilters(t *testing.T) {
	ctx := context.Background()
	svc := newSvc()
	admin := domain.OfflinePrincipal{}
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"app","collections":[{"name":"notes","fields":[{"name":"title","type":"string"},{"name":"kind","type":"string"}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "app", Name: "App", EntityModel: model}); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []struct{ id, title, kind string }{{"a", "Red Shirt", "x"}, {"b", "blue hat", "y"}} {
		if _, err := svc.CreateRecord(ctx, admin, "app", "notes", rec.id, map[string]any{"title": rec.title, "kind": rec.kind}); err != nil {
			t.Fatal(err)
		}
	}
	h := testutil.Must(mcp.NewHandler(svc, nil))
	out := rpc(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"app","collection":"notes","filters":[{"op":"contains","field":"title","value":"SHIRT"}]}}}`)
	if !strings.Contains(out, `"id":"a"`) || strings.Contains(out, `"id":"b"`) {
		t.Fatalf("contains: %s", out)
	}
	out = rpc(t, h, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"app","collection":"notes","filters":[{"field":"kind","value":"y"}]}}}`)
	if !strings.Contains(out, `"id":"b"`) || strings.Contains(out, `"id":"a"`) {
		t.Fatalf("legacy eq: %s", out)
	}
}
