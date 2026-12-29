package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// syncStore returns a store with one dataset. Live drivers share a database,
// so remote replicas are simulated with hand-built snapshots.
func syncStore(t *testing.T, newStore Factory) ports.Store {
	t.Helper()
	st := newStore(t)
	t.Cleanup(func() { st.Close() })
	if err := st.SaveDataset(context.Background(), domain.Dataset{ID: "sync", Name: "Sync", EntityFingerprint: "3:5555666677778888"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func syncRec(id, v string) domain.Record {
	return domain.Record{ID: id, DatasetID: "sync", Collection: "notes", Version: 1, Data: map[string]any{"v": v}}
}

func mustExport(t *testing.T, st ports.Store, since int64) domain.Snapshot {
	t.Helper()
	snap, err := st.ExportSnapshot(context.Background(), "sync", since)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func runSyncSuite(t *testing.T, newStore Factory) {
	t.Run("UpdateRequiresExpectedVersion", func(t *testing.T) {
		ctx := context.Background()
		st := syncStore(t, newStore)
		if _, err := st.CreateRecord(ctx, syncRec("n1", "one")); err != nil {
			t.Fatal(err)
		}
		for _, v := range []int64{0, -1} {
			if _, err := st.UpdateRecord(ctx, syncRec("n1", "two"), v); !errors.Is(err, domain.ErrVersionConflict) {
				t.Fatalf("expected version %d: got %v", v, err)
			}
		}
		if got, _ := st.GetRecord(ctx, "sync", "notes", "n1"); got.Version != 1 || got.Data["v"] != "one" {
			t.Fatalf("record changed: %+v", got)
		}
	})

	t.Run("SyncDeleteAndRecreatePropagates", func(t *testing.T) {
		ctx := context.Background()
		st := syncStore(t, newStore)
		r, err := st.CreateRecord(ctx, syncRec("n1", "first"))
		if err != nil {
			t.Fatal(err)
		}
		r, err = st.UpdateRecord(ctx, syncRec("n1", "second"), r.Version)
		if err != nil {
			t.Fatal(err)
		}
		tb, err := st.DeleteRecord(ctx, "sync", "notes", "n1")
		if err != nil {
			t.Fatal(err)
		}
		if tb.Version != r.Version {
			t.Fatalf("tombstone version %d, want %d", tb.Version, r.Version)
		}
		deleted := mustExport(t, st, 0)
		if len(deleted.Tombstones) != 1 || deleted.Tombstones[0].Version != r.Version {
			t.Fatalf("exported tombstone lost its version: %+v", deleted.Tombstones)
		}
		again, err := st.CreateRecord(ctx, syncRec("n1", "again"))
		if err != nil {
			t.Fatal(err)
		}
		if again.Version != r.Version+1 {
			t.Fatalf("recreated version %d, want %d", again.Version, r.Version+1)
		}

		// A replica still holding the old record accepts the recreation.
		old, err := st.CreateRecord(ctx, syncRec("n2", "old"))
		if err != nil {
			t.Fatal(err)
		}
		old, err = st.UpdateRecord(ctx, syncRec("n2", "old2"), old.Version)
		if err != nil {
			t.Fatal(err)
		}
		remote := syncRec("n2", "reborn")
		remote.Version, remote.Revision = old.Version+1, old.Revision+2
		remote.Ancestry = domain.RecreatedAncestry(domain.Tombstone{Ancestry: domain.DeletedAncestry(old)}, remote.Version)
		delta := mustExport(t, st, 0)
		delta.Tombstones = nil
		delta.Collections = map[string][]domain.Record{"notes": {remote}}
		if err := st.ApplySnapshot(ctx, delta); err != nil {
			t.Fatalf("recreated record rejected: %v", err)
		}
		if got, _ := st.GetRecord(ctx, "sync", "notes", "n2"); got.Data["v"] != "reborn" {
			t.Fatalf("recreation not applied: %+v", got)
		}

		// A replica holding the tombstone accepts a later incarnation even with a lower revision.
		gone, err := st.DeleteRecord(ctx, "sync", "notes", "n2")
		if err != nil {
			t.Fatal(err)
		}
		stale := remote
		stale.Revision = gone.Revision + 10
		delta.Collections = map[string][]domain.Record{"notes": {stale}}
		if err := st.ApplySnapshot(ctx, delta); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("deleted incarnation resurrected: %v", err)
		}
		next := syncRec("n2", "third")
		next.Version, next.Revision = gone.Version+1, 1
		delta.Collections = map[string][]domain.Record{"notes": {next}}
		if err := st.ApplySnapshot(ctx, delta); err != nil {
			t.Fatalf("later incarnation rejected: %v", err)
		}
		if snap := mustExport(t, st, 0); len(snap.Tombstones) != 0 {
			t.Fatalf("superseded tombstone kept: %+v", snap.Tombstones)
		}
		// The old tombstone cannot remove the later incarnation.
		gone.Revision = 100
		delta.Collections = map[string][]domain.Record{}
		delta.Tombstones = []domain.Tombstone{gone}
		if err := st.ApplySnapshot(ctx, delta); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetRecord(ctx, "sync", "notes", "n2"); err != nil {
			t.Fatalf("old tombstone removed later incarnation: %v", err)
		}
		// A tombstone of the current incarnation removes it.
		cur := gone
		cur.Version, cur.Revision = next.Version, 1
		delta.Tombstones = []domain.Tombstone{cur}
		if err := st.ApplySnapshot(ctx, delta); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetRecord(ctx, "sync", "notes", "n2"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("current tombstone ignored: %v", err)
		}
		// An older tombstone does not replace a newer one.
		delta.Tombstones = []domain.Tombstone{gone}
		if err := st.ApplySnapshot(ctx, delta); err != nil {
			t.Fatal(err)
		}
		if snap := mustExport(t, st, 0); len(snap.Tombstones) != 1 || snap.Tombstones[0].Version != cur.Version {
			t.Fatalf("newer tombstone replaced: %+v", snap.Tombstones)
		}
	})

	t.Run("SyncReplayIsNoopAndDivergenceConflicts", func(t *testing.T) {
		ctx := context.Background()
		st := syncStore(t, newStore)
		r, err := st.CreateRecord(ctx, domain.Record{ID: "n1", DatasetID: "sync", Collection: "notes", Data: map[string]any{"v": "one", "n": 3}})
		if err != nil {
			t.Fatal(err)
		}
		base := mustExport(t, st, 0)
		// A replay that went through JSON and carries other metadata is a no-op.
		replay := base.Collections["notes"][0]
		replay.Data = map[string]any{"v": "one", "n": float64(3)}
		replay.Revision = r.Revision + 5
		echo := base
		echo.Collections = map[string][]domain.Record{"notes": {replay}}
		for _, snap := range []domain.Snapshot{base, echo} {
			if err := st.ApplySnapshot(ctx, snap); err != nil {
				t.Fatalf("replay: %v", err)
			}
		}
		if got, _ := st.GetRecord(ctx, "sync", "notes", "n1"); got.Revision != r.Revision {
			t.Fatalf("replay rewrote the record: %+v", got)
		}

		local, err := st.UpdateRecord(ctx, syncRec("n1", "from-a"), r.Version)
		if err != nil {
			t.Fatal(err)
		}
		remote := local
		remote.Data = map[string]any{"v": "from-b"}
		other := syncRec("n0", "other")
		other.Version, other.Revision = 1, local.Revision
		snap := base
		snap.Revision = local.Revision
		snap.Collections = map[string][]domain.Record{"notes": {other, remote}}

		err = st.ApplySnapshot(ctx, snap)
		if !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("expected conflict, got %v", err)
		}
		var ce *domain.SyncConflictError
		if !errors.As(err, &ce) || len(ce.Conflicts) != 1 {
			t.Fatalf("expected SyncConflictError, got %#v", err)
		}
		got, err := st.GetRecord(ctx, "sync", "notes", "n1")
		if err != nil || got.Data["v"] != "from-a" || got.Revision != local.Revision {
			t.Fatalf("local record changed: %+v %v", got, err)
		}
		if _, err := st.GetRecord(ctx, "sync", "notes", "n0"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("conflicting import was partially applied: %v", err)
		}

		cs, ok := st.(ports.ConflictStore)
		if !ok {
			t.Fatal("store does not implement ports.ConflictStore")
		}
		list, err := cs.ListSyncConflicts(ctx, "sync")
		if err != nil || len(list) != 1 {
			t.Fatalf("conflicts: %+v %v", list, err)
		}
		c := list[0]
		if c.Collection != "notes" || c.ID != "n1" || c.Version != 2 || c.Local.Data["v"] != "from-a" || c.Remote.Data["v"] != "from-b" || c.DetectedAt.IsZero() {
			t.Fatalf("unexpected conflict: %+v", c)
		}
		// Recording again replaces the entry instead of duplicating it.
		if err := cs.RecordSyncConflicts(ctx, ce.Conflicts); err != nil {
			t.Fatal(err)
		}
		if list, _ := cs.ListSyncConflicts(ctx, "sync"); len(list) != 1 {
			t.Fatalf("duplicated conflict: %+v", list)
		}
		if err := cs.ResolveSyncConflict(ctx, "sync", "notes", "n1"); err != nil {
			t.Fatal(err)
		}
		if err := cs.ResolveSyncConflict(ctx, "sync", "notes", "n1"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
		if list, _ := cs.ListSyncConflicts(ctx, "sync"); len(list) != 0 {
			t.Fatalf("conflict not resolved: %+v", list)
		}
		if err := cs.RecordSyncConflicts(ctx, ce.Conflicts); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteDataset(ctx, "sync"); err != nil {
			t.Fatal(err)
		}
		if list, _ := cs.ListSyncConflicts(ctx, "sync"); len(list) != 0 {
			t.Fatalf("conflicts survived dataset deletion: %+v", list)
		}
	})
}
