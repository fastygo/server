package memory_test

import (
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
)

// TestStrictCollections runs separately in each driver package.
func TestStrictCollections(t *testing.T) {
	tenanttest.RunStrictCollections(t, func(t *testing.T) ports.Store {
		return memory.NewStore()
	})
}
