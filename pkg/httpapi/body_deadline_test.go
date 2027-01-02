package httpapi_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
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
)

type deadlineBody struct {
	io.ReadCloser
	total    atomic.Int64
	progress chan struct{}
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.total.Add(int64(n))
		select {
		case b.progress <- struct{}{}:
		default:
		}
	}
	return n, err
}

type unwrapResponseWriter struct {
	http.ResponseWriter
}

func (w unwrapResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type deadlineUpload struct {
	f        *bodyFixture
	srv      *httptest.Server
	conn     net.Conn
	reader   *bufio.Reader
	body     *deadlineBody
	released chan struct{}
	snapshot string
}

func startDeadlineUpload(t *testing.T, cfg httpapi.Config, path string, length int, mode string) *deadlineUpload {
	t.Helper()
	f := newBodyFixture(t, cfg)
	cfg.OfflineMode = true
	f.h = testutil.Must(httpapi.NewHandler(f.svc, cfg, httpapi.WithLogger(slog.New(slog.DiscardHandler))))
	u := &deadlineUpload{f: f, snapshot: exportedImport(t, f.h), released: make(chan struct{}, 8)}
	u.body = &deadlineBody{progress: make(chan struct{}, 1)}
	httpapi.SetImportReleaseHook(f.h, func() { u.released <- struct{}{} })

	var first atomic.Bool
	first.Store(true)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if first.CompareAndSwap(true, false) {
			u.body.ReadCloser = r.Body
			r.Body = u.body
			switch mode {
			case "unwrap":
				w = unwrapResponseWriter{w}
			}
		}
		f.h.ServeHTTP(w, r)
	}))
	srv.Start()
	u.srv = srv
	t.Cleanup(srv.Close)

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	u.conn = conn
	u.reader = bufio.NewReader(conn)
	t.Cleanup(func() { conn.Close() })

	eol := string([]byte{13, 10})
	headers := []string{"POST " + path + " HTTP/1.1", "Host: example.test", "Content-Type: application/json", fmt.Sprintf("Content-Length: %d", length), "", ""}
	if _, err := io.WriteString(conn, strings.Join(headers, eol)); err != nil {
		t.Fatal(err)
	}
	return u
}

func (u *deadlineUpload) send(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(u.conn, s); err != nil {
		t.Fatalf("send upload: %v", err)
	}
}

func (u *deadlineUpload) waitBytes(t *testing.T, want int64) {
	t.Helper()
	guard := time.NewTimer(10 * time.Second)
	defer guard.Stop()
	for u.body.total.Load() < want {
		select {
		case <-u.body.progress:
		case <-guard.C:
			t.Fatalf("server read %d bytes, want %d", u.body.total.Load(), want)
		}
	}
}

func (u *deadlineUpload) response(t *testing.T) (int, string, bool) {
	t.Helper()
	_ = u.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(u.reader, nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, strings.TrimSpace(string(body)), resp.Close
}

func (u *deadlineUpload) requireTimeoutAndReuse(t *testing.T) {
	t.Helper()
	select {
	case <-u.released:
	case <-time.After(10 * time.Second):
		t.Fatal("import slot was not released after body timeout")
	}
	if got := httpapi.ImportSlotsInUse(u.f.h); got != 0 {
		t.Fatalf("import slots in use = %d, want 0", got)
	}
	code, body, closed := u.response(t)
	if code != http.StatusRequestTimeout || body != `{"error":"request_body_timeout"}` {
		t.Fatalf("timeout response: %d %s", code, body)
	}
	if !closed {
		t.Fatal("timeout response did not close the connection")
	}
	u.requireNewImport(t)
}

func (u *deadlineUpload) requireNewImport(t *testing.T) {
	t.Helper()
	resp, err := u.srv.Client().Post(u.srv.URL+importPath, "application/json", strings.NewReader(u.snapshot))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new import: %d %s", resp.StatusCode, body)
	}
}

func TestSlowTrickleImportTimesOut(t *testing.T) {
	t.Parallel()
	// The idle timeout is much longer than the test, so only the throughput
	// check can end this upload.
	u := startDeadlineUpload(t, httpapi.Config{
		SnapshotImportIdleTimeout: time.Hour,
		SnapshotImportWindow:      300 * time.Millisecond,
		SnapshotImportMinBytes:    4096,
	}, importPath, 100000, "unwrap")
	u.send(t, "{")
	u.waitBytes(t, 1)
	u.send(t, " ")
	u.waitBytes(t, 2)
	requireImportBusy(t, u.f.h, importPath)

	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if _, err := io.WriteString(u.conn, " "); err != nil {
					return
				}
			}
		}
	}()
	defer func() {
		close(stop)
		<-stopped
	}()

	u.requireTimeoutAndReuse(t)
	if got := u.body.total.Load(); got < 2 {
		t.Fatalf("server received %d bytes; trickle did not continue before timeout", got)
	}
}

