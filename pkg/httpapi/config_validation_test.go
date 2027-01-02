package httpapi_test

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/mount"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type countingMux struct{ registrations int }

func (m *countingMux) Handle(string, http.Handler) { m.registrations++ }

func TestConfigValidationFailsAtConstruction(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)

	for _, tc := range []struct {
		field string
		cfg   httpapi.Config
	}{
		{"MaxRequestBytes", httpapi.Config{MaxRequestBytes: -1}},
		{"MaxRequestBytes", httpapi.Config{MaxRequestBytes: math.MinInt64}},
		{"MaxSnapshotBytes", httpapi.Config{MaxSnapshotBytes: -1}},
		{"MaxSnapshotBytes", httpapi.Config{MaxSnapshotBytes: math.MinInt64}},
		{"MaxSnapshotImports", httpapi.Config{MaxSnapshotImports: -1}},
		{"MaxSnapshotImports", httpapi.Config{MaxSnapshotImports: math.MinInt}},
	} {
		check := func(where string, err error) {
			t.Helper()
			if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("%s: error = %v, want validation error for %s", where, err, tc.field)
			}
		}
		check("Validate", tc.cfg.Validate())
		h, err := httpapi.NewHandler(svc, tc.cfg)
		check("NewHandler", err)
		if h != nil {
			t.Errorf("NewHandler returned a handler for invalid %s", tc.field)
		}
		mux := &countingMux{}
		h, err = mount.Mount(mux, svc, tc.cfg)
		check("Mount", err)
		if h != nil || mux.registrations != 0 {
			t.Errorf("Mount registered invalid %s", tc.field)
		}
	}

	all := httpapi.Config{MaxRequestBytes: -1, MaxSnapshotBytes: -1, MaxSnapshotImports: -1}.Validate()
	for _, field := range []string{"MaxRequestBytes", "MaxSnapshotBytes", "MaxSnapshotImports"} {
		if all == nil || !strings.Contains(all.Error(), field) {
			t.Errorf("combined error %v does not mention %s", all, field)
		}
	}

	for _, cfg := range []httpapi.Config{
		{},
		{MaxRequestBytes: 1, MaxSnapshotBytes: 1, MaxSnapshotImports: 2, MaxSnapshotExports: 2},
		{MaxSnapshotExports: -1},
	} {
		if err := cfg.Validate(); err != nil {
			t.Errorf("valid config %+v: %v", cfg, err)
		}
		h, err := httpapi.NewHandler(svc, cfg)
		if err != nil || h == nil {
			t.Errorf("valid config %+v: handler %v, error %v", cfg, h, err)
		}
	}
}

func TestMCPConfigValidationFailsAtConstruction(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)

	for _, n := range []int64{-1, math.MinInt64} {
		cfg := mcp.Config{MaxRequestBytes: n}
		if err := cfg.Validate(); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "MaxRequestBytes") {
			t.Errorf("Validate(%d) = %v", n, err)
		}
		h, err := mcp.NewHandler(svc, nil, mcp.WithConfig(cfg))
		if !errors.Is(err, domain.ErrValidation) || h != nil {
			t.Errorf("NewHandler(%d): handler %v, error %v", n, h, err)
		}
		h, err = mcp.NewHandlerWithTools(svc, nil, mcp.WithConfig(cfg))
		if !errors.Is(err, domain.ErrValidation) || h != nil {
			t.Errorf("NewHandlerWithTools(%d): handler %v, error %v", n, h, err)
		}
	}
	for _, n := range []int64{0, 1} {
		cfg := mcp.Config{MaxRequestBytes: n}
		if err := cfg.Validate(); err != nil {
			t.Errorf("Validate(%d) = %v", n, err)
		}
		if h, err := mcp.NewHandler(svc, nil, mcp.WithConfig(cfg)); err != nil || h == nil {
			t.Errorf("NewHandler(%d): handler %v, error %v", n, h, err)
		}
	}
}
