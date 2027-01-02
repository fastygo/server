package requestbody_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
