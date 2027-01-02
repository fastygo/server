package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/httpapi"
)

const importPath = "/api/v1/datasets/app/snapshot"

type blockingImport struct {
	ctx     context.Context
	started chan struct{}
	release chan struct{}
	once    sync.Once
	body    io.Reader
}

func newBlockingImport(ctx context.Context, body string) *blockingImport {
	return &blockingImport{ctx: ctx, started: make(chan struct{}), release: make(chan struct{}), body: strings.NewReader(body)}
}

func (b *blockingImport) Read(p []byte) (int, error) {
	first := false
	b.once.Do(func() {
		first = true
		close(b.started)
	})
	if first {
		select {
		case <-b.release:
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		}
	}
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.body.Read(p)
}

type countingImportBody struct{ reads atomic.Int32 }

func (c *countingImportBody) Read([]byte) (int, error) {
	c.reads.Add(1)
	return 0, io.EOF
}

type panicImportBody struct{}

func (panicImportBody) Read([]byte) (int, error) { panic("import read failed") }

func waitImportSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for snapshot import")
	}
}

func startBlockingImport(t *testing.T, h http.Handler, b *blockingImport) <-chan *httptest.ResponseRecorder {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(http.MethodPost, importPath, b).WithContext(b.ctx))
		done <- rec
	}()
	waitImportSignal(t, b.started)
	return done
}

func finishBlockingImport(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-done:
		return rec
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for snapshot import to finish")
		return nil
	}
}

func requireImportBusy(t *testing.T, h http.Handler, path string) {
	t.Helper()
	body := &countingImportBody{}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- bodyDo(h, http.MethodPost, path, body) }()
	rec := finishBlockingImport(t, done)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("saturated import: %d %s", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"snapshot_import_busy"}` {
		t.Fatalf("unexpected error body: %s", got)
	}
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q, want 1", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q", got)
	}
	if body.reads.Load() != 0 {
		t.Fatal("rejected import read the request body")
	}
}

func exportedImport(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := bodyDo(h, http.MethodGet, importPath, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func requireImportSuccess(t *testing.T, h http.Handler, snapshot string) {
	t.Helper()
	rec := bodyDo(h, http.MethodPost, importPath, strings.NewReader(snapshot))
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSnapshotImportConcurrency(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{})
	snapshot := exportedImport(t, f.h)

	b := newBlockingImport(context.Background(), snapshot)
	done := startBlockingImport(t, f.h, b)
	requireImportBusy(t, f.h, importPath)
	requireImportBusy(t, f.h, importPath+"?since=1")

	// Exports and ordinary requests do not use import slots.
	if rec := bodyDo(f.h, http.MethodGet, importPath, nil); rec.Code != http.StatusOK {
		t.Fatalf("export during import: %d %s", rec.Code, rec.Body.String())
	}
	if rec := bodyDo(f.h, http.MethodPost, "/api/v1/datasets/app/actions/demo.ping", nil); rec.Code != http.StatusOK {
		t.Fatalf("action during import: %d %s", rec.Code, rec.Body.String())
	}

	close(b.release)
	if rec := finishBlockingImport(t, done); rec.Code != http.StatusOK {
		t.Fatalf("first import: %d %s", rec.Code, rec.Body.String())
	}
	requireImportSuccess(t, f.h, snapshot)
}

func TestSnapshotImportReleasesSlot(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{MaxSnapshotBytes: 4096})
	snapshot := exportedImport(t, f.h)

	t.Run("cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		b := newBlockingImport(ctx, snapshot)
		done := startBlockingImport(t, f.h, b)
		requireImportBusy(t, f.h, importPath)
		cancel()
		rec := finishBlockingImport(t, done)
		if rec.Code != httpapi.StatusClientClosedRequest {
			t.Fatalf("canceled import: %d %s", rec.Code, rec.Body.String())
		}
		requireImportSuccess(t, f.h, snapshot)
	})

	t.Run("errors", func(t *testing.T) {
		for _, tc := range []struct {
			body string
			want int
		}{
			{"{", http.StatusBadRequest},
			{`{"datasetId":"other"}`, http.StatusBadRequest},
			{`{"datasetId":"app"}`, http.StatusBadRequest},
			{strings.Repeat(" ", 4097), http.StatusRequestEntityTooLarge},
		} {
			rec := bodyDo(f.h, http.MethodPost, importPath, strings.NewReader(tc.body))
			if rec.Code != tc.want {
				t.Errorf("body %.30q: %d %s, want %d", tc.body, rec.Code, rec.Body.String(), tc.want)
			}
			requireImportSuccess(t, f.h, snapshot)
		}
	})

	t.Run("panic", func(t *testing.T) {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected panic")
				}
			}()
			bodyDo(f.h, http.MethodPost, importPath, panicImportBody{})
		}()
		requireImportSuccess(t, f.h, snapshot)
	})

}

func TestConfiguredSnapshotImportConcurrency(t *testing.T) {
	f := newBodyFixture(t, httpapi.Config{MaxSnapshotImports: 2})
	snapshot := exportedImport(t, f.h)

	a := newBlockingImport(context.Background(), snapshot)
	b := newBlockingImport(context.Background(), snapshot)
	doneA := startBlockingImport(t, f.h, a)
	doneB := startBlockingImport(t, f.h, b)
	requireImportBusy(t, f.h, importPath)

	close(a.release)
	if rec := finishBlockingImport(t, doneA); rec.Code != http.StatusOK {
		t.Fatalf("first import: %d %s", rec.Code, rec.Body.String())
	}
	requireImportSuccess(t, f.h, snapshot)
	close(b.release)
	if rec := finishBlockingImport(t, doneB); rec.Code != http.StatusOK {
		t.Fatalf("second import: %d %s", rec.Code, rec.Body.String())
	}

	other := testutil.Must(httpapi.NewHandler(f.svc, httpapi.Config{OfflineMode: true}))
	requireImportSuccess(t, other, snapshot)
}
