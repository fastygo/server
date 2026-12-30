package memory_test

import (
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
)

// TestPIMKeys runs separately in each driver package.
func TestPIMKeys(t *testing.T) {
	tenanttest.RunPIMKeys(t, func(t *testing.T) ports.Store {
		return memory.NewStore()
	})
}
