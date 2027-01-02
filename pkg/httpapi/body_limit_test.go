package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type bodyModule struct {
	inputs *[]json.RawMessage
}

func (bodyModule) Name() string { return "demo" }
func (m bodyModule) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{"ping": func(_ context.Context, req ports.ActionRequest) (any, error) {
		*m.inputs = append(*m.inputs, req.Input)
		return map[string]bool{"ok": true}, nil
	}}
}
func (bodyModule) ActionCapabilities() map[string]domain.Capability { return nil }
func (bodyModule) MCPTools() []ports.MCPToolSpec {
	return []ports.MCPToolSpec{{Name: "demo.ping", Description: "Ping", Action: "demo.ping"}}
}

type bodyFixture struct {
	svc    *service.CoreService
	h      *httpapi.Handler
	inputs []json.RawMessage
}

const bodyModel = `{
 "$schema":"urn:smarty-cab:entity:3","version":3,"name":"body",
 "collections":[{"name":"notes","fields":[{"name":"title","type":"string","required":true}]}]
}`

func newBodyFixture(t *testing.T, cfg httpapi.Config) *bodyFixture {
	t.Helper()
	st := memory.NewStore()
	f := &bodyFixture{svc: service.NewCoreService(st, st, st, st, st)}
	if err := f.svc.RegisterModule(bodyModule{inputs: &f.inputs}); err != nil {
		t.Fatal(err)
	}
	admin := domain.OfflinePrincipal{}
	if _, err := f.svc.CreateDataset(context.Background(), admin, domain.Dataset{ID: "app", Name: "App", EntityModel: json.RawMessage(bodyModel)}); err != nil {
		t.Fatal(err)
	}
	cfg.OfflineMode = true
	f.h = httpapi.NewHandler(f.svc, cfg)
	return f
}

func bodyDo(h http.Handler, method, path string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type bodyEndpoint struct {
	method string
	path   string
	valid  string
}

var bodyEndpoints = []bodyEndpoint{
	{http.MethodPost, "/api/v1/datasets", `{"id":"other","name":"Other"}`},
	{http.MethodPut, "/api/v1/datasets/app/schema", `{}`},
	{http.MethodPost, "/api/v1/datasets/app/collections/notes/records", `{"id":"n1","data":{"title":"T"}}`},
	{http.MethodPatch, "/api/v1/datasets/app/collections/notes/records/n1", `{"version":1,"data":{"title":"T"}}`},
	{http.MethodPost, "/api/v1/datasets/app/indexes", `{}`},
	{http.MethodPost, "/api/v1/datasets/app/actions/demo.ping", `{}`},
	{http.MethodPost, "/api/v1/datasets/app/mutations/form", `{}`},
	{http.MethodPost, "/api/v1/datasets/app/snapshot", `{}`},
}

const bodyRPC = `{"jsonrpc":"2.0","id":1,"method":"initialize"}`

func requireTooLarge(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %.300s", rec.Code, rec.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 1 || got["error"] != "payload_too_large" {
		t.Fatalf("unexpected error body: %s (%v)", rec.Body.String(), err)
	}
}

type rpcBodyResponse struct {
	Error *struct {
		Code    int               `json:"code"`
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	} `json:"error"`
}

func decodeBodyRPC(t *testing.T, rec *httptest.ResponseRecorder) rpcBodyResponse {
	t.Helper()
	var got rpcBodyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON-RPC response %d: %s", rec.Code, rec.Body.String())
	}
	return got
}

func requireMCPTooLarge(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	got := decodeBodyRPC(t, rec)
	if rec.Code != http.StatusRequestEntityTooLarge || got.Error == nil ||
		got.Error.Code != mcp.CodePayloadTooLarge || got.Error.Data["reason"] != "payload_too_large" {
		t.Fatalf("unexpected MCP response %d: %.300s", rec.Code, rec.Body.String())
	}
}

func padBody(body string, size int) string {
	return body + strings.Repeat(" ", size-len(body))
}

