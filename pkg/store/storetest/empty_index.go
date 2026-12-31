package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func runEmptyIndexSuite(t *testing.T, newStore Factory) {
	for _, composite := range []bool{false, true} {
		name := "EmptyStringSingle"
		fields := []string{"code"}
		if composite {
			name = "EmptyStringComposite"
			fields = []string{"code", "tenant_id"}
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := newStore(t)
			defer st.Close()
			is := st.(ports.IndexStore)
			must(t, st.SaveDataset(ctx, domain.Dataset{ID: "empty", Name: "empty", EntityFingerprint: "3:abcdef1234567890"}))
			create := func(id string, data map[string]any) (domain.Record, error) {
				return st.CreateRecord(ctx, domain.Record{ID: id, DatasetID: "empty", Collection: "items", Data: data})
			}
			spec := domain.IndexSpec{Name: "unique_code", Collection: "items", Fields: fields, Unique: true}
			must(t, is.EnsureIndex(ctx, "empty", spec))

			_, err := create("missing1", map[string]any{})
			must(t, err)
			_, err = create("missing2", map[string]any{})
			must(t, err)
			for i := 0; i < 2; i++ {
				_, err = create(fmt.Sprintf("null%d", i), map[string]any{"code": nil, "tenant_id": ""})
				must(t, err)
				if composite {
					_, err = create(fmt.Sprintf("nulltenant%d", i), map[string]any{"code": "", "tenant_id": nil})
					must(t, err)
					_, err = create(fmt.Sprintf("missingtenant%d", i), map[string]any{"code": ""})
					must(t, err)
				}
			}

			_, err = create("first", map[string]any{"code": "", "tenant_id": ""})
			must(t, err)
			if _, err := create("second", map[string]any{"code": "", "tenant_id": ""}); !errors.Is(err, domain.ErrDuplicate) {
				t.Fatalf("duplicate empty string: %v", err)
			}
			other, err := create("other", map[string]any{"code": "value", "tenant_id": ""})
			must(t, err)
			other.Data["code"] = ""
			if _, err := st.UpdateRecord(ctx, other, other.Version); !errors.Is(err, domain.ErrDuplicate) {
				t.Fatalf("update to duplicate empty string: %v", err)
			}

			values := []any{""}
			if composite {
				values = append(values, "")
				_, err = create("different", map[string]any{"code": "", "tenant_id": "acme"})
				must(t, err)
			}
			key, ok := spec.LookupKey(values...)
			if !ok {
				t.Fatal("empty string must produce an index key")
			}
			rows, err := is.LookupIndex(ctx, "empty", "items", spec.Name, key)
			must(t, err)
			if len(rows) != 1 || rows[0].ID != "first" {
				t.Fatalf("empty string lookup: %+v", rows)
			}

			lower := domain.IndexSpec{Name: "lower_code", Collection: "lower", Fields: []string{"code"}, Unique: true,
				Normalize: map[string]string{"code": domain.NormalizeLower}}
			must(t, is.EnsureIndex(ctx, "empty", lower))
			_, err = st.CreateRecord(ctx, domain.Record{ID: "a", DatasetID: "empty", Collection: "lower", Data: map[string]any{"code": ""}})
			must(t, err)
			if _, err := st.CreateRecord(ctx, domain.Record{ID: "b", DatasetID: "empty", Collection: "lower", Data: map[string]any{"code": "  "}}); !errors.Is(err, domain.ErrDuplicate) {
				t.Fatalf("duplicate normalized empty string: %v", err)
			}
		})
	}
}
