package migrate_test

import (
	"context"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/migrate"
)

func TestAuditVerifyDetectsRecordDataMismatch(t *testing.T) {
	ctx := context.Background()
	src := memory.NewStore()
	dst := memory.NewStore()

	ds := domain.Dataset{ID: "site", Name: "Site", EntityFingerprint: "3:abcdef123456"}
	if err := src.SaveDataset(ctx, ds); err != nil {
		t.Fatalf("src SaveDataset: %v", err)
	}
	if err := dst.SaveDataset(ctx, ds); err != nil {
		t.Fatalf("dst SaveDataset: %v", err)
	}
	if _, err := src.CreateRecord(ctx, domain.Record{ID: "p1", DatasetID: "site", Collection: "pages", Data: map[string]any{"slug": "/about"}}); err != nil {
		t.Fatalf("src CreateRecord: %v", err)
	}
	if _, err := dst.CreateRecord(ctx, domain.Record{ID: "p1", DatasetID: "site", Collection: "pages", Data: map[string]any{"slug": "/tampered"}}); err != nil {
		t.Fatalf("dst CreateRecord: %v", err)
	}

	if _, err := migrate.Verify(ctx, src, dst, migrate.DefaultOptions()); err == nil {
		t.Fatalf("expected migrate.Verify to reject differing record Data payloads")
	}
}
