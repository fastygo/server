package httpapi_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/httpapi"
)

type opaqueDeadlineWriter struct{ http.ResponseWriter }

type unreadTrackingBody struct {
	io.ReadCloser
	reads  atomic.Int32
	closes atomic.Int32
}

func (b *unreadTrackingBody) Read(p []byte) (int, error) {
	b.reads.Add(1)
	return b.ReadCloser.Read(p)
}

func (b *unreadTrackingBody) Close() error {
	b.closes.Add(1)
	return b.ReadCloser.Close()
}

func TestUnsupportedBodyDeadlineFailsWithoutReading(t *testing.T) {
	for _, path := range []string{"/api/v1/datasets", importPath, "/mcp"} {
		t.Run(path, func(t *testing.T) {
			f := newBodyFixture(t, httpapi.Config{})
			snapshot := exportedImport(t, f.h)
			var logs bytes.Buffer
			f.h = testutil.Must(httpapi.NewHandler(f.svc, httpapi.Config{OfflineMode: true},
				httpapi.WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))))

			releaseCount := 0
			httpapi.SetImportReleaseHook(f.h, func() { releaseCount++ })
			body := &unreadTrackingBody{ReadCloser: io.NopCloser(strings.NewReader(snapshot))}
			req := httptest.NewRequest(http.MethodPost, path, body)
			req.Body = body
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(opaqueDeadlineWriter{rec}, req)

			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), httpapi.ErrorCodeBodyDeadlineUnsupported) {
				t.Fatalf("response = %s", rec.Body.String())
			}
			if path != "/mcp" && strings.TrimSpace(rec.Body.String()) != `{"error":"body_deadline_unsupported"}` {
				t.Fatalf("REST response = %s", rec.Body.String())
			}
			if body.reads.Load() != 0 || body.closes.Load() != 0 {
				t.Fatalf("body reads = %d, closes = %d; want neither", body.reads.Load(), body.closes.Load())
			}
			if got := strings.Count(logs.String(), "level=ERROR"); got != 1 {
				t.Fatalf("error logs = %d, want 1: %s", got, logs.String())
			}
			if path == importPath {
				if releaseCount != 1 || httpapi.ImportSlotsInUse(f.h) != 0 {
					t.Fatalf("import release count = %d, slots = %d", releaseCount, httpapi.ImportSlotsInUse(f.h))
				}
			}

			ok := bodyDo(f.h, http.MethodPost, importPath, strings.NewReader(snapshot))
			if ok.Code != http.StatusOK {
				t.Fatalf("import after rejected request: %d %s", ok.Code, ok.Body.String())
			}
		})
	}
}
