package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func runIndexSuite(t *testing.T, newStore Factory) {
	t.Run("Indexes", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		is, ok := st.(ports.IndexStore)
		if !ok {
			t.Fatal("store does not implement IndexStore")
		}
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "idx", Name: "idx", EntityFingerprint: "3:abcdef1234567890"}))
		rec := func(id, email, state string) domain.Record {
			return domain.Record{ID: id, DatasetID: "idx", Collection: "people", Data: map[string]any{"email": email, "state": state}}
		}
		a, err := st.CreateRecord(ctx, rec("a", "A@x.io", "on"))
		must(t, err)
		spec := domain.IndexSpec{Name: "email", Collection: "people", Fields: []string{"email"},
			Normalize: map[string]string{"email": domain.NormalizeLower}, Unique: true, Where: map[string]string{"state": "on"}}
		if err := is.EnsureIndex(ctx, "idx", domain.IndexSpec{}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid spec: %v", err)
		}
		if err := is.EnsureIndex(ctx, "none", spec); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("missing dataset: %v", err)
		}
		must(t, is.EnsureIndex(ctx, "idx", spec))
		must(t, is.EnsureIndex(ctx, "idx", spec))
		got, err := is.GetIndex(ctx, "idx", "people", "email")
		if err != nil || !got.Equal(spec) {
			t.Fatalf("GetIndex: %+v %v", got, err)
		}
		if _, err := is.GetIndex(ctx, "idx", "people", "nope"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("missing index: %v", err)
		}
		key, _ := spec.LookupKey(" a@X.io ")
		lookup := func() []domain.Record {
			rows, err := is.LookupIndex(ctx, "idx", "people", "email", key)
			must(t, err)
			return rows
		}
		if rows := lookup(); len(rows) != 1 || rows[0].ID != "a" {
			t.Fatalf("lookup: %+v", rows)
		}
		if _, err := st.CreateRecord(ctx, rec("b", "a@x.io", "on")); !errors.Is(err, domain.ErrDuplicate) {
			t.Fatalf("duplicate create: %v", err)
		}
		b, err := st.CreateRecord(ctx, rec("b", "a@x.io", "off"))
		must(t, err)
		b.Data["state"] = "on"
		if _, err := st.UpdateRecord(ctx, b, b.Version); !errors.Is(err, domain.ErrDuplicate) {
			t.Fatalf("duplicate update: %v", err)
		}
		a.Data["note"] = "x"
		a, err = st.UpdateRecord(ctx, a, a.Version)
		must(t, err)

		snap, err := st.ExportSnapshot(ctx, "idx", 0)
		must(t, err)
		c := rec("c", "a@x.io", "on")
		c.Version, c.Revision = 1, snap.Revision+1
		bad := domain.Snapshot{SchemaVersion: snap.SchemaVersion, DatasetID: "idx", EntityFingerprint: snap.EntityFingerprint,
			Revision: c.Revision, Collections: map[string][]domain.Record{"people": {c}}}
		if err := st.ApplySnapshot(ctx, bad); !errors.Is(err, domain.ErrDuplicate) {
			t.Fatalf("duplicate snapshot: %v", err)
		}
		bad.Tombstones = []domain.Tombstone{{Collection: "people", ID: "a", Revision: c.Revision}}
		must(t, st.ApplySnapshot(ctx, bad))
		if rows := lookup(); len(rows) != 1 || rows[0].ID != "c" {
			t.Fatalf("after snapshot: %+v", rows)
		}
		_, err = st.DeleteRecord(ctx, "idx", "people", "c")
		must(t, err)
		if rows := lookup(); len(rows) != 0 {
			t.Fatalf("after delete: %+v", rows)
		}

		loose := domain.IndexSpec{Name: "email", Collection: "people", Fields: []string{"email"}, Normalize: spec.Normalize}
		must(t, is.EnsureIndex(ctx, "idx", loose))
		_, err = st.CreateRecord(ctx, rec("d", "a@x.io", "on"))
		must(t, err)
		if rows := lookup(); len(rows) != 2 {
			t.Fatalf("loose lookup: %+v", rows)
		}
		strict := loose
		strict.Name, strict.Unique = "strict", true
		if err := is.EnsureIndex(ctx, "idx", strict); !errors.Is(err, domain.ErrDuplicate) {
			t.Fatalf("strict build: %v", err)
		}
		must(t, st.DeleteDataset(ctx, "idx"))
		if _, err := is.GetIndex(ctx, "idx", "people", "email"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("index survived dataset deletion: %v", err)
		}
	})
}