func TestDefaultRequestBodyLimits(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{})
	standalone := mcp.NewHandler(f.svc, nil)
	const path = "/api/v1/datasets/app/actions/demo.ping"
	limit := int(httpapi.DefaultMaxRequestBytes)

	if rec := bodyDo(f.h, http.MethodPost, path, strings.NewReader(padBody("{}", limit))); rec.Code != http.StatusOK {
		t.Fatalf("body at the limit: %d %s", rec.Code, rec.Body.String())
	}
	requireTooLarge(t, bodyDo(f.h, http.MethodPost, path, strings.NewReader(padBody("{}", limit+1))))

	for _, h := range []http.Handler{f.h, standalone} {
		rec := bodyDo(h, http.MethodPost, "/mcp", strings.NewReader(padBody(bodyRPC, limit)))
		if rec.Code != http.StatusOK || decodeBodyRPC(t, rec).Error != nil {
			t.Fatalf("MCP body at the limit: %d %s", rec.Code, rec.Body.String())
		}
		requireMCPTooLarge(t, bodyDo(h, http.MethodPost, "/mcp", strings.NewReader(padBody(bodyRPC, limit+1))))
	}
	if len(f.inputs) != 1 {
		t.Fatalf("action ran %d times, want 1", len(f.inputs))
	}
}

func TestConfiguredRequestBodyLimits(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{MaxRequestBytes: 64, MaxSnapshotBytes: 128})
	for _, e := range bodyEndpoints {
		t.Run(e.method+" "+e.path, func(t *testing.T) {
			limit := 64
			if strings.HasSuffix(e.path, "/snapshot") {
				limit = 128
			}
			requireTooLarge(t, bodyDo(f.h, e.method, e.path, strings.NewReader(`{"x":"`+strings.Repeat("a", limit)+`"}`)))
			requireTooLarge(t, bodyDo(f.h, e.method, e.path, strings.NewReader(padBody("{}", limit+1))))
		})
	}
	requireMCPTooLarge(t, bodyDo(f.h, http.MethodPost, "/mcp", strings.NewReader(padBody(bodyRPC, 65))))

	st := memory.NewStore()
	standalone := mcp.NewHandler(service.NewCoreService(st, st, st, st, st), nil, mcp.WithConfig(mcp.Config{MaxRequestBytes: 64}))
	requireMCPTooLarge(t, bodyDo(standalone, http.MethodPost, "/mcp", strings.NewReader(padBody(bodyRPC, 65))))

	auth := httpapi.AuthenticatorFunc(func(*http.Request) (domain.Principal, error) { return domain.OfflinePrincipal{}, nil })
	custom := httpapi.NewHandler(f.svc, httpapi.Config{MaxRequestBytes: 64}, httpapi.WithAuthenticator(auth))
	requireMCPTooLarge(t, bodyDo(custom, http.MethodPost, "/mcp", strings.NewReader(padBody(bodyRPC, 65))))

	if len(f.inputs) != 0 {
		t.Fatal("oversized request executed an action")
	}
}

