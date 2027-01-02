package requestbody_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/internal/requestbody"
)

type bareWriter struct{ http.ResponseWriter }

type recordingWriter struct {
	http.ResponseWriter
	mu        sync.Mutex
	deadlines []time.Time
}

func (w *recordingWriter) SetReadDeadline(t time.Time) error {
	w.mu.Lock()
	w.deadlines = append(w.deadlines, t)
	w.mu.Unlock()
	return http.NewResponseController(w.ResponseWriter).SetReadDeadline(t)
}

type unwrapWriter struct{ http.ResponseWriter }

func (w unwrapWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func waitDeadlineSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for signal")
	}
}

func TestDeadlineClearedBeforeLongResponse(t *testing.T) {
	recorder := &recordingWriter{}
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		recorder.ResponseWriter = w
		var v any
		err := requestbody.DecodeWithPolicy(unwrapWriter{recorder}, r, 1024, &v, false, requestbody.Policy{
			IdleTimeout: 100 * time.Millisecond,
			Window:      100 * time.Millisecond,
			MinBytes:    100,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// The response intentionally takes longer than the body deadlines.
		<-time.After(250 * time.Millisecond)
		if err := r.Context().Err(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, strings.Repeat("response", 1024))
	}))
	defer srv.Close()

	resp, err := srv.Client().Post(srv.URL, "application/json", strings.NewReader(`{"ok":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	waitDeadlineSignal(t, done)
	if resp.StatusCode != http.StatusOK || len(body) != len("response")*1024 {
		t.Fatalf("response: %d %.200s", resp.StatusCode, body)
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if len(recorder.deadlines) < 2 {
		t.Fatalf("recorded deadlines: %v", recorder.deadlines)
	}
	if recorder.deadlines[0].IsZero() {
		t.Fatal("initial deadline was not set")
	}
	if !recorder.deadlines[len(recorder.deadlines)-1].IsZero() {
		t.Fatalf("deadline was not cleared: %v", recorder.deadlines)
	}
}

type fallbackResult struct {
	err error
}

func TestUnsupportedDeadlineFallback(t *testing.T) {
	var logs lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	requestbody.ResetUnsupportedLog()

	for _, tc := range []struct {
		name       string
		http2      bool
		connCtx    bool
		interrupts bool
	}{
		{name: "http1"},
		{name: "http1-recorded-connection", connCtx: true, interrupts: true},
		{name: "http2", http2: true, interrupts: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			result := make(chan fallbackResult, 1)
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var v any
				body := &signalReader{ReadCloser: r.Body, started: started}
				r.Body = body
				err := requestbody.DecodeWithPolicy(bareWriter{w}, r, 1024, &v, false, requestbody.Policy{
					IdleTimeout: 100 * time.Millisecond,
					Window:      100 * time.Millisecond,
					MinBytes:    512,
					Import:      true,
					Logger:      logger,
				})
				result <- fallbackResult{err: err}
				if requestbody.TimedOut(err) {
					w.WriteHeader(http.StatusRequestTimeout)
					_, _ = io.WriteString(w, requestbody.BodyTimeout)
				}
			})
			srv := httptest.NewUnstartedServer(h)
			if tc.connCtx {
				srv.Config.ConnContext = requestbody.ConnContext
			}
			if tc.http2 {
				srv.EnableHTTP2 = true
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()

			pr, pw := io.Pipe()
			defer pw.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, pr)
			if err != nil {
				t.Fatal(err)
			}
			type clientResult struct {
				status int
				body   string
				err    error
			}
			clientDone := make(chan clientResult, 1)
			go func() {
				resp, err := srv.Client().Do(req)
				if err != nil {
					clientDone <- clientResult{err: err}
					return
				}
				defer resp.Body.Close()
				b, err := io.ReadAll(resp.Body)
				clientDone <- clientResult{status: resp.StatusCode, body: string(b), err: err}
			}()
			if _, err := io.WriteString(pw, "{"); err != nil {
				t.Fatal(err)
			}
			waitDeadlineSignal(t, started)

			if !tc.interrupts {
				// Closing an HTTP/1 server body from another goroutine waits for
				// the mutex held by the blocked Read.
				select {
				case got := <-result:
					t.Fatalf("HTTP/1 read unexpectedly returned: %v", got.err)
				case <-time.After(600 * time.Millisecond):
				}
				cancel()
				_ = pw.Close()
			}
			select {
			case got := <-result:
				if tc.interrupts && !requestbody.TimedOut(got.err) {
					t.Fatalf("fallback error = %v, want body timeout", got.err)
				}
				if !tc.interrupts && got.err == nil {
					t.Fatal("interrupted upload succeeded")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("fallback decoder did not return")
			}
			if tc.interrupts {
				select {
				case got := <-clientDone:
					if got.err != nil || got.status != http.StatusRequestTimeout || got.body != requestbody.BodyTimeout {
						t.Fatalf("client response: %d %q %v", got.status, got.body, got.err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("client did not receive fallback response")
				}
			}
		})
	}
	if got := strings.Count(logs.String(), "does not support read deadlines"); got != 1 {
		t.Fatalf("fallback log count = %d, want 1; logs: %s", got, logs.String())
	}
}

type signalReader struct {
	io.ReadCloser
	started chan struct{}
	calls   atomic.Int32
}

func (r *signalReader) Read(p []byte) (int, error) {
	// Signal when the decoder reads again after the first byte.
	if r.calls.Add(1) == 2 {
		close(r.started)
	}
	return r.ReadCloser.Read(p)
}

func TestDeadlineReadRenewsOnProgress(t *testing.T) {
	w := &unitWriter{header: make(http.Header)}
	body := io.NopCloser(strings.NewReader(fmt.Sprintf(`{"ok":true}%s`, strings.Repeat(" ", 3000))))
	r := httptest.NewRequest(http.MethodPost, "/", body)
	var v any
	if err := requestbody.DecodeWithPolicy(w, r, 10000, &v, false, requestbody.Policy{}); err != nil {
		t.Fatal(err)
	}
	if len(w.deadlines) < 3 || !w.deadlines[len(w.deadlines)-1].IsZero() {
		t.Fatalf("deadlines = %v", w.deadlines)
	}
}

type unitWriter struct {
	header    http.Header
	deadlines []time.Time
}

func (w *unitWriter) Header() http.Header         { return w.header }
func (w *unitWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *unitWriter) WriteHeader(int)             {}
func (w *unitWriter) SetReadDeadline(t time.Time) error {
	w.deadlines = append(w.deadlines, t)
	return nil
}
