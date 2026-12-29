package outbox_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/outbox"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestDispatcher(t *testing.T) {
	ctx := context.Background()
	if _, err := outbox.NewDispatcher(nil, outbox.Config{}); err == nil {
		t.Fatal("nil queue accepted")
	}
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.NewCoreService(st, st, st, st, st)
	now := time.Now()
	d, err := outbox.NewDispatcher(st, outbox.Config{MaxAttempts: 3, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.DispatchOne(ctx); ok {
		t.Fatal("dispatched without handlers")
	}
	if d.Backoff(1) != time.Second || d.Backoff(3) != 4*time.Second || d.Backoff(40) != 5*time.Minute {
		t.Fatal("backoff")
	}
	calls := 0
	d.Handle("ok", func(_ context.Context, j domain.Job) error {
		calls++
		if j.IdempotencyKey != "k" {
			t.Errorf("missing key")
		}
		return nil
	})
	d.Handle("bad", func(context.Context, domain.Job) error { return errors.New("down") })
	d.Handle("panic", func(context.Context, domain.Job) error { panic("x") })

	_ = svc.WithinTx(ctx, func(tx context.Context) error {
		_ = svc.PublishEvent(tx, "d", "ok", "rolled", nil)
		return errors.New("rollback")
	})
	for _, topic := range []string{"ok", "bad", "panic", "unhandled"} {
		if err := svc.PublishEvent(ctx, "d", topic, map[string]string{"ok": "k"}[topic], map[string]int{"a": 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.PublishEvent(ctx, "d", "ok", "", func() {}); err == nil {
		t.Fatal("unmarshalable payload accepted")
	}
	n, err := d.Drain(ctx)
	if err != nil || n != 3 || calls != 1 {
		t.Fatalf("drain n=%d calls=%d err=%v", n, calls, err)
	}
	for i := 0; i < 2; i++ {
		now = now.Add(time.Hour)
		if n, err := d.Drain(ctx); err != nil || n != 2 {
			t.Fatalf("retry drain n=%d err=%v", n, err)
		}
	}
	dl, _ := st.DeadLetters(ctx)
	if len(dl) != 2 || st.Len() != 3 {
		t.Fatalf("dead=%d len=%d", len(dl), st.Len())
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.Drain(cctx); err == nil {
		t.Fatal("expected cancellation")
	}
	if err := service.NewCoreService(st, st, st, st, nil).PublishEvent(ctx, "d", "ok", "", nil); err == nil {
		t.Fatal("missing queue accepted")
	}
}
