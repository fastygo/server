// Package gatetest contains write-gate tests shared by the SQLite and PostgreSQL drivers.
package gatetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

// Open opens an isolated store with the given options.
type Open func(t *testing.T, opts ...sqlstore.Option) *sqlstore.Store

type ctxKey struct{}

type recorder struct {
	mu                sync.Mutex
	st                *sqlstore.Store
	entries, released int
	active            int
	closed            bool
	problems          []string
	lastCtx           context.Context
}

func (g *recorder) Enter(ctx context.Context) (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lastCtx = ctx
	if g.closed {
		g.entries++
		return nil, fmt.Errorf("test gate closed: %w", sqlstore.ErrWriteGateTimeout)
	}
	g.entries++
	if g.active > 0 {
		g.problems = append(g.problems, "nested gate entry")
	}
	if g.st != nil && g.st.DB().Stats().InUse != 0 {
		g.problems = append(g.problems, fmt.Sprintf("gate entered while %d database connections were in use", g.st.DB().Stats().InUse))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.active++
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.st != nil && g.st.DB().Stats().InUse != 0 {
			g.problems = append(g.problems, fmt.Sprintf("gate released while %d database connections were in use", g.st.DB().Stats().InUse))
		}
		g.active--
		g.released++
	}, nil
}

func (g *recorder) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.entries
}

func (g *recorder) setClosed(v bool) {
	g.mu.Lock()
	g.closed = v
	g.mu.Unlock()
}

func (g *recorder) check(t *testing.T) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.problems) > 0 {
		t.Fatalf("gate problems: %v", g.problems)
	}
	if g.active != 0 {
		t.Fatalf("gate still held by %d writes", g.active)
	}
}

type fixture struct {
	t   *testing.T
	st  *sqlstore.Store
	g   *recorder
	ctx context.Context
}

