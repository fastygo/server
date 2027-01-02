// Package contract pins the wire formats of Entity v3, REST, OpenAPI, and MCP.
package contract

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Fatalf("%s drifted:\n%s", name, got)
	}
}

// shape replaces scalar values with their JSON types so fixtures stay stable.
func shape(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = shape(e)
		}
		return out
	case []any:
		if len(x) == 0 {
			return []any{}
		}
		return []any{shape(x[0])}
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	}
	return "null"
}

func pretty(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

type mod struct{}

func (mod) Name() string { return "demo" }
func (mod) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{"ping": func(context.Context, ports.ActionRequest) (any, error) {
		return map[string]string{"pong": "ok"}, nil
	}}
}
func (mod) ActionCapabilities() map[string]domain.Capability { return nil }
func (mod) MCPTools() []ports.MCPToolSpec {
	return []ports.MCPToolSpec{{Name: "demo.ping", Description: "Ping", Action: "demo.ping"}}
}

func fixture(t *testing.T) []byte {
	raw, err := os.ReadFile("testdata/entity.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestEntityV3Contract(t *testing.T) {
	m, fp, err := entity.NewGate().ParseAndValidate(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "entity.fingerprint", []byte(fp+"\n"))
	ok := map[string]any{"title": "t", "state": "done", "amount": 10, "rate": "1.5", "owner": "u1", "tags": []any{"a"}}
	if err := m.ValidateRecord("notes", ok, false); err != nil {
		t.Fatal(err)
	}
	for k, bad := range map[string]any{"state": "x", "amount": "1", "rate": 1.5, "owner": 1, "tags": "a", "title": 2} {
		if err := m.ValidateRecord("notes", map[string]any{k: bad}, true); err == nil {
			t.Fatalf("accepted %s=%v", k, bad)
		}
	}
	for _, bad := range []string{
		`{"$schema":"urn:wrong:entity:3","version":3,"name":"x","collections":[{"name":"c","fields":[]}]}`,
		`{"$schema":"urn:smarty-cab:entity:3","version":2,"name":"x","collections":[{"name":"c","fields":[]}]}`,
		`{"$schema":"urn:smarty-cab:entity:3","version":3,"collections":[{"name":"c","fields":[]}]}`,
		`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"x","collections":[{"name":"c","fields":[{"name":"s","type":"enum","options":[{"value":"a"},{"value":"a"}]}]}]}`,
	} {
		if _, _, err := entity.NewGate().ParseAndValidate(json.RawMessage(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestAPIContract(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	if err := svc.RegisterModule(mod{}); err != nil {
		t.Fatal(err)
	}
	admin := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "app", Name: "App", EntityModel: fixture(t)}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterMutationBinding(ctx, admin, "app", domain.MutationBinding{Name: "form", Collection: "notes"}); err != nil {
		t.Fatal(err)
	}
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}))
	do := func(method, path, body string, want int) []byte {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.Bytes()
	}
	decode := func(b []byte) any {
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	golden(t, "openapi.yaml", do(http.MethodGet, "/api/v1/openapi.yaml", "", 200))

	base := "/api/v1/datasets/app"
	recs := base + "/collections/notes/records"
	shapes := map[string]any{}
	step := func(name, method, path, body string, want int) {
		shapes[name] = shape(decode(do(method, path, body, want)))
	}
	step("capabilities", "GET", "/api/v1/capabilities", "", 200)
	step("datasets", "GET", "/api/v1/datasets", "", 200)
	step("create", "POST", recs, `{"id":"n1","data":{"title":"T","state":"draft"}}`, 201)
	step("get", "GET", recs+"/n1", "", 200)
	step("patch", "PATCH", recs+"/n1", `{"version":1,"data":{"state":"done"}}`, 200)
	step("list", "GET", recs, "", 200)
	step("page", "GET", recs+"?limit=1", "", 200)
	step("intake", "POST", base+"/mutations/form", `{"sourceDatasetId":"s","idempotencyKey":"k","payload":{"title":"I"}}`, 201)
	step("action", "POST", base+"/actions/demo.ping", `{}`, 200)
	step("delete", "DELETE", recs+"/n1", "", 200)
	step("snapshot", "GET", base+"/snapshot", "", 200)
	step("error", "GET", recs+"/n1", "", 404)
	golden(t, "rest.shapes.json", pretty(t, shapes))

	rpc := func(method, params string) any {
		return decode(do("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`, 200))
	}
	golden(t, "mcp.tools.json", pretty(t, rpc("tools/list", "{}")))
	golden(t, "mcp.shapes.json", pretty(t, map[string]any{
		"initialize": shape(rpc("initialize", "{}")),
		"create":     shape(rpc("tools/call", `{"name":"records.create","arguments":{"datasetId":"app","collection":"notes","data":{"title":"M"}}}`)),
		"list":       shape(rpc("tools/call", `{"name":"records.list","arguments":{"datasetId":"app","collection":"notes"}}`)),
		"datasets":   shape(rpc("tools/call", `{"name":"datasets.list","arguments":{}}`)),
		"action":     shape(rpc("tools/call", `{"name":"demo.ping","arguments":{"datasetId":"app","input":{}}}`)),
		"error":      shape(rpc("nope", "{}")),
	}))
}
