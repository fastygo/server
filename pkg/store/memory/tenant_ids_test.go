package memory_test

import (
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestTenantIDs(t *testing.T) {
	tenanttest.RunTenantIDs(t, func(t *testing.T) ports.Store { return memory.NewStore() })
}
