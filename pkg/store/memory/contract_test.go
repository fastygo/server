package memory_test

import (
	"testing"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/memory"
	"github.com/fastygo/server/pkg/store/storetest"
)

func TestMemoryContractSuite(t *testing.T) {
	storetest.RunContractSuite(t, func(_ *testing.T) ports.Store {
		return memory.NewStore()
	})
}
