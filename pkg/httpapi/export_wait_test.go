package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
)

type deadlineContext struct {
	context.Context
	done chan struct{}
}

func (c deadlineContext) Done() <-chan struct{} { return c.done }
func (c deadlineContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func exportWaitFixture(t *testing.T, cfg httpapi.Config) (*bodyFixture, chan struct{}) {
	t.Helper()
	f := newBodyFixture(t, cfg)
	cfg.OfflineMode = true
	f.h = testutil.Must(httpapi.NewHandler(f.svc, cfg, httpapi.WithLogger(slog.New(slog.DiscardHandler))))
	waiting := make(chan struct{}, 32)
	httpapi.SetExportWaitingHook(f.h, func() { waiting <- struct{}{} })
	return f, waiting
}

func startExport(h http.Handler, ctx context.Context) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(http.MethodGet, importPath, nil).WithContext(ctx))
		done <- rec
	}()
	return done
}

func requireNoExportWaiters(t *testing.T) {
	t.Helper()
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for _, g := range strings.Split(string(buf[:n]), string([]byte{10, 10})) {
		if strings.Contains(g, "pkg/httpapi.(*Handler).waitExport(") {
			t.Errorf("export waiter goroutine remains: %s", g)
		}
	}
}

func TestCanceledExportWaiterDoesNotTakeSlot(t *testing.T) {
	f, waiting := exportWaitFixture(t, httpapi.Config{SnapshotExportWait: time.Hour})
	release := httpapi.HoldExport(f.h)
	defer release()

	baseline := runtime.NumGoroutine()
	cancels := make([]context.CancelFunc, 0, 8)
	waiters := make([]<-chan *httptest.ResponseRecorder, 0, 8)
	for i := 0; i < 8; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancels = append(cancels, cancel)
		waiters = append(waiters, startExport(f.h, ctx))
		waitImportSignal(t, waiting)
	}
	for _, cancel := range cancels {
		cancel()
	}
	for _, w := range waiters {
		rec := finishBlockingImport(t, w)
		if rec.Code != httpapi.StatusClientClosedRequest || rec.Body.Len() != 0 {
			t.Fatalf("canceled waiter: %d %s", rec.Code, rec.Body.String())
		}
	}
	if got := httpapi.ExportSlotsInUse(f.h); got != 1 {
		t.Fatalf("export slots in use = %d, want 1", got)
	}

	release()
	release()
	if got := httpapi.ExportSlotsInUse(f.h); got != 0 {
		t.Fatalf("canceled waiter took the released slot: %d in use", got)
	}
	requireNoExportWaiters(t)

	// Allow the waiter goroutines to finish returning to the runtime.
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if got := runtime.NumGoroutine(); got > baseline+2 {
		t.Fatalf("goroutines = %d, baseline %d", got, baseline)
	}

	if rec := bodyDo(f.h, http.MethodGet, importPath, nil); rec.Code != http.StatusOK {
		t.Fatalf("export after canceled waiters: %d %s", rec.Code, rec.Body.String())
	}
	if got := httpapi.ExportSlotsInUse(f.h); got != 0 {
		t.Fatalf("export slots in use = %d, want 0", got)
	}
}

func TestExportWaitDeadline(t *testing.T) {
	f, waiting := exportWaitFixture(t, httpapi.Config{SnapshotExportWait: time.Hour})
	release := httpapi.HoldExport(f.h)
	defer release()

	ctx := deadlineContext{Context: context.Background(), done: make(chan struct{})}
	done := startExport(f.h, ctx)
	waitImportSignal(t, waiting)
	close(ctx.done)
	rec := finishBlockingImport(t, done)
	if rec.Code != http.StatusGatewayTimeout || strings.TrimSpace(rec.Body.String()) != `{"error":"gateway_timeout"}` {
		t.Fatalf("deadline: %d %s", rec.Code, rec.Body.String())
	}

	// A real timer-based request deadline has the same result.
	timed, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	rec = finishBlockingImport(t, startExport(f.h, timed))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("timed deadline: %d %s", rec.Code, rec.Body.String())
	}

	release()
	if got := httpapi.ExportSlotsInUse(f.h); got != 0 {
		t.Fatalf("export slots in use = %d, want 0", got)
	}
	requireNoExportWaiters(t)
}

func TestExportWaitLimit(t *testing.T) {
	f, waiting := exportWaitFixture(t, httpapi.Config{SnapshotExportWait: 10 * time.Millisecond})
	release := httpapi.HoldExport(f.h)
	defer release()

	// Delta exports do not wait for an export slot.
	if rec := bodyDo(f.h, http.MethodGet, importPath+"?since=1", nil); rec.Code != http.StatusOK {
		t.Fatalf("delta export: %d %s", rec.Code, rec.Body.String())
	}

	done := startExport(f.h, context.Background())
	waitImportSignal(t, waiting)
	rec := finishBlockingImport(t, done)
	if rec.Code != http.StatusServiceUnavailable ||
		strings.TrimSpace(rec.Body.String()) != `{"error":"snapshot_export_busy"}` ||
		rec.Header().Get("Retry-After") != "1" ||
		rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("wait limit: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	if got := httpapi.ExportSlotsInUse(f.h); got != 1 {
		t.Fatalf("export slots in use = %d, want 1", got)
	}
	release()
	if got := httpapi.ExportSlotsInUse(f.h); got != 0 {
		t.Fatalf("export slots in use = %d, want 0", got)
	}
	requireNoExportWaiters(t)

	cfg := httpapi.Config{SnapshotExportWait: -time.Second}
	if err := cfg.Validate(); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "SnapshotExportWait") {
		t.Fatalf("negative wait: %v", err)
	}
	if h, err := httpapi.NewHandler(f.svc, cfg); err == nil || h != nil {
		t.Fatalf("negative wait constructor: %v, %v", h, err)
	}
}

func TestExportWaiterAcquiresReleasedSlot(t *testing.T) {
	f, waiting := exportWaitFixture(t, httpapi.Config{SnapshotExportWait: time.Hour})
	release := httpapi.HoldExport(f.h)
	defer release()

	done := startExport(f.h, context.Background())
	waitImportSignal(t, waiting)
	release()
	rec := finishBlockingImport(t, done)
	if rec.Code != http.StatusOK {
		t.Fatalf("waiting export: %d %s", rec.Code, rec.Body.String())
	}
	if got := httpapi.ExportSlotsInUse(f.h); got != 0 {
		t.Fatalf("export slots in use = %d, want 0", got)
	}
}

func TestExportWaitEndsOnClientDisconnect(t *testing.T) {
	f, waiting := exportWaitFixture(t, httpapi.Config{SnapshotExportWait: time.Hour})
	release := httpapi.HoldExport(f.h)
	defer release()

	finished := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		f.h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+importPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	clientDone := make(chan error, 1)
	go func() {
		resp, err := srv.Client().Do(req)
		if err == nil {
			resp.Body.Close()
			clientDone <- fmt.Errorf("unexpected response: %d", resp.StatusCode)
			return
		}
		clientDone <- nil
	}()

	waitImportSignal(t, waiting)
	cancel()
	waitImportSignal(t, finished)
	select {
	case err := <-clientDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("client did not return after cancellation")
	}
	release()
	if got := httpapi.ExportSlotsInUse(f.h); got != 0 {
		t.Fatalf("disconnected waiter took the export slot: %d in use", got)
	}
}
