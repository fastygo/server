package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

type httpCountingGate struct {
	*sqlstore.PauseGate
	entries atomic.Int32
}

func (g *httpCountingGate) Enter(ctx context.Context) (func(), error) {
	g.entries.Add(1)
	return g.PauseGate.Enter(ctx)
}

func gateJSON(s string) string { return strings.ReplaceAll(s, "'", string(rune(34))) }

func TestWriteGateHTTPAndMCP(t *testing.T) {
	ctx := context.Background()
	g := &httpCountingGate{PauseGate: sqlstore.NewPauseGate(5 * time.Millisecond)}
	st, err := sqlite.OpenWithOptions(ctx, ":memory:", sqlstore.WithWriteGate(g))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.NewCoreService(st, st, st, st, st)
	rest := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}))
	rpc := testutil.Must(mcp.NewHandler(svc, func(*http.Request) domain.Principal { return domain.OfflinePrincipal{} }))

	call := func(h http.Handler, c context.Context, method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(c))
		return rec
	}
	pause := func() func() {
		resume, err := g.Pause(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return resume
	}
	snapshot := func(id string, since int64) func() string {
		return func() string {
			snap, err := st.ExportSnapshot(ctx, "shop", since)
			if err != nil {
				t.Fatal(err)
			}
			snap.Collections = map[string][]domain.Record{"products": {{ID: id, DatasetID: "shop", Collection: "products", Version: 1, Data: map[string]any{"title": id}}}}
			snap.Tombstones = nil
			b, err := json.Marshal(snap)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
	fixed := func(s string) func() string { return func() string { return gateJSON(s) } }

	const records = "/api/v1/datasets/shop/collections/products/records"
	steps := []struct {
		method, path string
		body         func() string
	}{
		{"POST", "/api/v1/datasets", fixed("{'id':'shop','name':'Shop','entityModel':{'$schema':'urn:smarty-cab:entity:3','version':3,'name':'shop','collections':[{'name':'products','fields':[{'name':'title','type':'string','required':true}]}]}}")},
		{"POST", records, fixed("{'id':'p1','data':{'title':'Widget'}}")},
		{"PATCH", records + "/p1", fixed("{'version':1,'data':{'title':'Changed'}}")},
		{"POST", "/api/v1/datasets/shop/indexes", fixed("{'name':'by-title','collection':'products','fields':['title']}")},
		{"POST", "/api/v1/datasets/shop/snapshot", snapshot("full", 0)},
		{"POST", "/api/v1/datasets/shop/snapshot", snapshot("delta", 1)},
		{"DELETE", "/api/v1/datasets/shop/conflicts/products/p1", func() string {
			if err := st.RecordSyncConflicts(ctx, []domain.SyncConflict{{DatasetID: "shop", Collection: "products", ID: "p1", Version: 1}}); err != nil {
				t.Fatal(err)
			}
			return ""
		}},
		{"DELETE", records + "/p1", fixed("")},
	}
	for _, step := range steps {
		body := step.body()
		name := step.method + " " + step.path
		resume := pause()
		before := g.entries.Load()
		rec := call(rest, ctx, step.method, step.path, body)
		resume()
		var response map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &response)
		if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" || response["error"] != httpapi.ErrorCodeWritePaused {
			t.Fatalf("%s: status %d, Retry-After %q, body %s", name, rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
		}
		if g.entries.Load() != before+1 {
			t.Fatalf("%s: rejected request entered gate %d times, want 1", name, g.entries.Load()-before)
		}
		before = g.entries.Load()
		rec = call(rest, ctx, step.method, step.path, body)
		if rec.Code < 200 || rec.Code >= 300 {
			t.Fatalf("%s after resume: status %d, body %s", name, rec.Code, rec.Body.String())
		}
		if g.entries.Load() <= before {
			t.Fatalf("%s: successful write did not enter gate", name)
		}
	}

	resume := pause()
	before := g.entries.Load()
	for _, path := range []string{"/api/v1/datasets", records, "/api/v1/datasets/shop/snapshot"} {
		rec := call(rest, ctx, "GET", path, "")
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s during pause: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	mcpCode := func(rec *httptest.ResponseRecorder) (int, string) {
		t.Helper()
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("MCP body %s: %v", rec.Body.String(), err)
		}
		raw, ok := body["error"]
		if !ok {
			return 0, ""
		}
		var e map[string]any
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Fatal(err)
		}
		code, _ := e["code"].(float64)
		var reason string
		if data, ok := e["data"].(map[string]any); ok {
			reason, _ = data["reason"].(string)
		}
		return int(code), reason
	}
	list := call(rpc, ctx, "POST", "/mcp", gateJSON("{'jsonrpc':'2.0','id':1,'method':'tools/call','params':{'name':'datasets.list','arguments':{}}}"))
	if code, _ := mcpCode(list); list.Code != http.StatusOK || code != 0 {
		t.Errorf("MCP read during pause: %d %s", list.Code, list.Body.String())
	}
	if g.entries.Load() != before {
		t.Error("HTTP or MCP reads entered the write gate")
	}

	mcpBody := gateJSON("{'jsonrpc':'2.0','id':1,'method':'tools/call','params':{'name':'records.create','arguments':{'datasetId':'shop','collection':'products','id':'mcp1','data':{'title':'MCP'}}}}")
	for _, h := range []http.Handler{rpc, rest} {
		rec := call(h, ctx, "POST", "/mcp", mcpBody)
		if code, reason := mcpCode(rec); code != mcp.CodeWritePaused || reason != httpapi.ErrorCodeWritePaused || rec.Header().Get("Retry-After") != "1" {
			t.Errorf("MCP paused write: %d %s, Retry-After %q", rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
		}
	}

	recordBody := gateJSON("{'id':'canceled','data':{'title':'x'}}")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if rec := call(rest, canceled, "POST", records, recordBody); rec.Code != 499 {
		t.Errorf("canceled write: %d %s", rec.Code, rec.Body.String())
	}
	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	if rec := call(rest, expired, "POST", records, recordBody); rec.Code != 504 {
		t.Errorf("expired write: %d %s", rec.Code, rec.Body.String())
	}
	resume()

	if rec := call(rpc, ctx, "POST", "/mcp", mcpBody); rec.Code != 200 {
		t.Fatalf("MCP write after resume: %s", rec.Body.String())
	} else if code, _ := mcpCode(rec); code != 0 {
		t.Fatalf("MCP write after resume: %s", rec.Body.String())
	}
}

func TestWriteGateErrorClassification(t *testing.T) {
	ctx := context.Background()
	pg := sqlstore.NewPauseGate(time.Second)
	st, err := sqlite.OpenWithOptions(ctx, ":memory:", sqlstore.WithWriteGate(pg))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	resume, err := pg.Pause(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()

	for _, tc := range []struct {
		name   string
		want   int
		cancel bool
	}{
		{name: "cancel while waiting", want: 499, cancel: true},
		{name: "deadline while waiting", want: 504},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
			defer cancel()
			if tc.cancel {
				time.AfterFunc(5*time.Millisecond, cancel)
			}
			_, _, err := st.RecordIdempotency(c, "shop", "key", "record")
			var gateErr *sqlstore.WriteGateError
			if !errors.As(err, &gateErr) {
				t.Fatalf("got %v, want write gate error", err)
			}
			if got := httpapi.ClassifyError(nil, err); got != tc.want {
				t.Fatalf("ClassifyError = %d, want %d (%v)", got, tc.want, err)
			}
			rec := httptest.NewRecorder()
			httpapi.WriteError(rec, httptest.NewRequest("POST", "/", nil), err)
			if rec.Code != tc.want || rec.Header().Get("Retry-After") != "" {
				t.Fatalf("WriteError = %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
			}
		})
	}

	err = &sqlstore.WriteGateError{Err: errors.New("custom gate rejected write")}
	if got := httpapi.ClassifyError(ctx, err); got != 503 {
		t.Fatalf("custom gate error: %d", got)
	}
	rec := httptest.NewRecorder()
	httpapi.WriteError(rec, httptest.NewRequest("POST", "/", nil), err)
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("custom gate response: %d %s", rec.Code, rec.Body.String())
	}
}
