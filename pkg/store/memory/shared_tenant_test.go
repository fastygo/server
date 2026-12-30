package memory_test

import (
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
)

// TestSharedCollections runs separately in each driver package.
func TestSharedCollections(t *testing.T) {
	tenanttest.RunSharedCollections(t, func(t *testing.T) ports.Store {
		return memory.NewStore()
	})
}
