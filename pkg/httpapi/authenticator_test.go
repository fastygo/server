package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/mount"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func authService(t *testing.T) *service.CoreService {
	t.Helper()
	st := memory.NewStore()
	t.Cleanup(func() { st.Close() })
	svc := service.NewCoreService(st, st, st, st, st)
	ctx := context.Background()
	admin := domain.OfflinePrincipal{}
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"app","collections":[{"name":"items","fields":[{"name":"t","type":"string"},{"name":"tenant_id","type":"string"}]},{"name":"other","fields":[{"name":"t","type":"string"}]}]}`)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "app", Name: "app", EntityModel: model}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha", "beta"} {
		if _, err := svc.CreateRecord(ctx, admin, "app", "items", "record-"+id, map[string]any{"t": id, "tenant_id": id}); err != nil {
			t.Fatal(err)
		}
	}
	return svc
}

func authCall(h http.Handler, method, path, header, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if header != "" {
		req.Header.Set("Authorization", header)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(testutil.WithDeadlines(rec), req)
	return rec
}

func mcpTool(name, args string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

var (
	mcpListItems = mcpTool("records.list", `{"datasetId":"app","collection":"items"}`)
	itemsPath    = "/api/v1/datasets/app/collections/items/records"
)

func TestDefaultStaticAuthenticationResponses(t *testing.T) {
	svc := authService(t)
	cfg := httpapi.Config{
		BearerToken:  "legacy",
		BearerGrants: []domain.Grant{{Dataset: "app", Role: domain.RoleRead}},
		Credentials: []httpapi.Credential{
			{Token: "agent", ID: "agent", Grants: []domain.Grant{{Dataset: "app", Role: domain.RoleWrite}}},
			{Token: "full", ID: "full", MCPAccess: true, Grants: []domain.Grant{{Dataset: "app", Role: domain.RoleAdmin, PII: true}}},
			{ID: "invalid"},
		},
	}
	def := testutil.Must(httpapi.NewHandler(svc, cfg))
	explicit := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{}, httpapi.WithAuthenticator(httpapi.StaticTokens(cfg))))

	unauth := "{\"error\":\"server: unauthorized\"}\n"
	mcpUnauth := "{\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32001,\"message\":\"unauthorized\"}}\n"
	for _, h := range []http.Handler{def, explicit} {
		for _, hdr := range []string{"", "Bearer bad", "Basic legacy", "Bearer ", "bearer legacy"} {
			rest := authCall(h, "GET", itemsPath, hdr, "")
			if rest.Code != 401 || rest.Body.String() != unauth || rest.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("rest %q: %d %q", hdr, rest.Code, rest.Body.String())
			}
			m := authCall(h, "POST", "/mcp", hdr, mcpListItems)
			wantMCP := mcpUnauth
			if h == explicit {
				wantMCP = strings.Replace(mcpUnauth, `"id":1`, `"id":null`, 1)
			}
			if m.Code != 401 || m.Body.String() != wantMCP || m.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("mcp %q: %d %q", hdr, m.Code, m.Body.String())
			}
		}
	}
	for _, hdr := range []string{"Bearer legacy", "  Bearer legacy  ", "Bearer agent", "Bearer full"} {
		for _, h := range []http.Handler{def, explicit} {
			rest := authCall(h, "GET", itemsPath, hdr, "")
			if rest.Code != 200 || !strings.Contains(rest.Body.String(), "record-alpha") || !strings.Contains(rest.Body.String(), "record-beta") {
				t.Fatalf("rest %q: %d %s", hdr, rest.Code, rest.Body)
			}
		}
		a := authCall(def, "POST", "/mcp", hdr, mcpListItems)
		b := authCall(explicit, "POST", "/mcp", hdr, mcpListItems)
		if a.Code != 200 || a.Body.String() != b.Body.String() || !reflect.DeepEqual(a.Header(), b.Header()) {
			t.Fatalf("mcp mismatch %q: %s / %s", hdr, a.Body, b.Body)
		}
	}

	a := authCall(def, "POST", "/api/v1/datasets", "", "x")
	if a.Code != 400 || a.Body.String() != "{\"error\":\"server: validation failed\"}\n" {
		t.Fatalf("default malformed body: %d %q", a.Code, a.Body.String())
	}
	m := authCall(def, "POST", "/mcp", "", "x")
	if m.Code != 200 || m.Body.String() != "{\"jsonrpc\":\"2.0\",\"id\":null,\"error\":{\"code\":-32700,\"message\":\"parse error\"}}\n" {
		t.Fatalf("default mcp parse error: %d %q", m.Code, m.Body.String())
	}

	req := httptest.NewRequest("GET", "/", nil)
	static := httpapi.StaticTokens(cfg)
	if _, err := static.Authenticate(req); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("missing credentials: %v", err)
	}
	req.Header.Set("Authorization", "Bearer bad")
	if _, err := static.Authenticate(req); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("invalid credentials: %v", err)
	}
	req.Header.Set("Authorization", "Bearer full")
	restP, err := static.Authenticate(req)
	if err != nil || restP.ID() != "full" || !domain.CanOn(restP, "app", domain.CapPIIRead) {
		t.Fatalf("full rest: %v %v", restP, err)
	}
	mcpP, err := static.MCP().Authenticate(req)
	if err != nil || !domain.CanOn(mcpP, "app", domain.CapPIIRead) {
		t.Fatalf("full mcp: %v %v", mcpP, err)
	}
	req.Header.Set("Authorization", "Bearer legacy")
	mcpP, err = static.MCP().Authenticate(req)
	if err != nil || mcpP == nil {
		t.Fatalf("restricted mcp: %v %v", mcpP, err)
	}
	if mcpP.ID() != "bearer" || domain.CanOn(mcpP, "app", domain.CapRecordsWrite) || !domain.CanOn(mcpP, "app", domain.CapRecordsRead) {
		t.Fatalf("restricted legacy mcp: %v", mcpP)
	}

	for _, h := range []http.Handler{def, explicit} {
		create := mcpTool("records.create", `{"datasetId":"app","collection":"items","id":"agent-record","data":{"t":"x"}}`)
		got := authCall(h, "POST", "/mcp", "Bearer legacy", create)
		if !strings.Contains(got.Body.String(), "forbidden") {
			t.Fatalf("legacy mcp write: %s", got.Body)
		}
	}

	off := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}))
	if got := authCall(off, "GET", itemsPath, "", ""); got.Code != 200 {
		t.Fatalf("offline rest: %d %s", got.Code, got.Body)
	}
	offAuth := httpapi.StaticTokens(httpapi.Config{OfflineMode: true})
	p, err := offAuth.Authenticate(httptest.NewRequest("GET", "/", nil))
	if err != nil || p.ID() != "offline-local" {
		t.Fatalf("offline: %v %v", p, err)
	}
	p, err = offAuth.MCP().Authenticate(httptest.NewRequest("GET", "/", nil))
	if err != nil || p.ID() != "mcp-agent" || p.Has(domain.CapPIIRead) {
		t.Fatalf("offline mcp: %v %v", p, err)
	}
}

var mcpCreate = mcpTool("records.create", `{"datasetId":"app","collection":"items","id":"created","data":{"t":"x"}}`)

type fakeAuthenticator struct {
	calls atomic.Int32
}

func (f *fakeAuthenticator) Authenticate(r *http.Request) (domain.Principal, error) {
	f.calls.Add(1)
	reader := domain.NewTokenPrincipal("reader", domain.CapSchemaRead, domain.CapRecordsRead)
	writer := domain.NewTokenPrincipal("writer", domain.CapSchemaRead, domain.CapRecordsRead, domain.CapRecordsWrite)
	switch r.Header.Get("Authorization") {
	case "":
		return nil, domain.ErrUnauthenticated
	case "Custom alpha":
		return domain.WithTenant(reader, "alpha"), nil
	case "Custom beta":
		return domain.WithTenant(writer, "beta"), nil
	case "Custom forbidden":
		return writer, fmt.Errorf("secret account detail: %w", domain.ErrForbidden)
	case "Custom internal":
		return writer, errors.New("secret database detail")
	case "Custom nil":
		return nil, nil
	case "Custom typed-nil":
		var p *domain.TokenPrincipal
		return p, nil
	default:
		return nil, fmt.Errorf("secret token detail: %w", domain.ErrInvalidCredentials)
	}
}

func TestCustomAuthenticatorRestAndMCP(t *testing.T) {
	svc := authService(t)
	f := &fakeAuthenticator{}
	// A custom authenticator replaces both static tokens and offline mode.
	cfg := httpapi.Config{OfflineMode: true, BearerToken: "legacy", BearerGrants: []domain.Grant{{Dataset: domain.AllDatasets, Role: domain.RoleAdmin}}}
	h := testutil.Must(httpapi.NewHandler(svc, cfg, httpapi.WithAuthenticator(f)))

	f.calls.Store(0)
	if got := authCall(h, "GET", itemsPath, "Custom alpha", ""); got.Code != 200 {
		t.Fatalf("rest: %d %s", got.Code, got.Body)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("rest authenticated %d times", n)
	}
	f.calls.Store(0)
	got := authCall(h, "POST", "/mcp", "Custom alpha", mcpListItems)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "record-alpha") {
		t.Fatalf("mcp: %d %s", got.Code, got.Body)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("mcp authenticated %d times", n)
	}

	f.calls.Store(0)
	for _, path := range []string{"/healthz", "/readyz", "/api/v1/capabilities"} {
		if got := authCall(h, "GET", path, "", ""); got.Code != 200 {
			t.Fatalf("public %s: %d", path, got.Code)
		}
	}
	if n := f.calls.Load(); n != 0 {
		t.Fatalf("public routes authenticated %d times", n)
	}

	for _, hdr := range []string{"", "Bearer legacy"} {
		if got := authCall(h, "GET", itemsPath, hdr, ""); got.Code != 401 {
			t.Fatalf("fallback %q rest: %d %s", hdr, got.Code, got.Body)
		}
		if got := authCall(h, "POST", "/mcp", hdr, mcpListItems); got.Code != 401 {
			t.Fatalf("fallback %q mcp: %d %s", hdr, got.Code, got.Body)
		}
	}

	adapter := httpapi.AuthenticatorFunc(func(r *http.Request) (domain.Principal, error) {
		return domain.NewTokenPrincipal("adapter", domain.CapRecordsRead), nil
	})
	mux := http.NewServeMux()
	testutil.Must(mount.Mount(mux, svc, httpapi.Config{}, httpapi.WithAuthenticator(adapter)))
	if got := authCall(mux, "GET", itemsPath+"/record-beta", "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), "record-beta") {
		t.Fatalf("mounted adapter: %d %s", got.Code, got.Body)
	}

	standalone := testutil.Must(mcp.NewHandler(svc, httpapi.PrincipalFunc(f)))
	withOption := testutil.Must(mcp.NewHandler(svc, nil, mcp.WithAuthenticator(f)))
	for _, m := range []http.Handler{standalone, withOption} {
		if got := authCall(m, "POST", "/mcp", "Custom alpha", mcpListItems); got.Code != 200 || !strings.Contains(got.Body.String(), "record-alpha") {
			t.Fatalf("standalone mcp: %d %s", got.Code, got.Body)
		}
		if got := authCall(m, "POST", "/mcp", "Custom bad", mcpListItems); got.Code != 401 {
			t.Fatalf("standalone mcp invalid: %d %s", got.Code, got.Body)
		}
	}

	if got := authCall(standalone, "POST", "/mcp", "Custom forbidden", mcpListItems); got.Code != 403 || strings.Contains(got.Body.String(), "secret") {
		t.Fatalf("standalone principal function forbidden: %d %s", got.Code, got.Body)
	}

	nilHandlers := []http.Handler{
		testutil.Must(httpapi.NewHandler(svc, cfg, httpapi.WithAuthenticator(nil))),
		testutil.Must(httpapi.NewHandler(svc, cfg, httpapi.WithAuthenticator((*fakeAuthenticator)(nil)))),
		testutil.Must(httpapi.NewHandler(svc, cfg, httpapi.WithAuthenticator(httpapi.AuthenticatorFunc(nil)))),
	}
	for _, n := range nilHandlers {
		if got := authCall(n, "GET", itemsPath, "Bearer legacy", ""); got.Code != 401 {
			t.Fatalf("nil authenticator rest: %d %s", got.Code, got.Body)
		}
		if got := authCall(n, "POST", "/mcp", "Bearer legacy", mcpListItems); got.Code != 401 {
			t.Fatalf("nil authenticator mcp: %d %s", got.Code, got.Body)
		}
	}
}

func TestAuthenticatorErrorMapping(t *testing.T) {
	svc := authService(t)
	f := &fakeAuthenticator{}
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{}, httpapi.WithAuthenticator(f)))
	standalone := testutil.Must(mcp.NewHandler(svc, nil, mcp.WithAuthenticator(f)))

	for _, c := range []struct {
		header string
		want   int
	}{
		{"", 401},
		{"Custom bad", 401},
		{"Custom forbidden", 403},
		{"Custom internal", 401},
		{"Custom nil", 401},
		{"Custom typed-nil", 401},
	} {
		restErr := domain.ErrUnauthorized
		mcpErr := "unauthorized"
		code := -32001
		if c.want == 403 {
			restErr = domain.ErrForbidden
			mcpErr = "forbidden"
			code = -32003
		}
		for _, req := range [][3]string{
			{"GET", itemsPath, ""},
			{"GET", "/api/v1/openapi.yaml", ""},
			{"POST", "/api/v1/datasets", "malformed"},
			{"DELETE", itemsPath + "/record-alpha", ""},
		} {
			got := authCall(h, req[0], req[1], c.header, req[2])
			want := fmt.Sprintf("{\"error\":%q}\n", restErr.Error())
			if got.Code != c.want || got.Body.String() != want {
				t.Fatalf("%s %s %q: %d %q, want %d %q", req[0], req[1], c.header, got.Code, got.Body.String(), c.want, want)
			}
		}
		for _, m := range []http.Handler{h, standalone} {
			got := authCall(m, "POST", "/mcp", c.header, mcpListItems)
			want := fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":null,\"error\":{\"code\":%d,\"message\":%q}}\n", code, mcpErr)
			if got.Code != c.want || got.Body.String() != want {
				t.Fatalf("mcp %q: %d %q, want %d %q", c.header, got.Code, got.Body.String(), c.want, want)
			}
		}
	}
	if got := authCall(h, "DELETE", itemsPath+"/record-alpha", "Custom alpha", ""); got.Code != 403 {
		t.Fatalf("service capability: %d %s", got.Code, got.Body)
	}
	if !errors.Is(domain.ErrUnauthenticated, domain.ErrUnauthorized) || !errors.Is(domain.ErrInvalidCredentials, domain.ErrUnauthorized) {
		t.Fatal("authentication errors must match ErrUnauthorized")
	}
}

func TestAuthenticatorTenantPrincipalIsolation(t *testing.T) {
	svc := authService(t)
	f := &fakeAuthenticator{}
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{}, httpapi.WithAuthenticator(f)))
	standalone := testutil.Must(mcp.NewHandler(svc, httpapi.PrincipalFunc(f)))

	check := func(hdr, own, other string) {
		t.Helper()
		for _, got := range []*httptest.ResponseRecorder{
			authCall(h, "GET", itemsPath, hdr, ""),
			authCall(h, "GET", itemsPath+"?limit=10", hdr, ""),
			authCall(h, "POST", "/mcp", hdr, mcpListItems),
			authCall(standalone, "POST", "/mcp", hdr, mcpListItems),
		} {
			if got.Code != 200 || !strings.Contains(got.Body.String(), "record-"+own) || strings.Contains(got.Body.String(), "record-"+other) {
				t.Fatalf("%s: %d %s", hdr, got.Code, got.Body)
			}
		}
		if got := authCall(h, "GET", itemsPath+"/record-"+other, hdr, ""); got.Code != 404 {
			t.Fatalf("cross-tenant read: %d %s", got.Code, got.Body)
		}
	}
	check("Custom alpha", "alpha", "beta")
	check("Custom beta", "beta", "alpha")

	body := `{"id":"beta-new","data":{"t":"x"}}`
	if got := authCall(h, "POST", itemsPath, "Custom alpha", body); got.Code != 403 {
		t.Fatalf("read-only tenant write: %d %s", got.Code, got.Body)
	}
	if got := authCall(h, "POST", "/mcp", "Custom alpha", mcpCreate); !strings.Contains(got.Body.String(), "forbidden") {
		t.Fatalf("read-only tenant mcp write: %d %s", got.Code, got.Body)
	}

	if err := svc.SetTenantField(""); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetCollectionTenantField("app", "items", "tenant_id"); err != nil {
		t.Fatal(err)
	}
	svc.SetTenantStrict(true)
	check("Custom alpha", "alpha", "beta")
	if got := authCall(h, "GET", "/api/v1/datasets/app/collections/other/records", "Custom alpha", ""); got.Code != 403 {
		t.Fatalf("strict rest: %d %s", got.Code, got.Body)
	}
	other := mcpTool("records.list", `{"datasetId":"app","collection":"other"}`)
	if got := authCall(h, "POST", "/mcp", "Custom alpha", other); !strings.Contains(got.Body.String(), "tenant_unconfigured") {
		t.Fatalf("strict mcp: %d %s", got.Code, got.Body)
	}

	if got := authCall(h, "POST", itemsPath, "Custom beta", body); got.Code != 201 || !strings.Contains(got.Body.String(), "\"tenant_id\":\"beta\"") {
		t.Fatalf("tenant write: %d %s", got.Code, got.Body)
	}
}

func TestServerAuthenticationDependencyDirection(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "github.com/fastygo/server/...").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, forbidden := range []string{"go.laravel.com", "github.com/fastygo/auth"} {
			if dep == forbidden || strings.HasPrefix(dep, forbidden+"/") {
				t.Fatalf("server depends on %s", dep)
			}
		}
	}
}