func newFixture(t *testing.T, open Open) *fixture {
	t.Helper()
	g := &recorder{}
	st := open(t, sqlstore.WithWriteGate(g))
	if got := g.count(); got != 1 {
		t.Fatalf("opening store entered gate %d times, want 1", got)
	}
	g.mu.Lock()
	g.st = st
	g.mu.Unlock()
	f := &fixture{t: t, st: st, g: g, ctx: context.WithValue(context.Background(), ctxKey{}, "caller")}
	must(t, st.SaveDataset(f.ctx, domain.Dataset{ID: "ds", Name: "ds", EntityFingerprint: "3:abcdef0123456789"}))
	must(t, st.SaveDataset(f.ctx, domain.Dataset{ID: "delta", Name: "delta", EntityFingerprint: "3:abcdef0123456789"}))
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rec(id string) domain.Record {
	return domain.Record{ID: id, DatasetID: "ds", Collection: "items", Data: map[string]any{"title": id}}
}

func expectOne(t *testing.T, f *fixture, name string, before int, releasedBefore int) {
	t.Helper()
	f.g.check(t)
	f.g.mu.Lock()
	defer f.g.mu.Unlock()
	if f.g.entries != before+1 || f.g.released != releasedBefore+1 {
		t.Fatalf("%s: entries %d, releases %d; want exactly one of each", name, f.g.entries-before, f.g.released-releasedBefore)
	}
	if f.g.lastCtx == nil || f.g.lastCtx.Value(ctxKey{}) != "caller" {
		t.Fatalf("%s: caller context was not passed to the gate", name)
	}
}

type operation struct {
	name    string
	method  string
	prepare func()
	run     func(context.Context) error
}

// RunCoverage drives every exported write and read method.
func RunCoverage(t *testing.T, open Open) {
	f := newFixture(t, open)
	st, ctx := f.st, f.ctx

	_, err := st.CreateRecord(ctx, rec("base"))
	must(t, err)
	blob, err := st.PutBlob(ctx, []byte("delete me"))
	must(t, err)

	full, err := st.ExportSnapshot(ctx, "ds", 0)
	must(t, err)
	full.DatasetID = "delta"
	full.Collections = map[string][]domain.Record{"items": {{ID: "full", DatasetID: "delta", Collection: "items", Version: 1, Data: map[string]any{"title": "full"}}}}
	delta := full
	delta.Collections = map[string][]domain.Record{"items": {{ID: "delta", DatasetID: "delta", Collection: "items", Version: 1, Data: map[string]any{"title": "delta"}}}}
	delta.Revision = full.Revision + 1

	idx := domain.IndexSpec{Name: "by-title", Collection: "items", Fields: []string{"title"}}
	job := func(id string) domain.Job {
		return domain.Job{ID: id, DatasetID: "ds", Topic: "topic", Payload: []byte("{}")}
	}
	claim := func(id string) domain.Job {
		must(t, st.Enqueue(ctx, job(id)))
		j, ok, err := st.Claim(ctx, ports.ClaimOptions{Now: time.Now(), Lease: time.Hour})
		must(t, err)
		if !ok {
			t.Fatal("expected a job")
		}
		return j
	}

	var ackJob, retryJob domain.Job
	ops := []operation{
		{name: "SaveDataset", method: "SaveDataset", run: func(c context.Context) error {
			return st.SaveDataset(c, domain.Dataset{ID: "other", Name: "other"})
		}},
		{name: "CreateRecord", method: "CreateRecord", run: func(c context.Context) error {
			_, err := st.CreateRecord(c, rec("created"))
			return err
		}},
		{name: "UpdateRecord", method: "UpdateRecord", run: func(c context.Context) error {
			r := rec("created")
			r.Version = 2
			r.Data = map[string]any{"title": "updated"}
			_, err := st.UpdateRecord(c, r, 1)
			return err
		}},
		{name: "DeleteRecord", method: "DeleteRecord", run: func(c context.Context) error {
			_, err := st.DeleteRecord(c, "ds", "items", "created")
			return err
		}},
		{name: "EnsureIndex", method: "EnsureIndex", run: func(c context.Context) error { return st.EnsureIndex(c, "ds", idx) }},
		{name: "DropIndex", method: "DropIndex", run: func(c context.Context) error { return st.DropIndex(c, "ds", "items", "by-title") }},
		{name: "RecordIdempotency", method: "RecordIdempotency", run: func(c context.Context) error {
			_, _, err := st.RecordIdempotency(c, "ds", "key", "base")
			return err
		}},
		{name: "ImportIdempotency", method: "ImportIdempotency", run: func(c context.Context) error {
			return st.ImportIdempotency(c, "ds", map[string]string{"imported": "base"})
		}},
		{name: "ApplySnapshot/full", method: "ApplySnapshot", run: func(c context.Context) error { return st.ApplySnapshot(c, full) }},
		{name: "ApplySnapshot/delta", method: "ApplySnapshot", run: func(c context.Context) error { return st.ApplySnapshot(c, delta) }},
		{name: "RecordSyncConflicts", method: "RecordSyncConflicts", run: func(c context.Context) error {
			return st.RecordSyncConflicts(c, []domain.SyncConflict{{DatasetID: "ds", Collection: "items", ID: "base", Version: 1, Local: rec("base"), Remote: rec("base")}})
		}},
		{name: "ResolveSyncConflict", method: "ResolveSyncConflict", run: func(c context.Context) error {
			return st.ResolveSyncConflict(c, "ds", "items", "base")
		}},
		{name: "PutBlob", method: "PutBlob", run: func(c context.Context) error {
			_, err := st.PutBlob(c, []byte("plain blob"))
			return err
		}},
		{name: "PutBlobStream", method: "PutBlobStream", run: func(c context.Context) error {
			return stream(st, c)
		}},
		{name: "DeleteBlob", method: "DeleteBlob", run: func(c context.Context) error { return st.DeleteBlob(c, blob) }},
		{name: "Enqueue", method: "Enqueue", run: func(c context.Context) error { return st.Enqueue(c, job("dequeue")) }},
		{name: "Dequeue", method: "Dequeue", run: func(c context.Context) error {
			_, _, err := st.Dequeue(c)
			return err
		}},
		{name: "Claim", method: "Claim", prepare: func() {
			must(t, st.Enqueue(ctx, job("claim")))
		}, run: func(c context.Context) error {
			j, ok, err := st.Claim(c, ports.ClaimOptions{Now: time.Now(), Lease: time.Hour})
			if err == nil && !ok {
				return errors.New("no job claimed")
			}
			ackJob = j
			return err
		}},
		{name: "Retry", method: "Retry", prepare: func() {
			retryJob = claim("retry")
		}, run: func(c context.Context) error {
			_, err := st.Retry(c, retryJob, ports.RetryOptions{Now: time.Now(), MaxAttempts: 1, Error: "failed"})
			return err
		}},
		{name: "Requeue", method: "Requeue", run: func(c context.Context) error { return st.Requeue(c, "ds", "retry") }},
		{name: "Ack", method: "Ack", prepare: func() {
			// Clear remaining jobs so the acknowledged job is the claimed one.
			for st.Len() > 0 {
				if _, ok, err := st.Dequeue(ctx); err != nil {
					t.Fatal(err)
				} else if !ok {
					break
				}
			}
			ackJob = claim("ack")
		}, run: func(c context.Context) error { return st.Ack(c, ackJob) }},
		{name: "Migrate", method: "Migrate", run: func(c context.Context) error { return st.Migrate(c) }},
		{name: "WithinTx", method: "WithinTx", run: func(c context.Context) error {
			return st.WithinTx(c, func(tx context.Context) error {
				_, err := st.CreateRecord(tx, rec("transaction"))
				return err
			})
		}},
		{name: "DeleteDataset", method: "DeleteDataset", run: func(c context.Context) error { return st.DeleteDataset(c, "other") }},
	}

	reads := readOperations(t, st, blob)
	checkReads := func(phase string) {
		t.Helper()
		before := f.g.count()
		for name, run := range reads {
			if err := run(ctx); err != nil {
				t.Fatalf("%s read %s: %v", phase, name, err)
			}
		}
		if got := f.g.count(); got != before {
			t.Fatalf("%s reads entered the gate %d times", phase, got-before)
		}
	}
	must(t, st.EnsureIndex(ctx, "ds", idx))
	checkReads("open")
	f.g.setClosed(true)
	checkReads("closed")
	f.g.setClosed(false)

	covered := map[string]bool{}
	// DropIndex needs the index that EnsureIndex creates.
	for _, op := range ops {
		covered[op.method] = true
		if op.prepare != nil {
			op.prepare()
		}
		f.g.setClosed(true)
		before := f.g.count()
		err := op.run(ctx)
		if !errors.Is(err, sqlstore.ErrWriteGateTimeout) || !errors.Is(err, domain.ErrWritePaused) {
			t.Fatalf("%s with closed gate: got %v, want write gate error", op.name, err)
		}
		var typed *sqlstore.WriteGateError
		if !errors.As(err, &typed) {
			t.Fatalf("%s: got %T, want *sqlstore.WriteGateError", op.name, err)
		}
		if got := f.g.count(); got != before+1 {
			t.Fatalf("%s with closed gate: %d gate attempts, want 1", op.name, got-before)
		}
		f.g.check(t)
		f.g.setClosed(false)

		before, released := f.g.count(), f.g.released
		if err := op.run(ctx); err != nil {
			t.Fatalf("%s with open gate: %v", op.name, err)
		}
		expectOne(t, f, op.name, before, released)
	}

	// A tenant-scoped export may try to remember its tenant field. The export is
	// read-only, so with a gate configured it must not write or enter the gate.
	tenant := domain.WithTenantScope(ctx, domain.TenantScope{ID: "tenant", Field: "tenant_id"})
	for _, closed := range []bool{true, false} {
		f.g.setClosed(closed)
		before := f.g.count()
		_, err := st.ExportSnapshot(tenant, "ds", 0)
		must(t, err)
		if got := f.g.count(); got != before {
			t.Fatalf("tenant export entered the gate %d times", got-before)
		}
		var n int
		must(t, st.DB().QueryRow("SELECT COUNT(*) FROM fastygo_tenant_fields").Scan(&n))
		if n != 0 {
			t.Fatalf("tenant export wrote %d tenant fields", n)
		}
	}
	f.g.setClosed(false)

	lifecycle := map[string]bool{"Close": true, "DB": true, "Dialect": true, "SetMaxBlobBytes": true}
	typ := reflect.TypeOf(st)
	var missing []string
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		_, isRead := reads[name]
		if !covered[name] && !isRead && !lifecycle[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("exported Store methods without write-gate coverage: %s", strings.Join(missing, ", "))
	}
}

func stream(st *sqlstore.Store, ctx context.Context) error {
	_, _, err := st.PutBlobStream(ctx, bytes.NewReader(bytes.Repeat([]byte("x"), sqlstore.BlobChunkBytes+17)))
	return err
}

func readOperations(t *testing.T, st *sqlstore.Store, blob string) map[string]func(context.Context) error {
	t.Helper()
	e := func(_ any, err error) error { return err }
	return map[string]func(context.Context) error{
		"ListDatasets":   func(c context.Context) error { return e(st.ListDatasets(c)) },
		"GetDataset":     func(c context.Context) error { return e(st.GetDataset(c, "ds")) },
		"ListRecords":    func(c context.Context) error { return e(st.ListRecords(c, "ds", "items")) },
		"GetRecord":      func(c context.Context) error { return e(st.GetRecord(c, "ds", "items", "base")) },
		"ExportSnapshot": func(c context.Context) error { return e(st.ExportSnapshot(c, "ds", 0)) },
		"GetBlob":        func(c context.Context) error { return e(st.GetBlob(c, blob)) },
		"OpenBlob": func(c context.Context) error {
			r, err := st.OpenBlob(c, blob)
			if err != nil {
				return err
			}
			defer r.Close()
			_, err = io.Copy(io.Discard, r)
			return err
		},
		"ListBlobs":         func(c context.Context) error { return e(st.ListBlobs(c)) },
		"ExportIdempotency": func(c context.Context) error { return e(st.ExportIdempotency(c, "ds")) },
		"ListJobs":          func(c context.Context) error { return e(st.ListJobs(c)) },
		"ListRecordsQuery":  func(c context.Context) error { return e(st.ListRecordsQuery(c, "ds", "items", domain.ListQuery{})) },
		"ListSyncConflicts": func(c context.Context) error { return e(st.ListSyncConflicts(c, "ds")) },
		"GetIndex":          func(c context.Context) error { return e(st.GetIndex(c, "ds", "items", "by-title")) },
		"LookupIndex":       func(c context.Context) error { return e(st.LookupIndex(c, "ds", "items", "by-title", "base")) },
		"QueryRecords":      func(c context.Context) error { return e(st.QueryRecords(c, "ds", "items", domain.Query{})) },
		"DeadLetters":       func(c context.Context) error { return e(st.DeadLetters(c)) },
		"ListIndexes":       func(c context.Context) error { return e(st.ListIndexes(c, "ds")) },
		"Aggregate": func(c context.Context) error {
			return e(st.Aggregate(c, "ds", "items", domain.AggregateSpec{Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}}}))
		},
		"Len": func(c context.Context) error { st.Len(); return nil },
	}
}
