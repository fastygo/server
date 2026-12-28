package factory_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/factory"
)

func TestFactoryOpenMemorySQLiteAndInvalid(t *testing.T) {
	ctx := context.Background()

	m, err := factory.Open(ctx, "memory://")
	if err != nil {
		t.Fatalf("open memory: %v", err)
	}
	_ = m.Close()

	sq, err := factory.Open(ctx, "sqlite://"+filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_ = sq.Close()

	if _, err := factory.Open(ctx, "oracle://bad"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unsupported scheme, got %v", err)
	}
}

func TestFactoryOpenEmptyAndColonMemory(t *testing.T) {
	ctx := context.Background()
	s1, err := factory.Open(ctx, "")
	if err != nil {
		t.Fatalf("open empty: %v", err)
	}
	_ = s1.Close()

	s2, err := factory.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open :memory:: %v", err)
	}
	_ = s2.Close()
}