func TestNegativeRequestBodyLimitsRejected(t *testing.T) {
	quiet := slog.New(slog.DiscardHandler)
	for _, cfg := range []httpapi.Config{{MaxRequestBytes: -1}, {MaxSnapshotBytes: -1}} {
		f := newBodyFixture(t, cfg)
		cfg.OfflineMode = true
		h := httpapi.NewHandler(f.svc, cfg, httpapi.WithLogger(quiet))
		rec := bodyDo(h, http.MethodPost, "/api/v1/datasets/app/actions/demo.ping", strings.NewReader("{}"))
		if rec.Code != http.StatusInternalServerError || len(f.inputs) != 0 {
			t.Fatalf("negative limit %+v: %d %s", cfg, rec.Code, rec.Body.String())
		}
	}
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	if _, err := mcp.NewHandlerWithTools(svc, nil, mcp.WithConfig(mcp.Config{MaxRequestBytes: -1})); err == nil {
		t.Fatal("negative MCP limit accepted")
	}
	h := mcp.NewHandler(svc, nil, mcp.WithConfig(mcp.Config{MaxRequestBytes: -1}), mcp.WithLogger(quiet))
	rec := bodyDo(h, http.MethodPost, "/mcp", strings.NewReader(bodyRPC))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("negative MCP limit: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSnapshotImportUsesSeparateLimit(t *testing.T) {
	source := newBodyFixture(t, httpapi.Config{})
	ctx := context.Background()
	title := strings.Repeat("a", int(httpapi.DefaultMaxRequestBytes)+1024)
	if _, err := source.svc.CreateRecord(ctx, domain.OfflinePrincipal{}, "app", "notes", "large", map[string]any{"title": title}); err != nil {
		t.Fatal(err)
	}
	exported := bodyDo(source.h, http.MethodGet, "/api/v1/datasets/app/snapshot", nil)
	if exported.Code != http.StatusOK {
		t.Fatalf("export: %d %.300s", exported.Code, exported.Body.String())
	}
	snapshot := exported.Body.String()
	if int64(len(snapshot)) <= httpapi.DefaultMaxRequestBytes || int64(len(snapshot)) >= httpapi.DefaultMaxSnapshotBytes {
		t.Fatalf("unexpected snapshot size %d", len(snapshot))
	}

	target := newBodyFixture(t, httpapi.Config{})
	rec := bodyDo(target.h, http.MethodPost, "/api/v1/datasets/app/snapshot", strings.NewReader(snapshot))
	if rec.Code != http.StatusOK {
		t.Fatalf("snapshot import: %d %.300s", rec.Code, rec.Body.String())
	}
	got, err := target.svc.GetRecord(ctx, domain.OfflinePrincipal{}, "app", "notes", "large")
	if err != nil || got.Data["title"] != title {
		t.Fatalf("imported record missing or different: %v", err)
	}

	requireTooLarge(t, bodyDo(target.h, http.MethodPost, "/api/v1/datasets/app/collections/notes/records", strings.NewReader(snapshot)))

	limited := httpapi.NewHandler(target.svc, httpapi.Config{OfflineMode: true, MaxSnapshotBytes: int64(len(snapshot) - 1)})
	requireTooLarge(t, bodyDo(limited, http.MethodPost, "/api/v1/datasets/app/snapshot", strings.NewReader(snapshot)))
}

func TestMalformedRequestBodies(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{})
	for _, e := range bodyEndpoints {
		bodies := []string{"{", e.valid + " {}", e.valid + " garbage", e.valid + " ]", "   "}
		if !strings.Contains(e.path, "/actions/") {
			bodies = append(bodies, "")
		}
		for _, body := range bodies {
			rec := bodyDo(f.h, e.method, e.path, strings.NewReader(body))
			var got map[string]string
			_ = json.Unmarshal(rec.Body.Bytes(), &got)
			if rec.Code != http.StatusBadRequest || got["error"] != domain.ErrValidation.Error() {
				t.Errorf("%s %s body %.40q: %d %s", e.method, e.path, body, rec.Code, rec.Body.String())
			}
		}
	}
	rec := bodyDo(f.h, http.MethodPost, "/api/v1/datasets", strings.NewReader(`[]`))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("wrong JSON type: %d %s", rec.Code, rec.Body.String())
	}
	if len(f.inputs) != 0 {
		t.Fatal("malformed request executed an action")
	}

	for _, body := range []string{"", "{", bodyRPC + " {}", bodyRPC + " garbage"} {
		rec := bodyDo(f.h, http.MethodPost, "/mcp", strings.NewReader(body))
		got := decodeBodyRPC(t, rec)
		if got.Error == nil || got.Error.Code != -32700 {
			t.Errorf("MCP body %q: %d %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestOptionalActionBodyAndUnknownFields(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{})
	const path = "/api/v1/datasets/app/actions/demo.ping"
	for _, body := range []io.Reader{nil, strings.NewReader(""), strings.NewReader("null"), strings.NewReader(`{"x":1}` + " \n\t\r")} {
		if rec := bodyDo(f.h, http.MethodPost, path, body); rec.Code != http.StatusOK {
			t.Fatalf("action: %d %s", rec.Code, rec.Body.String())
		}
	}
	if len(f.inputs) != 4 || f.inputs[0] != nil || f.inputs[1] != nil || string(f.inputs[2]) != "null" || string(f.inputs[3]) != `{"x":1}` {
		t.Fatalf("unexpected action inputs: %q", f.inputs)
	}
	rec := bodyDo(f.h, http.MethodPost, "/api/v1/datasets", strings.NewReader(`{"id":"other","name":"Other","unknown":true}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("unknown field: %d %s", rec.Code, rec.Body.String())
	}
}

// generatedBody produces a large body without allocating it.
type generatedBody struct {
	prefix    string
	remaining int64
	read      int64
}

func newGeneratedBody(prefix string, size int64) *generatedBody {
	return &generatedBody{prefix: prefix, remaining: size - int64(len(prefix))}
}

func (g *generatedBody) Read(p []byte) (int, error) {
	if len(g.prefix) > 0 {
		n := copy(p, g.prefix)
		g.prefix = g.prefix[n:]
		g.read += int64(n)
		return n, nil
	}
	if g.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > g.remaining {
		p = p[:g.remaining]
	}
	for i := range p {
		p[i] = 'a'
	}
	g.remaining -= int64(len(p))
	g.read += int64(len(p))
	return len(p), nil
}

func TestStreamedRequestBodyStopsAtLimit(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{})
	const size = 512 << 20
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	body := newGeneratedBody(`{"x":"`, size)
	requireTooLarge(t, bodyDo(f.h, http.MethodPost, "/api/v1/datasets/app/actions/demo.ping", body))
	if body.read > httpapi.DefaultMaxRequestBytes+1 {
		t.Fatalf("REST read %d bytes, limit %d", body.read, httpapi.DefaultMaxRequestBytes)
	}

	body = newGeneratedBody(`{"x":"`, size)
	requireMCPTooLarge(t, bodyDo(f.h, http.MethodPost, "/mcp", body))
	if body.read > httpapi.DefaultMaxRequestBytes+1 {
		t.Fatalf("MCP read %d bytes, limit %d", body.read, httpapi.DefaultMaxRequestBytes)
	}

	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<20 {
		t.Fatalf("requests allocated %d bytes", allocated)
	}

	limited := httpapi.NewHandler(f.svc, httpapi.Config{OfflineMode: true, MaxSnapshotBytes: 4096})
	body = newGeneratedBody(`{"x":"`, size)
	requireTooLarge(t, bodyDo(limited, http.MethodPost, "/api/v1/datasets/app/snapshot", body))
	if body.read > 4097 {
		t.Fatalf("snapshot read %d bytes", body.read)
	}
}

func TestHTTPServerRequestBodyLimit(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{MaxRequestBytes: 1024})
	srv := httptest.NewServer(f.h)
	defer srv.Close()

	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := io.Copy(pw, newGeneratedBody(`{"x":"`, 64<<20))
		_ = pw.CloseWithError(err)
	}()
	resp, err := srv.Client().Post(srv.URL+"/api/v1/datasets", "application/json", pr)
	_ = pr.Close()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusRequestEntityTooLarge || strings.TrimSpace(string(data)) != `{"error":"payload_too_large"}` {
		t.Fatalf("response %d: %s", resp.StatusCode, data)
	}

	wrapped := fmt.Errorf("host: %w", &http.MaxBytesError{Limit: 1})
	if got := httpapi.ClassifyError(context.Background(), wrapped); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("wrapped MaxBytesError classified as %d", got)
	}
}

func TestMCPModuleToolRejectsMalformedArguments(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{})
	for _, args := range []string{`[]`, `"bad"`, `{"datasetId":1}`} {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"demo.ping","arguments":` + args + `}}`
		rec := bodyDo(f.h, http.MethodPost, "/mcp", strings.NewReader(body))
		got := decodeBodyRPC(t, rec)
		if got.Error == nil || got.Error.Code != -32602 || !strings.Contains(got.Error.Message, domain.ErrValidation.Error()) {
			t.Errorf("arguments %s: %d %s", args, rec.Code, rec.Body.String())
		}
	}
	if len(f.inputs) != 0 {
		t.Fatal("malformed arguments executed an action")
	}
}