func TestIdleImportTimesOut(t *testing.T) {
	t.Parallel()
	u := startDeadlineUpload(t, httpapi.Config{
		SnapshotImportIdleTimeout: 200 * time.Millisecond,
		SnapshotImportWindow:      time.Hour,
		SnapshotImportMinBytes:    1,
	}, importPath, 100000, "")
	u.send(t, "{")
	u.waitBytes(t, 1)
	requireImportBusy(t, u.f.h, importPath)
	u.requireTimeoutAndReuse(t)
}

func TestSteadyLargeImportOutlivesIdleTimeout(t *testing.T) {
	t.Parallel()
	const idle = 800 * time.Millisecond
	f := newBodyFixture(t, httpapi.Config{})
	snapshot := exportedImport(t, f.h)
	const chunks = 8
	payload := snapshot + strings.Repeat(" ", chunks*(64<<10)-len(snapshot))

	u := startDeadlineUpload(t, httpapi.Config{
		SnapshotImportIdleTimeout: idle,
		SnapshotImportWindow:      1500 * time.Millisecond,
		SnapshotImportMinBytes:    1024,
	}, importPath, len(payload), "")

	start := time.Now()
	size := len(payload) / chunks
	for i := 0; i < chunks; i++ {
		if i > 0 {
			// Pace the upload so that the whole transfer exceeds the idle timeout.
			<-time.After(150 * time.Millisecond)
		}
		u.send(t, payload[i*size:(i+1)*size])
		u.waitBytes(t, int64((i+1)*size))
	}
	if elapsed := time.Since(start); elapsed <= idle {
		t.Fatalf("upload took %v, want longer than idle timeout %v", elapsed, idle)
	}
	code, body, _ := u.response(t)
	if code != http.StatusOK {
		t.Fatalf("steady upload: %d %s", code, body)
	}
	waitImportSignal(t, u.released)
	if got := httpapi.ImportSlotsInUse(u.f.h); got != 0 {
		t.Fatalf("import slots in use = %d, want 0", got)
	}
}

func TestNormalBodyTimeoutUsesNormalSettings(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/api/v1/datasets", "/mcp"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			u := startDeadlineUpload(t, httpapi.Config{
				RequestBodyIdleTimeout:    150 * time.Millisecond,
				SnapshotImportIdleTimeout: time.Hour,
			}, path, 1000, "")
			u.send(t, "{")
			code, body, _ := u.response(t)
			if code != http.StatusRequestTimeout {
				t.Fatalf("timeout response: %d %s", code, body)
			}
			if strings.HasSuffix(path, "/mcp") {
				if !strings.Contains(body, "request_body_timeout") || !strings.Contains(body, "-32048") {
					t.Fatalf("MCP response: %s", body)
				}
			} else if body != `{"error":"request_body_timeout"}` {
				t.Fatalf("REST response: %s", body)
			}
		})
	}
}

func TestImportUsesSeparateDeadlineSettings(t *testing.T) {
	t.Parallel()
	f := newBodyFixture(t, httpapi.Config{})
	snapshot := exportedImport(t, f.h)
	u := startDeadlineUpload(t, httpapi.Config{
		RequestBodyIdleTimeout:    100 * time.Millisecond,
		RequestBodyWindow:         100 * time.Millisecond,
		SnapshotImportIdleTimeout: time.Hour,
		SnapshotImportWindow:      time.Hour,
	}, importPath, len(snapshot), "")
	u.send(t, snapshot[:1])
	u.waitBytes(t, 1)
	<-time.After(250 * time.Millisecond)
	requireImportBusy(t, u.f.h, importPath)
	u.send(t, snapshot[1:])
	code, body, _ := u.response(t)
	if code != http.StatusOK {
		t.Fatalf("import with separate settings: %d %s", code, body)
	}
}

func TestBodyDeadlineConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		field string
		cfg   httpapi.Config
	}{
		{"RequestBodyIdleTimeout", httpapi.Config{RequestBodyIdleTimeout: -1}},
		{"RequestBodyWindow", httpapi.Config{RequestBodyWindow: -1}},
		{"RequestBodyMinBytes", httpapi.Config{RequestBodyMinBytes: -1}},
		{"SnapshotImportIdleTimeout", httpapi.Config{SnapshotImportIdleTimeout: -1}},
		{"SnapshotImportWindow", httpapi.Config{SnapshotImportWindow: -1}},
		{"SnapshotImportMinBytes", httpapi.Config{SnapshotImportMinBytes: -1}},
	} {
		if err := tc.cfg.Validate(); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: %v", tc.field, err)
		}
	}
	for _, cfg := range []mcp.Config{
		{RequestBodyIdleTimeout: -1},
		{RequestBodyWindow: -1},
		{RequestBodyMinBytes: -1},
	} {
		if err := cfg.Validate(); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("MCP config %+v: %v", cfg, err)
		}
	}
	if err := (httpapi.Config{}).Validate(); err != nil {
		t.Fatal(err)
	}
}
