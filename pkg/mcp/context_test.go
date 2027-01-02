package mcp_test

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
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type interruptedDatasets struct {
	*memory.Store
	err error
}

func (s interruptedDatasets) ListDatasets(context.Context) ([]domain.Dataset, error) {
	return nil, fmt.Errorf("storage: %w", s.err)
}

func TestMCPRequestContextErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		before    error
		status    int
		code      int
		wantError bool
	}{
		{name: "pre-canceled", err: errors.New("unused"), before: context.Canceled, status: 499},
		{name: "expired request", err: errors.New("unused"), before: context.DeadlineExceeded, status: 504, code: mcp.CodeDeadlineExceeded},
		{name: "tool canceled", err: context.Canceled, status: 499, code: mcp.CodeRequestCanceled},
		{name: "tool deadline", err: context.DeadlineExceeded, status: 504, code: mcp.CodeDeadlineExceeded},
		{name: "internal", err: errors.New("disk failure"), status: 200, code: -32000, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			st := memory.NewStore()
			svc := service.NewCoreService(interruptedDatasets{Store: st, err: tc.err}, st, st, st, st)
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			h := testutil.Must(mcp.NewHandler(svc, func(*http.Request) domain.Principal { return domain.OfflinePrincipal{} }, mcp.WithLogger(logger)))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.before == context.Canceled {
				cancel()
			}
			var requestCtx context.Context = ctx
			if tc.before == context.DeadlineExceeded {
				expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer stop()
				requestCtx = expired
			}
			rec := httptest.NewRecorder()
			body := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"datasets.list\"}}")
			h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(http.MethodPost, "/mcp", body).WithContext(requestCtx))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.code == 0 {
				if rec.Body.Len() != 0 {
					t.Errorf("disconnected client received body: %s", rec.Body.String())
				}
			} else {
				var response struct {
					ID    int `json:"id"`
					Error struct {
						Code int `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response.Error.Code != tc.code || response.ID != 1 {
					t.Errorf("response = %s, decode error = %v", rec.Body.String(), err)
				}
			}
			if got := strings.Contains(logs.String(), "\"level\":\"ERROR\""); got != tc.wantError {
				t.Errorf("error logged = %v, want %v; logs: %s", got, tc.wantError, logs.String())
			}
		})
	}
}
