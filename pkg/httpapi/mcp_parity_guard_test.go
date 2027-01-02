package httpapi_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

// restToMCP maps every REST route, relative to the base path, to the MCP tool
// that calls the same CoreService method.
var restToMCP = map[string]string{
	"GET /capabilities":              "capabilities",
	"GET /openapi.yaml":              "openapi.get",
	"GET /datasets":                  "datasets.list",
	"POST /datasets":                 "datasets.create",
	"PUT /datasets/{dataset}/schema": "datasets.set_schema",
	"GET /datasets/{dataset}/collections/{collection}/records":         "records.list",
	"POST /datasets/{dataset}/collections/{collection}/records":        "records.create",
	"GET /datasets/{dataset}/collections/{collection}/records/{id}":    "records.get",
	"PATCH /datasets/{dataset}/collections/{collection}/records/{id}":  "records.patch",
	"DELETE /datasets/{dataset}/collections/{collection}/records/{id}": "records.delete",
	"POST /datasets/{dataset}/indexes":                                 "indexes.ensure",
	"GET /datasets/{dataset}/jobs/dead":                                "jobs.dead",
	"POST /datasets/{dataset}/jobs/dead/{id}/retry":                    "jobs.retry",
	"POST /datasets/{dataset}/actions/{action}":                        "actions.execute",
	"POST /datasets/{dataset}/mutations/{binding}":                     "intake.submit",
	"GET /datasets/{dataset}/snapshot":                                 "snapshots.export",
	"POST /datasets/{dataset}/snapshot":                                "snapshots.apply",
	"GET /datasets/{dataset}/conflicts":                                "sync.conflicts",
	"DELETE /datasets/{dataset}/conflicts/{collection}/{id}":           "sync.resolve",
}

var exemptRoutes = map[string]bool{"GET /healthz": true, "GET /readyz": true, "POST /mcp": true}

var routeCall = regexp.MustCompile("(?:mux\\.HandleFunc|mux\\.Handle|h\\.protected)\\(\\s*\"")

// registeredRoutes reads the route registrations of the httpapi package source.
// A pattern is either one literal, "GET /healthz", or a base-path concatenation,
// "GET "+bp+"/datasets". Any other form fails the test.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	calls := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		calls += len(routeCall.FindAllString(string(src), -1))
		ast.Inspect(parsed, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok || len(ce.Args) == 0 {
				return true
			}
			sel, ok := ce.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			name := sel.Sel.Name
			isRoute := false
			switch x := sel.X.(type) {
			case *ast.SelectorExpr:
				isRoute = x.Sel.Name == "mux" && (name == "HandleFunc" || name == "Handle")
			case *ast.Ident:
				isRoute = x.Name == "h" && name == "protected"
			}
			if !isRoute {
				return true
			}
			// protected forwards its pattern argument to the mux.
			if _, forwarded := ce.Args[0].(*ast.Ident); forwarded {
				return true
			}
			pattern, ok := routePattern(ce.Args[0])
			if !ok {
				t.Errorf("%s: unrecognized route registration", f)
				return true
			}
			routes = append(routes, pattern)
			return true
		})
	}
	if calls != len(routes) {
		t.Fatalf("found %d route registrations but parsed %d; update registeredRoutes", calls, len(routes))
	}
	sort.Strings(routes)
	return routes
}

func routePattern(e ast.Expr) (string, bool) {
	lit := func(e ast.Expr) (string, bool) {
		bl, ok := e.(*ast.BasicLit)
		if !ok || bl.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(bl.Value)
		return s, err == nil
	}
	if s, ok := lit(e); ok {
		return s, true
	}
	bin, ok := e.(*ast.BinaryExpr)
	if !ok || bin.Op != token.ADD {
		return "", false
	}
	left, ok := bin.X.(*ast.BinaryExpr)
	if !ok || left.Op != token.ADD {
		return "", false
	}
	method, ok := lit(left.X)
	if !ok {
		return "", false
	}
	if id, ok := left.Y.(*ast.Ident); !ok || id.Name != "bp" {
		return "", false
	}
	path, ok := lit(bin.Y)
	if !ok {
		return "", false
	}
	return method + path, true
}

func TestEveryRESTRouteHasMCPTool(t *testing.T) {
	routes := registeredRoutes(t)
	if len(routes) < len(restToMCP)+len(exemptRoutes) {
		t.Fatalf("too few routes parsed: %v", routes)
	}
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}))
	rec := call(h, http.MethodPost, "/mcp", "", "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}")
	var resp struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, tool := range resp.Result.Tools {
		if tool.InputSchema["type"] != "object" {
			t.Errorf("tool %s has no object input schema", tool.Name)
		}
		listed[tool.Name] = true
	}
	var missing []string
	seen := map[string]bool{}
	for _, route := range routes {
		seen[route] = true
		if exemptRoutes[route] {
			continue
		}
		tool, ok := restToMCP[route]
		if !ok {
			missing = append(missing, route+" (no MCP mapping)")
			continue
		}
		if !listed[tool] {
			missing = append(missing, route+" -> "+tool)
		}
	}
	for route := range restToMCP {
		if !seen[route] {
			t.Errorf("mapping for %s matches no registered route", route)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("REST operations without an MCP counterpart: %s", strings.Join(missing, ", "))
	}
}
