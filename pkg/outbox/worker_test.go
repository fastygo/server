package outbox_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/outbox"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestWorkerDeliversWebhookWithRetry(t *testing.T) {
	var hits atomic.Int32
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") != "d:k" || r.Header.Get("X-Fastygo-Signature") == "" {
			t.Errorf("missing headers")
		}
		if hits.Add(1) == 1 {
			w.WriteHeader(500)
			return
		}
		done <- struct{}{}
	}))
	defer srv.Close()
	st := memory.NewStore()
	d, _ := outbox.NewDispatcher(st, outbox.Config{BaseBackoff: time.Millisecond})
	d.Handle("t", outbox.Webhook(nil, srv.URL, []byte("s")))
	_ = st.Enqueue(context.Background(), domain.Job{ID: "1", DatasetID: "d", Topic: "t", IdempotencyKey: "k"})
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		outbox.Worker{Dispatcher: d, Concurrency: 2, Poll: time.Millisecond}.Run(ctx)
		close(stopped)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("not delivered")
	}
	cancel()
	<-stopped
	if st.Len() != 0 || hits.Load() != 2 {
		t.Fatalf("len=%d hits=%d", st.Len(), hits.Load())
	}
	if err := outbox.Webhook(nil, "http://127.0.0.1:1", nil)(context.Background(), domain.Job{ID: "x"}); err == nil {
		t.Fatal("expected error")
	}
}
