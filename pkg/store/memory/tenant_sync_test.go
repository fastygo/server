package memory_test

import (
	"testing"

	"github.com/fastygo/server/internal/tenanttest"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestTenantSync(t *testing.T) {
	tenanttest.RunTenantSync(t, func(t *testing.T) ports.Store { return memory.NewStore() })
}
