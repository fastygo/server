package mount

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
)

// MuxRegistrar matches net/http.ServeMux and thin Laravel Go router adapters.
type MuxRegistrar interface {
	Handle(pattern string, handler http.Handler)
}

// Mount attaches fastygo/server's standard http.Handler onto any host router (SSR starter, CMS, CRM).
// It logs a warning for compatible modules that were not mounted with MountModules.
func Mount(mux MuxRegistrar, svc *service.CoreService, cfg httpapi.Config, opts ...httpapi.Option) *httpapi.Handler {
	if err := CheckMounts(context.Background(), svc); err != nil {
		slog.Warn("fastygo: unmounted modules run without indexes and write guards", "error", err)
	}
	h := httpapi.NewHandler(svc, cfg, opts...)
	mux.Handle("/", h)
	return h
}

// MountModules validates and mounts modules on datasets before serving traffic.
// mounts maps a dataset ID to the module names it uses.
func MountModules(ctx context.Context, svc *service.CoreService, mounts map[string][]string) error {
	for datasetID, names := range mounts {
		for _, name := range names {
			if err := svc.MountModule(ctx, domain.OfflinePrincipal{}, datasetID, name); err != nil {
				return fmt.Errorf("mount %s on %s: %w", name, datasetID, err)
			}
		}
	}
	return nil
}

// CheckMounts fails when a registered dataset module is compatible with a dataset but not mounted on it.
// Hosts call it at startup after MountModules.
func CheckMounts(ctx context.Context, svc *service.CoreService) error {
	missing, err := svc.MissingMounts(ctx)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	pairs := make([]string, len(missing))
	for i, m := range missing {
		pairs[i] = m.Module + " on " + m.DatasetID
	}
	return fmt.Errorf("%w: modules not mounted: %s", domain.ErrValidation, strings.Join(pairs, ", "))
}
