package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/sqlite"
)

type contextDatasetStore struct {
	*memory.Store
	err    error
	cancel context.CancelFunc
	calls  int
}

func (s *contextDatasetStore) ListDatasets(ctx context.Context) ([]domain.Dataset, error) {
	s.calls++
	if s.cancel != nil {
		s.cancel()
	}
	if s.err != nil {
		return nil, fmt.Errorf("list datasets: %w", s.err)
	}
	return s.Store.ListDatasets(ctx)
}

func TestRequestCancellationAndDeadlines(t *testing.T) {
	internalErr := errors.New("storage failure")
	cases := []struct {
		name      string
		storeErr  error
		preCancel bool
		preExpire bool
		during    string
		status    int
		mcpStatus int
		errorLog  bool
		useSQLite bool
	}{
		{name: "pre-canceled", preCancel: true, status: httpapi.StatusClientClosedRequest, mcpStatus: httpapi.StatusClientClosedRequest},
		{name: "pre-canceled sqlite", preCancel: true, useSQLite: true, status: 499, mcpStatus: 499},
		{name: "pre-expired", preExpire: true, status: 504, mcpStatus: 504},
		{name: "canceled during request", storeErr: internalErr, during: "cancel", status: 499, mcpStatus: 499},
		{name: "deadline during request", storeErr: internalErr, during: "deadline", status: 504, mcpStatus: 504},
		{name: "wrapped cancellation", storeErr: context.Canceled, status: 499, mcpStatus: 499},
		{name: "wrapped deadline", storeErr: context.DeadlineExceeded, status: 504, mcpStatus: 504},
		{name: "internal error", storeErr: internalErr, status: 500, mcpStatus: 200, errorLog: true},
		{name: "not found", storeErr: domain.ErrNotFound, status: 404, mcpStatus: 200},
	}
	for _, transport := range []string{"rest", "mcp", "embedded mcp"} {
		for _, tc := range cases {
			t.Run(transport+"/"+tc.name, func(t *testing.T) {
				var logs bytes.Buffer
				logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
				previous := slog.Default()
				slog.SetDefault(logger)
				t.Cleanup(func() { slog.SetDefault(previous) })

				st := memory.NewStore()
				ds := &contextDatasetStore{Store: st, err: tc.storeErr}
				svc := service.NewCoreService(ds, st, st, st, st)
				if tc.useSQLite {
					sqlStore, err := sqlite.Open(context.Background(), ":memory:")
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = sqlStore.Close() })
					svc = service.NewCoreService(sqlStore, sqlStore, sqlStore, sqlStore, sqlStore)
				}

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var requestCtx context.Context = ctx
				if tc.preCancel {
					cancel()
				}
				if tc.preExpire {
					expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
					defer stop()
					requestCtx = expired
				}
				if tc.during == "cancel" {
					ds.cancel = cancel
				}
				if tc.during == "deadline" {
					d := &switchableDeadline{Context: ctx}
					requestCtx = d
					ds.cancel = d.expire
				}

				var h http.Handler
				method, path, body := http.MethodGet, "/api/v1/datasets", ""
				switch transport {
				case "rest":
					h = testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}))
				case "mcp":
					h = testutil.Must(mcp.NewHandler(svc, func(*http.Request) domain.Principal { return domain.OfflinePrincipal{} }))
				case "embedded mcp":
					h = testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}, httpapi.WithAuthenticator(httpapi.StaticTokens(httpapi.Config{OfflineMode: true}))))
				}
				if transport != "rest" {
					method, path = http.MethodPost, "/mcp"
					body = `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"datasets.list","arguments":{}}}`
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(requestCtx))

				want := tc.status
				if transport != "rest" {
					want = tc.mcpStatus
				}
				if rec.Code != want {
					t.Fatalf("status = %d, want %d; body = %s; logs = %s", rec.Code, want, rec.Body.String(), logs.String())
				}
				if (tc.preCancel || tc.preExpire) && ds.calls != 0 {
					t.Errorf("ended request reached the store")
				}
				if want == 499 && rec.Body.Len() != 0 && (transport == "rest" || tc.name != "wrapped cancellation") {
					t.Errorf("canceled request wrote a body: %s", rec.Body.String())
				}
				if transport == "rest" && want == 504 {
					var b map[string]string
					if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b["error"] != httpapi.ErrorCodeGatewayTimeout {
						t.Errorf("timeout body = %s", rec.Body.String())
					}
				}
				if transport != "rest" && want == 504 {
					var b struct {
						JSONRPC string `json:"jsonrpc"`
						Error   struct {
							Code int               `json:"code"`
							Data map[string]string `json:"data"`
						} `json:"error"`
					}
					if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.JSONRPC != "2.0" || b.Error.Code != mcp.CodeDeadlineExceeded || b.Error.Data["reason"] != "gateway_timeout" {
						t.Errorf("MCP timeout body = %s", rec.Body.String())
					}
				}
				if transport != "rest" && tc.name == "wrapped cancellation" {
					var b struct {
						Error struct {
							Code int `json:"code"`
						} `json:"error"`
					}
					if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.Error.Code != mcp.CodeRequestCanceled {
						t.Errorf("MCP cancellation body = %s", rec.Body.String())
					}
				}
				gotErrorLog := false
				for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
					if line == "" {
						continue
					}
					var entry map[string]any
					if err := json.Unmarshal([]byte(line), &entry); err != nil {
						t.Fatalf("invalid log %q: %v", line, err)
					}
					if entry["level"] == "ERROR" || entry["level"] == "WARN" {
						gotErrorLog = true
					}
				}
				if gotErrorLog != tc.errorLog {
					t.Errorf("error log = %v, want %v; logs = %s", gotErrorLog, tc.errorLog, logs.String())
				}
			})
		}
	}
}

