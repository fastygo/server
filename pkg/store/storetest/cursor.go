package storetest

import (
	"context"
	"testing"

	"github.com/fastygo/server/pkg/domain"
)

func runCursorSuite(t *testing.T, newStore Factory) {
	ctx := context.Background()
	t.Run("SyncImportsAdvanceLocalCursor", func(t *testing.T) {
		st := syncStore(t, newStore)
		for _, id := range []string{"a", "b"} {
			if _, err := st.CreateRecord(ctx, syncRec(id, id)); err != nil {
				t.Fatal(err)
			}
		}
		cursor := mustExport(t, st, 0).Revision
		foreign := syncRec("f", "foreign")
		foreign.Revision = 1
		snap := mustExport(t, st, 0)
		snap.Revision = 1
		snap.Collections = map[string][]domain.Record{"notes": {foreign}}
		if err := st.ApplySnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
		delta := mustExport(t, st, cursor)
		if rows := delta.Collections["notes"]; len(rows) != 1 || rows[0].ID != "f" || rows[0].Revision != cursor+1 || delta.Revision != cursor+1 {
			t.Fatalf("import not relayed: %+v", delta)
		}
		if err := st.ApplySnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
		if again := mustExport(t, st, delta.Revision); len(again.Collections) != 0 || again.Revision != delta.Revision {
			t.Fatalf("replay produced a change: %+v", again)
		}

		got, _ := st.GetRecord(ctx, "sync", "notes", "f")
		snap.Collections = map[string][]domain.Record{}
		snap.Tombstones = []domain.Tombstone{{Collection: "notes", ID: "f", Revision: 1, Version: got.Version, Ancestry: domain.DeletedAncestry(got)}}
		if err := st.ApplySnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
		gone := mustExport(t, st, delta.Revision)
		if len(gone.Tombstones) != 1 || gone.Tombstones[0].Revision != delta.Revision+1 || gone.Tombstones[0].Ancestry == nil {
			t.Fatalf("tombstone not relayed: %+v", gone)
		}
		if err := st.ApplySnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
		if again := mustExport(t, st, gone.Revision); len(again.Tombstones) != 0 || again.Revision != gone.Revision {
			t.Fatalf("tombstone replay produced a change: %+v", again)
		}
	})
}
