package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
)

func TestPrincipalCapabilities(t *testing.T) {
	offline := domain.OfflinePrincipal{}
	if !offline.Has(domain.CapPIIRead) || !offline.Has(domain.CapSchemaWrite) {
		t.Fatalf("offline principal must grant all capabilities")
	}

	agent := domain.DefaultAgentPrincipal("mcp-agent")
	if !agent.Has(domain.CapRecordsRead) {
		t.Fatalf("default agent must have records.read")
	}
	if agent.Has(domain.CapPIIRead) {
		t.Fatalf("default agent must NEVER have pii.read by default")
	}
}

func TestSnapshotValidation(t *testing.T) {
	now := time.Now().UTC()
	valid := domain.Snapshot{
		SchemaVersion:     domain.SnapshotSchemaVersion,
		DatasetID:         "site_main",
		EntityFingerprint: "3:abcdef0123456789",
		ExportedAt:        now,
		Revision:          2,
		Collections: map[string][]domain.Record{
			"items": {{
				ID:         "rec_1",
				DatasetID:  "site_main",
				Collection: "items",
				Version:    1,
				Revision:   1,
				Data:       map[string]any{"title": "Hello"},
				CreatedAt:  now,
				UpdatedAt:  now,
			}},
		},
		Tombstones: []domain.Tombstone{{
			Collection: "items",
			ID:         "rec_old",
			DeletedAt:  now,
			Revision:   2,
		}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid snapshot, got %v", err)
	}

	bad := valid
	bad.SchemaVersion = 99
	if err := bad.Validate(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unsupported schemaVersion, got %v", err)
	}

	badFP := valid
	badFP.EntityFingerprint = "invalid"
	if err := badFP.Validate(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bad fingerprint, got %v", err)
	}
}