type switchableDeadline struct {
	context.Context
	mu      sync.Mutex
	expired bool
}

func (c *switchableDeadline) expire() {
	c.mu.Lock()
	c.expired = true
	c.mu.Unlock()
}

func (c *switchableDeadline) Err() error {
	c.mu.Lock()
	expired := c.expired
	c.mu.Unlock()
	if expired {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

func TestCustomErrorLogger(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	st := memory.NewStore()
	ds := &contextDatasetStore{Store: st, err: errors.New("custom logger failure")}
	svc := service.NewCoreService(ds, st, st, st, st)
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{OfflineMode: true}, httpapi.WithLogger(logger)))
	for _, path := range []string{"/api/v1/datasets", "/mcp"} {
		logs.Reset()
		var req *http.Request
		if path == "/mcp" {
			req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"datasets.list"}}`))
		} else {
			req = httptest.NewRequest(http.MethodGet, path, nil)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(testutil.WithDeadlines(rec), req)
		if !strings.Contains(logs.String(), "custom logger failure") || !strings.Contains(logs.String(), "ERROR") {
			t.Errorf("%s: custom logger missed error: %s", path, logs.String())
		}
	}
	logs.Reset()
	standalone := testutil.Must(mcp.NewHandler(svc, func(*http.Request) domain.Principal { return domain.OfflinePrincipal{} }, mcp.WithLogger(logger)))
	standalone.ServeHTTP(testutil.WithDeadlines(httptest.NewRecorder()), httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"datasets.list"}}`)))
	if !strings.Contains(logs.String(), "custom logger failure") {
		t.Errorf("standalone MCP logger missed error: %s", logs.String())
	}
}

func TestAuthenticatorContextErrors(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	for _, tc := range []struct {
		err  error
		want int
	}{
		{fmt.Errorf("secret detail: %w", context.Canceled), 499},
		{fmt.Errorf("secret detail: %w", context.DeadlineExceeded), 504},
		{errors.New("secret detail"), 401},
	} {
		logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
		auth := httpapi.AuthenticatorFunc(func(*http.Request) (domain.Principal, error) { return nil, tc.err })
		handlers := []http.Handler{
			testutil.Must(httpapi.NewHandler(svc, httpapi.Config{}, httpapi.WithAuthenticator(auth), httpapi.WithLogger(logger))),
		}
		rec := httptest.NewRecorder()
		handlers[0].ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(http.MethodGet, "/api/v1/datasets", nil))
		all := []*httptest.ResponseRecorder{rec}
		for _, h := range []http.Handler{
			handlers[0],
			testutil.Must(mcp.NewHandler(svc, nil, mcp.WithAuthenticator(auth), mcp.WithLogger(logger))),
			testutil.Must(mcp.NewHandler(svc, httpapi.PrincipalFunc(auth), mcp.WithLogger(logger))),
		} {
			r := httptest.NewRecorder()
			h.ServeHTTP(testutil.WithDeadlines(r), httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)))
			all = append(all, r)
		}
		for i, r := range all {
			if r.Code != tc.want || strings.Contains(r.Body.String(), "secret detail") {
				t.Errorf("handler %d, error %v: status %d body %s", i, tc.err, r.Code, r.Body.String())
			}
		}
	}
	if got := httpapi.ClassifyError(nil, nil); got != http.StatusOK {
		t.Errorf("nil error status = %d", got)
	}
}
