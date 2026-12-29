package migrate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/migrate"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestVerifyComparesBindings(t *testing.T) {
	ctx := context.Background()
	ds := domain.Dataset{ID: "site", Name: "Site", EntityFingerprint: "3:abcdef123456",
		Bindings: map[string]domain.MutationBinding{"form": {Name: "form", Collection: "leads", AllowedFields: []string{"title"}}}}
	src := memory.NewStore()
	_ = src.SaveDataset(ctx, ds)
	dst, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if _, err := migrate.CopyAll(ctx, src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Verify(ctx, src, dst, migrate.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]map[string]domain.MutationBinding{
		"missing": nil,
		"renamed": {"other": {Name: "other", Collection: "leads"}},
		"changed": {"form": {Name: "form", Collection: "leads", AllowedFields: []string{"email"}}},
	} {
		other := memory.NewStore()
		d := ds
		d.Bindings = b
		_ = other.SaveDataset(ctx, d)
		if _, err := migrate.Verify(ctx, src, other, migrate.DefaultOptions()); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("%s binding not detected: %v", name, err)
		}
	}
}
