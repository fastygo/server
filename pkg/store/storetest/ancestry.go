package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
)

// peer returns an independent replica holding the current state of st.
func peer(t *testing.T, st ports.Store) ports.Store {
	t.Helper()
	ctx := context.Background()
	p := memory.NewStore()
	if err := p.SaveDataset(ctx, domain.Dataset{ID: "sync", Name: "Sync", EntityFingerprint: "3:5555666677778888"}); err != nil {
		t.Fatal(err)
	}
	if err := p.ApplySnapshot(ctx, mustExport(t, st, 0)); err != nil {
		t.Fatal(err)
	}
	return p
}

func editField(t *testing.T, st ports.Store, id, field, value string) domain.Record {
	t.Helper()
	ctx := context.Background()
	r, err := st.GetRecord(ctx, "sync", "notes", id)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{}
	for k, v := range r.Data {
		data[k] = v
	}
	data[field] = value
	r.Data = data
	out, err := st.UpdateRecord(ctx, r, r.Version)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func runAncestrySuite(t *testing.T, newStore Factory) {
	ctx := context.Background()
	base := func(t *testing.T) ports.Store {
		st := syncStore(t, newStore)
		if _, err := st.CreateRecord(ctx, domain.Record{ID: "n1", DatasetID: "sync", Collection: "notes", Data: map[string]any{"title": "t1", "body": "b1"}}); err != nil {
			t.Fatal(err)
		}
		return st
	}

	t.Run("SyncMergesDivergentFields", func(t *testing.T) {
		st := base(t)
		other := peer(t, st)
		editField(t, st, "n1", "title", "local")
		editField(t, other, "n1", "body", "b2")
		editField(t, other, "n1", "body", "b3")
		if err := st.ApplySnapshot(ctx, mustExport(t, other, 0)); err != nil {
			t.Fatalf("merge: %v", err)
		}
		got, _ := st.GetRecord(ctx, "sync", "notes", "n1")
		if got.Data["title"] != "local" || got.Data["body"] != "b3" || got.Version != 4 {
			t.Fatalf("unexpected merge: %+v", got)
		}
		// The merged record descends from the other branch.
		if err := other.ApplySnapshot(ctx, mustExport(t, st, 0)); err != nil {
			t.Fatalf("propagate merge: %v", err)
		}
		back, _ := other.GetRecord(ctx, "sync", "notes", "n1")
		if back.Version != got.Version || back.ContentHash() != got.ContentHash() {
			t.Fatalf("replicas diverged: %+v vs %+v", back, got)
		}
		// A linear edit on top of the merge still applies.
		editField(t, other, "n1", "title", "next")
		if err := st.ApplySnapshot(ctx, mustExport(t, other, 0)); err != nil {
			t.Fatalf("linear edit: %v", err)
		}
		if got, _ := st.GetRecord(ctx, "sync", "notes", "n1"); got.Data["title"] != "next" || got.Version != 5 {
			t.Fatalf("linear edit not applied: %+v", got)
		}
	})

	t.Run("SyncConflictsOnDivergentSameField", func(t *testing.T) {
		st := base(t)
		other := peer(t, st)
		editField(t, st, "n1", "title", "local")
		editField(t, other, "n1", "title", "r2")
		editField(t, other, "n1", "title", "r3")
		err := st.ApplySnapshot(ctx, mustExport(t, other, 0))
		var ce *domain.SyncConflictError
		if !errors.As(err, &ce) {
			t.Fatalf("expected conflict, got %v", err)
		}
		cs := st.(ports.ConflictStore)
		list, _ := cs.ListSyncConflicts(ctx, "sync")
		if len(list) != 1 || list[0].Local.Data["title"] != "local" || list[0].Remote.Data["title"] != "r3" {
			t.Fatalf("conflict not kept: %+v", list)
		}
		// The lower branch is a conflict on the other side too.
		if err := other.ApplySnapshot(ctx, mustExport(t, st, 0)); !errors.As(err, &ce) {
			t.Fatalf("expected conflict for lower branch, got %v", err)
		}
		// Resolving makes the local record the successor of both branches.
		editField(t, st, "n1", "title", "resolved")
		if err := cs.ResolveSyncConflict(ctx, "sync", "notes", "n1"); err != nil {
			t.Fatal(err)
		}
		if err := other.ApplySnapshot(ctx, mustExport(t, st, 0)); err != nil {
			t.Fatalf("resolution did not propagate: %v", err)
		}
		if got, _ := other.GetRecord(ctx, "sync", "notes", "n1"); got.Data["title"] != "resolved" {
			t.Fatalf("resolution lost: %+v", got)
		}
	})

	t.Run("SyncRecreateDescendsFromDeleted", func(t *testing.T) {
		st := base(t)
		other := peer(t, st)
		editField(t, other, "n1", "title", "before")
		if _, err := other.DeleteRecord(ctx, "sync", "notes", "n1"); err != nil {
			t.Fatal(err)
		}
		if _, err := other.CreateRecord(ctx, syncRec("n1", "again")); err != nil {
			t.Fatal(err)
		}
		if err := st.ApplySnapshot(ctx, mustExport(t, other, 0)); err != nil {
			t.Fatalf("recreate: %v", err)
		}
		if got, _ := st.GetRecord(ctx, "sync", "notes", "n1"); got.Data["v"] != "again" {
			t.Fatalf("recreate not applied: %+v", got)
		}
		// A delete that did not see a local edit is a conflict.
		third := peer(t, st)
		editField(t, st, "n1", "v", "kept")
		editField(t, third, "n1", "v", "x")
		if _, err := third.DeleteRecord(ctx, "sync", "notes", "n1"); err != nil {
			t.Fatal(err)
		}
		var ce *domain.SyncConflictError
		if err := st.ApplySnapshot(ctx, mustExport(t, third, 0)); !errors.As(err, &ce) || !ce.Conflicts[0].RemoteDeleted {
			t.Fatalf("expected delete conflict, got %v", err)
		}
		if got, err := st.GetRecord(ctx, "sync", "notes", "n1"); err != nil || got.Data["v"] != "kept" {
			t.Fatalf("local edit lost: %+v %v", got, err)
		}
	})

	t.Run("SyncMirrorModeKeepsVersionOrder", func(t *testing.T) {
		st := base(t)
		remote := syncRec("n1", "mirror")
		remote.Version, remote.Revision = 2, 5
		snap := mustExport(t, st, 0)
		snap.Collections = map[string][]domain.Record{"notes": {remote}}
		var ce *domain.SyncConflictError
		if err := st.ApplySnapshot(ctx, snap); !errors.As(err, &ce) {
			t.Fatalf("unknown ancestry should conflict, got %v", err)
		}
		if err := st.ApplySnapshot(domain.WithSyncMode(ctx, domain.SyncMirror), snap); err != nil {
			t.Fatalf("mirror: %v", err)
		}
		if got, _ := st.GetRecord(ctx, "sync", "notes", "n1"); got.Data["v"] != "mirror" {
			t.Fatalf("mirror not applied: %+v", got)
		}
	})
}
